//go:build windows && amd64

package packet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/buf"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/core"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/routing"
)

// The proxy's only outbound answers a one-byte request in memory. It has
// no dialer and cannot resolve or contact the synthetic destination.
type proxyBurst struct{ done <-chan struct{} }

func (proxyBurst) Start() error                         { return nil }
func (proxyBurst) Close() error                         { return nil }
func (proxyBurst) Tag() string                          { return "burst" }
func (proxyBurst) SenderSettings() *serial.TypedMessage { return nil }
func (proxyBurst) ProxySettings() *serial.TypedMessage  { return nil }

func burstPart(i int) []byte { return bytes.Repeat([]byte{byte(i + 1)}, 1200-i) }

func (h proxyBurst) Dispatch(ctx context.Context, link *buf.Link) {
	defer common.Interrupt(link.Reader)
	defer common.Close(link.Writer)
	req, err := link.Reader.ReadMultiBuffer()
	defer buf.ReleaseMulti(req)
	if err != nil || len(req) != 1 || string(req[0].Bytes()) != "!" {
		return
	}
	var response buf.MultiBuffer
	for i := range 6 {
		b := buf.FromBytes(burstPart(i))
		b.UDP = req[0].UDP
		response = append(response, b)
	}
	if link.Writer.WriteMultiBuffer(response) != nil {
		return
	}
	select {
	case <-ctx.Done():
	case <-h.done:
	}
}

func burstProfile(t *testing.T, ctx context.Context, kind string) model.Profile {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	protocol, settings, extra := "socks", `{"udp":true,"ip":"127.0.0.1"}`, ""
	if kind == "xray" {
		const id = "11111111-2222-4333-8444-555555555555"
		protocol = "vless"
		settings = `{"clients":[{"id":"` + id + `"}],"decryption":"none"}`
		extra = `,"id":"` + id + `","encryption":"none"`
	}
	doc := fmt.Sprintf(`{"log":{"loglevel":"none"},"inbounds":[{"listen":"127.0.0.1","port":%d,"protocol":%q,"settings":%s}]}`, port, protocol, settings)
	cfg, err := core.LoadConfig("json", strings.NewReader(doc))
	if err != nil {
		l.Close()
		t.Fatal(err)
	}
	server, err := core.New(cfg)
	l.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	if err := server.Outbound.AddHandler(ctx, proxyBurst{ctx.Done()}); err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	p := model.Profile{ID: kind, Kind: kind, Options: model.DefaultOptions()}
	p.Native = fmt.Sprintf(`{"outbounds":[{"protocol":%q,"settings":{"address":"127.0.0.1","port":%d%s}}]}`, protocol, port, extra)
	p.Options.Rules.Apps = []string{"Load.exe"}
	return p
}

type replyNotice chan struct{}

func (n replyNotice) WriteNotify() {
	select {
	case n <- struct{}{}:
	default:
	}
}

func TestProcessProxyReplyBatches(t *testing.T) {
	// Xray's native SOCKS UDP client may bind a wildcard source socket.
	if os.Getenv("TUNGSTEN_TEST_PROXY_VM") != "1" {
		t.Skip("requires an isolated Windows VM")
	}
	for _, kind := range []string{"socks5", "xray"} {
		for _, network := range []string{"tcp", "udp"} {
			t.Run(kind+"/"+network, func(t *testing.T) { checkProxyBatch(t, kind, network) })
		}
	}
}

func checkProxyBatch(t *testing.T, kind, network string) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	p := burstProfile(t, ctx, kind)
	policy, err := routing.Compile(p, model.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	s, err := engine.Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	remote := netip.MustParseAddrPort("198.51.100.20:443")
	c, _ := testCapture(func(f Flow) Route {
		r := routing.Select([]routing.Candidate{{Policy: policy}}, f.App, f.Destination.Addr())
		return Route{Profile: r.ID, Block: r.Block, Dial: s.Dial}
	})
	defer c.cancel()
	if r := c.policy(Flow{PID: 123, App: "Other.exe", Network: network, Destination: remote}); r.Profile != "" || r.Block {
		t.Fatal("unrelated process matched")
	}
	c.identify = func(f Flow) Flow { f.PID, f.App = 123, `C:\Lab\LOAD.EXE`; return f }
	client, link := newIPv4TestClient(t, netip.MustParseAddr("192.0.2.10"))
	defer func() { client.Close(); link.Close(); client.Wait() }()
	c.wire = &memoryWire{link: link}
	var multi atomic.Bool
	c.replies = newReplyBatch(func(data []byte, addrs []divertAddress) error {
		if len(addrs) > 1 {
			multi.Store(true)
		}
		for _, a := range addrs {
			n := wirePacketLength(data)
			if n == 0 || a.Flags&(1<<17) != 0 || a.Data[0] != 7 {
				t.Error("invalid reply boundary, direction or interface")
				return nil
			}
			injectTestPacket(link, data[:n])
			data = data[n:]
		}
		if len(data) != 0 {
			t.Error("missing reply metadata")
		}
		return nil
	})
	// Pause the test reader once, until a second real reply is queued.
	// This makes a multi-packet drain independent of scheduler timing.
	notice := make(replyNotice, 1)
	held := false
	u, err := openUserStack(c.ctx, c.lookup, func(pkt *stack.PacketBuffer) {
		c.deliverPacket(pkt)
		if !held && len(c.replies.addrs) != 0 {
			held = true
			for c.stack.link.NumQueued() == 0 {
				select {
				case <-notice:
				case <-ctx.Done():
					return
				}
			}
		}
	}, c.finishReplies)
	if err != nil {
		t.Fatal(err)
	}
	c.stack, u.finished = u, c.finish
	u.link.AddNotify(notice)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var out [1]divertAddress
		for pkt := link.ReadContext(ctx); pkt != nil; pkt = link.ReadContext(ctx) {
			addr := []divertAddress{{Flags: 1 << 17, Data: [64]byte{7}}}
			v := pkt.ToView()
			err := c.processBatch(v.AsSlice(), addr, out[:], func([]byte, []divertAddress) error {
				return errors.New("Load.exe bypassed its proxy")
			})
			v.Release()
			pkt.DecRef()
			if err != nil {
				t.Error(err)
				cancel()
				return
			}
		}
	}()
	defer func() { cancel(); <-done; c.cancel(); u.close() }()
	dst := tcpip.FullAddress{NIC: 1, Addr: testAddress(remote.Addr()), Port: remote.Port()}
	var app net.Conn
	if network == "tcp" {
		app, err = gonet.DialContextTCP(ctx, client, dst, ipv4.ProtocolNumber)
	} else {
		app, err = gonet.DialUDP(client, nil, &dst, ipv4.ProtocolNumber)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	deadline, _ := ctx.Deadline()
	_ = app.SetDeadline(deadline)
	if _, err := app.Write([]byte("!")); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		want := burstPart(i)
		got := make([]byte, 1500)
		var n int
		if network == "tcp" {
			n, err = io.ReadFull(app, got[:len(want)])
		} else {
			n, err = app.Read(got)
		}
		if err != nil || !bytes.Equal(got[:n], want) {
			t.Fatalf("part %d: got %d bytes, %v", i, n, err)
		}
	}
	if !multi.Load() {
		t.Fatal("no multi-packet reply")
	}
}
