package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"

	"github.com/xtls/xray-core/common/buf"
	xnet "github.com/xtls/xray-core/common/net"
	xsession "github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/core"
)

// Constrain the SYSTEM process to client connections. In particular it must
// never acquire arbitrary listeners, file paths, or executable hooks from JSON.
func parseXray(src string) (*core.Config, error) {
	var root map[string]any
	if json.Unmarshal([]byte(src), &root) != nil || len(root) != 1 {
		return nil, errors.New("Для запуска требуется клиентский конфиг Xray с outbounds")
	}
	outs, _ := root["outbounds"].([]any)
	if len(outs) == 0 {
		return nil, errors.New("Не задан исходящий сервер Xray")
	}
	for _, item := range outs {
		out, _ := item.(map[string]any)
		protocol, _ := out["protocol"].(string)
		switch protocol {
		case "vless", "vmess", "shadowsocks", "trojan", "socks":
		default:
			return nil, errors.New("Профиль содержит неподдерживаемый тип исходящего соединения")
		}
		if !safeSettings(out, "", 0) {
			return nil, errors.New("Локальные файлы и системные действия в настройках транспорта запрещены")
		}
	}
	root["log"] = map[string]string{"loglevel": "none", "access": "none", "error": "none"}
	data, err := json.Marshal(root)
	if err != nil {
		return nil, errors.New("Невозможно прочитать настройки Xray")
	}
	cfg, err := core.LoadConfig("json", bytes.NewReader(data))
	if err != nil || len(cfg.Inbound) > 0 || len(cfg.Outbound) == 0 {
		return nil, errors.New("Xray отклонил параметры сервера или транспорта")
	}
	return cfg, nil
}

func safeSettings(value any, parent string, depth int) bool {
	if depth > 40 {
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		// encoding/json accepts case-insensitive field names on structs.
		// A second spelling must not override a checked protocol or setting.
		seen := make(map[string]bool, len(v))
		for k, x := range v {
			key := strings.ToLower(k)
			if seen[key] {
				return false
			}
			seen[key] = true
			switch key {
			case "certificates", "certificatefile", "keyfile", "file", "files", "masterkeylog", "echserverkeys",
				"echsockopt", "sockopt", "dialersocket", "log", "logfile", "inbounds", "api",
				"observatory", "dns", "routing", "exec", "script", "proxysettings", "finalmask", "mask",
				"downloadsettings", "sendthrough":
				return false
			case "network", "method":
				// Xray's stream method overrides network. The method inside
				// protocol settings has an unrelated meaning.
				if key == "method" && parent != "streamsettings" || x == nil {
					break
				}
				name, ok := x.(string)
				if !ok {
					return false
				}
				switch strings.ToLower(name) {
				case "tcp", "raw", "ws", "websocket", "grpc", "xhttp", "splithttp", "httpupgrade", "kcp", "mkcp", "h2", "http", "":
				default:
					return false
				}
			case "address":
				if addr, ok := x.(string); !ok || strings.ContainsAny(addr, "\\/ \r\n\t\x00") {
					return false
				}
			}
			if !safeSettings(x, key, depth+1) {
				return false
			}
		}
	case []any:
		for _, x := range v {
			if !safeSettings(x, "", depth+1) {
				return false
			}
		}
	}
	return true
}

func (s *Session) openXray(cfg *core.Config) error {
	installTCPObserver()
	envelope := udpEnvelope(cfg)
	fixedFraming := len(cfg.Outbound) == 1
	tracker := &tcpTracker{}
	s.measure = tracker.measure
	x, err := core.New(cfg)
	if err != nil {
		tracker.close()
		return errors.New("Не удалось создать клиент Xray")
	}
	s.shutdown = func() {
		if s.latency != nil {
			s.latency.CloseIdleConnections()
		}
		_ = x.Close()
		tracker.close()
	}
	if err = x.Start(); err != nil {
		return errors.New("Xray не запустился")
	}
	s.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || ap.Port() == 0 {
			return nil, errors.New("Неверное назначение")
		}
		dest := xnet.TCPDestination(xnet.IPAddress(ap.Addr().AsSlice()), xnet.Port(ap.Port()))
		observer := &tcpFlow{tracker: tracker}
		maxUDP := 0
		if network == "udp" {
			dest.Network = xnet.Network_UDP
			if header := udpHeader(envelope, ap.Addr()); header > 0 {
				if header >= buf.Size {
					return nil, errors.New("Заголовок UDP превышает размер буфера Xray")
				}
				maxUDP = buf.Size - header
				if fixedFraming {
					observer.udpHeader = header
				}
			}
		}
		parent := context.WithValue(xsession.TrackedConnectionError(s.ctx, s), tcpTrackerKey{}, observer)
		flow, cancel := context.WithCancel(parent)
		stop := context.AfterFunc(ctx, cancel)
		conn, err := core.Dial(flow, x, dest)
		stop()
		if err != nil || ctx.Err() != nil || flow.Err() != nil {
			cancel()
			if conn != nil {
				_ = conn.Close()
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("Xray не смог открыть поток")
		}
		return &xrayConn{Conn: conn, cancel: cancel, observer: observer, udp: network == "udp", maxUDP: maxUDP}, nil
	}
	// Preserve the domain for the remote proxy. An imported targetStrategy
	// such as ForceIP would otherwise resolve it on the service host.
	s.dialHTTPS = func(ctx context.Context, host string) (net.Conn, error) {
		ctx = xsession.ContextWithContent(ctx, &xsession.Content{SkipDNSResolve: true})
		return core.Dial(ctx, x, xnet.TCPDestination(xnet.DomainAddress(host), 443))
	}
	// No counted connection, error tracker or socket observer. A pooled
	// connection belongs to this session and can outlive a single check.
	s.latency = latencyTransport(func() (net.Conn, error) {
		ctx, cancel := context.WithCancel(s.ctx)
		c, err := s.dialHTTPS(ctx, latencyHost)
		if err != nil {
			cancel()
			return nil, err
		}
		return &xrayConn{Conn: c, cancel: cancel}, nil
	})
	s.transition("ready", "")
	return nil
}

type xrayConn struct {
	net.Conn
	cancel   context.CancelFunc
	observer *tcpFlow
	once     sync.Once
	udp      bool
	maxUDP   int
}

// core.Dial's generic Write splits large writes into multiple Xray buffers.
// For UDP each buffer represents one datagram, so keep each Write intact.
func (c *xrayConn) Write(p []byte) (int, error) {
	if !c.udp {
		return c.Conn.Write(p)
	}
	if c.maxUDP > 0 && len(p) > c.maxUDP {
		return 0, errors.New("Датаграмма превышает предел буфера UDP Xray")
	}
	writer, ok := c.Conn.(interface{ WriteMultiBuffer(buf.MultiBuffer) error })
	if !ok {
		return 0, errors.ErrUnsupported
	}
	data := append([]byte(nil), p...)
	if err := writer.WriteMultiBuffer(buf.MultiBuffer{buf.FromBytes(data)}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *xrayConn) Close() error {
	var err error
	c.once.Do(func() {
		if c.observer != nil {
			c.observer.beforeClose()
		}
		c.cancel()
		err = c.Conn.Close()
	})
	return err
}

// core.Dial exposes a logical pipe, not the physical socket. Xray's
// outbounds do not generally propagate a TCP half-close to the server.
func (c *xrayConn) CloseWrite() error {
	return errors.ErrUnsupported
}

// SubmitError receives internal Xray error chains. Do not retain or log
// endpoint addresses, proxy credentials, or target-specific failures.
func (s *Session) SubmitError(err error) {
	if err == nil || s.ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return
	}
	msg := strings.ToLower(err.Error())
	for _, part := range []string{"authentication failed", "invalid username or password", "no matching auth method", "failed to authenticate", "auth failed", "authentication rejected", "rejected userpass"} {
		if strings.Contains(msg, part) {
			s.transition("error", "Server rejected authentication")
			return
		}
	}
	for _, part := range []string{"failed to find an available destination", "failed to dial to ", "certificate signed by unknown authority", "certificate has expired"} {
		if strings.Contains(msg, part) {
			s.transition("error", "Profile server unreachable")
			return
		}
	}
}
