package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"tungsten/internal/model"
)

func TestOpenHonorsCanceledContextBeforeParsing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s, err := Open(ctx, model.Profile{Kind: "wg"}); s != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled open reached profile validation")
	}
}

func BenchmarkOpenSocks(b *testing.B) {
	p := model.Profile{Kind: "socks5", Native: `{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":1080}}]}`}
	b.ReportAllocs()
	for b.Loop() {
		s, err := Open(b.Context(), p)
		if err != nil {
			b.Fatal(err)
		}
		s.Close()
	}
}

func TestTransportSettingsBoundaries(t *testing.T) {
	for _, field := range []string{"masterKeyLog", "MASTERKEYLOG", "echSockopt", "echServerKeys", "certificateFile", "keyFile", "dialerSocket"} {
		out := map[string]any{"streamSettings": map[string]any{"tlsSettings": map[string]any{field: "synthetic"}}}
		if safeSettings(out, "", 0) {
			t.Fatalf("system action allowed in %s", field)
		}
	}
	if safeSettings(map[string]any{"protocol": "vless", "Protocol": "freedom"}, "", 0) {
		t.Fatal("duplicate case-insensitive key accepted")
	}
	if !safeSettings(map[string]any{"network": "ws", "wsSettings": map[string]any{"path": "/path", "host": "server.example"}}, "", 0) {
		t.Fatal("ordinary web transport is not a local path")
	}
	for _, field := range []string{"network", "method", "Method"} {
		for _, bad := range []any{"unsupported", 1} {
			out := map[string]any{"streamSettings": map[string]any{field: bad}}
			if safeSettings(out, "", 0) {
				t.Fatalf("invalid stream transport accepted through %s", field)
			}
		}
	}
	if !safeSettings(map[string]any{"settings": map[string]any{"method": "profile-value"},
		"streamSettings": map[string]any{"method": "xhttp"}}, "", 0) {
		t.Fatal("a protocol setting was confused with the stream transport")
	}
}

// The test server acknowledges a SOCKS request and replies itself. It never
// resolves or contacts the documentation-only address supplied by the client.
func serveOne(c net.Conn, udp net.PacketConn) error {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	read := func(n int) ([]byte, error) { p := make([]byte, n); _, e := io.ReadFull(c, p); return p, e }
	hello, e := read(2)
	if e != nil {
		return e
	}
	if hello[0] != 5 {
		return errors.New("expected SOCKS5")
	}
	if _, e = read(int(hello[1])); e != nil {
		return e
	}
	if _, e = c.Write([]byte{5, 0}); e != nil {
		return e
	}
	head, e := read(4)
	if e != nil {
		return e
	}
	length := 6
	if head[3] == 4 {
		length = 18
	}
	if _, e = read(length); e != nil {
		return e
	}
	port := 0
	if udp != nil {
		port = udp.LocalAddr().(*net.UDPAddr).Port
	}
	if _, e = c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)}); e != nil {
		return e
	}
	if udp != nil {
		if head[1] != 3 {
			return errors.New("expected UDP associate")
		}
		_ = udp.SetDeadline(time.Now().Add(4 * time.Second))
		b := make([]byte, 128)
		n, addr, e := udp.ReadFrom(b)
		if e != nil {
			return e
		}
		if n != 14 || string(b[10:n]) != "ping" {
			return errors.New("unexpected SOCKS datagram")
		}
		copy(b[10:], "pong")
		_, e = udp.WriteTo(b[:n], addr)
		if e == nil {
			_, _ = read(1)
		}
		return e
	}
	if head[1] != 1 {
		return errors.New("expected CONNECT")
	}
	p, e := read(4)
	if e != nil {
		return e
	}
	if string(p) != "ping" {
		return errors.New("unexpected SOCKS payload")
	}
	_, e = c.Write([]byte("pong"))
	return e
}
func TestLocalSocks(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			listener, e := net.Listen("tcp4", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer listener.Close()
			var udp net.PacketConn
			if network == "udp" {
				udp, e = net.ListenPacket("udp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				defer udp.Close()
			}
			p := model.Profile{Kind: "socks5", Native: fmt.Sprintf(`{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":%d}}]}`, listener.Addr().(*net.TCPAddr).Port)}
			srv := make(chan error, 1)
			go func() {
				c, e := listener.Accept()
				if e == nil {
					e = serveOne(c, udp)
				}
				srv <- e
			}()
			s, e := Open(context.Background(), p)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			if got := s.Snapshot(); got.State != "ready" {
				t.Fatal(got)
			}
			addr := netip.MustParseAddrPort("192.0.2.1:8080")
			c, e := s.Dial(context.Background(), network, addr.String())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			done := make(chan error, 1)
			go func() {
				if _, e := c.Write([]byte("ping")); e != nil {
					done <- e
					return
				}
				buf := make([]byte, 16)
				n, e := c.Read(buf)
				if e == nil && string(buf[:n]) != "pong" {
					e = errors.New("unexpected reply")
				}
				done <- e
			}()
			select {
			case e := <-done:
				if e != nil {
					t.Fatalf("exchange: %v, state: %+v", e, s.Snapshot())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("exchange timeout")
			}
			if got := s.Snapshot(); got.State != "connected" || got.Tx != 4 || got.Rx != 4 {
				t.Fatal(got)
			}
			c.Close()
			select {
			case e := <-srv:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("server timeout")
			}
		})
	}
}
func TestXrayNoSystemActions(t *testing.T) {
	for _, src := range []string{`{"outbounds":[],"inbounds":[{"port":1234}]}`, `{"outbounds":[{"protocol":"freedom"}]}`, `{"outbounds":[{"protocol":"vless","streamSettings":{"tlsSettings":{"certificates":[{"keyFile":"private"}]}}}]}`} {
		if _, e := parseXray(src); e == nil {
			t.Fatal("unsafe config accepted")
		}
	}
	s := Session{ctx: context.Background(), state: "connected"}
	s.SubmitError(errors.New("target unreachable"))
	if s.Snapshot().State != "connected" {
		t.Fatal("site failure reported as a tunnel failure")
	}
	for _, message := range []string{"authentication failed", "auth method not supported.", "server rejects account: 1"} {
		s.transition("ready", nil)
		s.SubmitError(errors.New(message))
		if v := s.Snapshot(); v.State != "error" || !v.Problem.Equal(model.Problem("serverAuth")) {
			t.Fatal("auth failure not reported")
		}
	}
	for _, message := range []string{"failed to dial to server proxy.example", "proxy/socks: unexpected server version: 4"} {
		s.transition("ready", nil)
		s.SubmitError(errors.New(message))
		if p := s.Snapshot().Problem; p == nil || p.Code != "serverUnreachable" || p.Text != "" || len(p.Args) != 0 {
			t.Fatal("expected a sanitized connection error")
		}
	}
}
