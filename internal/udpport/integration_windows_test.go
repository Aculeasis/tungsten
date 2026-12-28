//go:build windows && amd64

package udpport

import (
	"errors"
	"net/netip"
	"os"
	"testing"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"golang.org/x/sys/windows"
)

func TestPackagedBindControls(t *testing.T) {
	if os.Getenv("TUNGSTEN_REQUIRE_OBSERVER") != "1" {
		t.Skip("standalone build uses unmodified upstream binds")
	}
	for _, backend := range []conn.Bind{(*conn.StdNetBind)(nil), (*conn.WinRingBind)(nil)} {
		if _, ok := backend.(controlledBind); !ok {
			t.Fatalf("missing socket control on %T", backend)
		}
	}
}

// Opt in only in an isolated VM. Exercises real Windows sockets, without
// loading the driver or sending any datagrams.
func TestWindowsReservedBinds(t *testing.T) {
	if os.Getenv("TUNGSTEN_TEST_UDP_RESERVATION") != "1" {
		t.Skip("requires an isolated Windows VM and the packaged module")
	}
	plan := Plan{Peer: netip.MustParseAddrPort("192.0.2.2:51820")}
	r := plan.Reserve()
	if r == nil {
		t.Fatal("Windows port reservation unavailable")
	}
	defer r.Retire(true)
	probe := func(available bool) {
		t.Helper()
		plain := conn.NewStdNetBind()
		defer plain.Close()
		_, _, err := plain.Open(r.Port())
		denied := errors.Is(err, windows.WSAEACCES) || errors.Is(err, windows.WSAEADDRINUSE)
		if available && err != nil || !available && !denied {
			t.Fatalf("tokenless bind: want available=%v, got %v", available, err)
		}
	}
	probe(false)
	rio := conn.NewWinRingBind()
	if _, ok := rio.(*conn.WinRingBind); !ok {
		t.Fatal("registered I/O unavailable")
	}
	for _, backend := range []conn.Bind{conn.NewStdNetBind(), rio} {
		b := r.Bind(backend, plan.Peer)
		defer b.Close()
		for _, request := range []uint16{0, r.Port()} {
			fns, port, err := b.Open(request)
			if err != nil || len(fns) != 2 || port != r.Port() {
				t.Fatalf("%T did not bind both address families to the reserved port: %v", backend, err)
			}
			probe(false)
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
			probe(false)
		}
	}
	r.Retire(true)
	probe(true)
}
