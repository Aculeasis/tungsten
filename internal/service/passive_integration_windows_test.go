//go:build windows && amd64

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"tungsten/internal/ipc"
	"tungsten/internal/model"
	"tungsten/internal/packet"
)

// All profiles share the exact same proxy address. It only answers a local
// SOCKS5 handshake and echoes bytes. No forwarding, DNS or external dials.
func loopbackProxy(t *testing.T, accepted *atomic.Int32) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var buf [256]byte
				if _, err := io.ReadFull(c, buf[:2]); err != nil || buf[0] != 5 {
					return
				}
				if _, err := io.ReadFull(c, buf[:buf[1]]); err != nil {
					return
				}
				if _, err := c.Write([]byte{5, 0}); err != nil {
					return
				}
				if _, err := io.ReadFull(c, buf[:10]); err != nil ||
					!bytes.Equal(buf[:10], []byte{5, 1, 0, 1, 192, 0, 2, 1, 1, 187}) {
					return
				}
				if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 1}); err != nil {
					return
				}
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestFiveProfilesPassiveTelemetry(t *testing.T) {
	var accepted atomic.Int32
	port := loopbackProxy(t, &accepted)
	m, err := New(t.TempDir(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	enableMultiConnect(t, m)
	var decide packet.Decide
	m.intercept = func(_ context.Context, _ string, fn packet.Decide) (capture, error) {
		if decide != nil {
			t.Fatal("duplicate capture")
		}
		decide = fn
		return &dummyCapture{done: make(chan struct{})}, nil
	}
	do := ipc.Local(m.Call)
	call := func(req model.Request, dst any) {
		t.Helper()
		raw, err := do(req)
		if err != nil {
			t.Fatalf("%s: %v", req.Method, err)
		}
		if dst != nil {
			if err := json.Unmarshal(raw, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	var ids [5]string
	for i := range ids {
		req := profileReq(i)
		req.Profile.Source = fmt.Sprintf(`#@wt:Kind = socks5
#@wt:AllowedApps = app%d.exe
outbounds:
  - protocol: socks
    settings:
      address: 127.0.0.1
      port: %d
`, i, port)
		var p model.Profile
		call(req, &p)
		ids[i] = p.ID
		call(model.Request{Method: "start", ID: p.ID}, nil)
	}
	var before model.State
	call(model.Request{Method: "state"}, &before)
	if len(before.Profiles) != 5 || before.Revision == "" || accepted.Load() != 0 {
		t.Fatal("incomplete initial snapshot")
	}
	for _, p := range before.Profiles {
		if !p.Active || p.State != "ready" || p.RTT != nil || p.Loss != nil {
			t.Fatal("telemetry or server confirmation without traffic")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dest := netip.MustParseAddrPort("192.0.2.1:443")
	route := func(i int) packet.Route {
		return decide(packet.Flow{Network: "tcp", App: fmt.Sprintf("app%d.exe", i), Destination: dest})
	}
	// Deliberately vary both the order and the size of each transfer.
	for _, i := range []int{3, 0, 4, 1, 2} {
		r := route(i)
		if r.Block || r.Profile != ids[i] || r.Dial == nil {
			t.Fatal("wrong application policy")
		}
		c, err := r.Dial(ctx, "tcp", dest.String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		data := bytes.Repeat([]byte{byte('a' + i)}, 89*(i+1))
		errs := make(chan error, 1)
		go func() {
			if _, e := c.Write(data); e != nil {
				errs <- e
				return
			}
			reply := make([]byte, len(data))
			_, e := io.ReadFull(c, reply)
			if e == nil && !bytes.Equal(data, reply) {
				e = fmt.Errorf("wrong proxy response")
			}
			errs <- e
		}()
		select {
		case e := <-errs:
			if e != nil {
				t.Fatal(e)
			}
		case <-ctx.Done():
			t.Fatal("loopback exchange timed out")
		}
	}
	now := time.Now().Add(time.Second)
	m.tick(now)
	var full model.State
	call(model.Request{Method: "state", Revision: before.Revision}, &full)
	if full.Revision == before.Revision || len(full.Profiles) != 5 {
		t.Fatal("missing connection state transition")
	}
	if accepted.Load() != int32(len(ids)) {
		t.Fatal("expected one TCP connection per application")
	}
	// All profiles use the same no-auth IPv4 SOCKS5 handshake. Its byte
	// count is constant, while payload sizes are distinct.
	var overhead uint64
	for i, p := range full.Profiles {
		n := uint64(89 * (i + 1))
		if p.ID != ids[i] || !p.Active || p.State != "connected" || p.Tx != n || p.Rx != n ||
			p.Quality != "tcp" || p.Loss == nil || p.SampleCount < n || p.RecentTotal != p.SampleCount {
			t.Fatalf("profile %d: incorrect telemetry for a shared endpoint", i)
		}
		if i == 0 {
			overhead = p.SampleCount - n
		} else if p.SampleCount-n != overhead {
			t.Fatalf("profile %d: transport counters attributed to the wrong profile", i)
		}
	}
	m.tick(now.Add(time.Second))
	var idle model.Updates
	call(model.Request{Method: "state", Revision: full.Revision}, &idle)
	if len(idle.Updates) != len(ids) || idle.Revision != full.Revision || accepted.Load() != int32(len(ids)) {
		t.Fatal("missing compact update")
	}
	for i, p := range idle.Updates {
		old := full.Profiles[i]
		if p.ID != old.ID || p.TxRate != 0 || p.RxRate != 0 || p.Loss == nil || p.SampleCount < old.SampleCount {
			t.Fatal("idle must preserve cumulative observations")
		}
	}
	call(model.Request{Method: "stop", ID: ids[2]}, nil)
	var stopped model.State
	call(model.Request{Method: "state", Revision: idle.Revision}, &stopped)
	if len(stopped.Profiles) != 5 || route(2).Profile != "" {
		t.Fatal("profile removal did not publish new routes")
	}
	for i, p := range stopped.Profiles {
		if i == 2 {
			if p.Active || p.Loss != nil || p.RTT != nil || p.SampleCount != 0 {
				t.Fatal("stale telemetry after stop")
			}
		} else if !p.Active || p.Loss == nil || route(i).Profile != ids[i] {
			t.Fatal("stopping one profile affected another")
		}
	}
}
