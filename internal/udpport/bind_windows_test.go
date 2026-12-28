//go:build windows && amd64

package udpport

import (
	"errors"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
)

const (
	testPort  = 53001
	plainPort = 53002
)

type fakeBind struct {
	conn.Bind
	control  func(uintptr) error
	selected uint16
	opens    []uint16
	onClose  func() error
	closes   int
}

func (b *fakeBind) SetBindControl(f func(uintptr) error) { b.control = f }

func (b *fakeBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.opens = append(b.opens, port)
	if b.control != nil {
		for _, socket := range []uintptr{4, 6} {
			if err := b.control(socket); err != nil {
				return nil, 0, err
			}
		}
		return nil, b.selected, nil
	}
	if port == 0 {
		port = plainPort
	}
	return nil, port, nil
}

func (b *fakeBind) Close() error {
	b.closes++
	if b.onClose != nil {
		return b.onClose()
	}
	return nil
}

func fakeReservation() (*Reservation, *atomic.Int32) {
	released := new(atomic.Int32)
	return &Reservation{
		peer: netip.MustParseAddrPort("192.0.2.2:51820"), port: testPort,
		control: func(uintptr) error { return nil },
		release: func() { released.Add(1) },
	}, released
}

func checkOpen(t *testing.T, b conn.Bind, port, want uint16) {
	t.Helper()
	if _, got, err := b.Open(port); err != nil || got != want {
		t.Fatalf("Open(%d) returned %d, %v, want %d", port, got, err, want)
	}
}

func TestOneOwnerAcrossReopen(t *testing.T) {
	r, released := fakeReservation()
	base := &fakeBind{selected: testPort}
	a := r.Bind(base, r.peer)
	b := r.Bind(&fakeBind{selected: testPort}, r.peer)
	checkOpen(t, a, 0, testPort)
	if _, _, err := a.Open(0); !errors.Is(err, conn.ErrBindAlreadyOpen) || base.control != nil {
		t.Fatal("duplicate open or lingering control callback", err)
	}
	for range 2 {
		checkOpen(t, b, 0, plainPort)
		b.Close()
	}
	a.Close()
	checkOpen(t, a, testPort, testPort)
	a.Close()
	a.Close()
	if released.Load() != 0 || !slices.Equal(base.opens, []uint16{0, 0}) || base.closes != 2 {
		t.Fatal("reservation lost between opens")
	}
	checkOpen(t, b, 0, testPort)
	r.Retire(true)
	if released.Load() != 0 {
		t.Fatal("released while transport was still live")
	}
	b.Close()
	r.Retire(true)
	checkOpen(t, a, 0, plainPort)
	a.Close()
	if released.Load() != 1 {
		t.Fatal("expected exactly one release")
	}
}

func TestChangedPeerAndFixedPort(t *testing.T) {
	r, released := fakeReservation()
	other := netip.MustParseAddrPort("192.0.2.2:51821")
	for _, peer := range []netip.AddrPort{other, {}} {
		base := &fakeBind{selected: testPort}
		b := r.Bind(base, peer)
		checkOpen(t, b, 0, plainPort)
		b.Close()
		checkOpen(t, b, 48000, 48000)
		b.Close()
		// A fixed ListenPort may have been added after interception began.
		checkOpen(t, b, testPort, testPort)
		b.Close()
		if !slices.Equal(base.opens, []uint16{0, 48000, 0}) {
			t.Fatal("explicit port changed or bypassed reservation")
		}
	}
	r.Retire(true)
	if released.Load() != 1 {
		t.Fatal("holder leaked")
	}
}

func TestReservationFallback(t *testing.T) {
	for _, failure := range []uintptr{4, 6, 0} {
		r, released := fakeReservation()
		r.control = func(socket uintptr) error {
			if socket == failure {
				return errAssociate
			}
			return nil
		}
		// Zero simulates success on both sockets but a wrong selected port.
		base := &fakeBind{selected: testPort + 10}
		b := r.Bind(base, r.peer)
		checkOpen(t, b, 0, plainPort)
		if base.control != nil || base.closes != 1 || len(base.opens) != 2 || released.Load() != 0 {
			t.Fatalf("failure on %d left a partial bind or dropped protection", failure)
		}
		next := r.Bind(&fakeBind{selected: testPort}, r.peer)
		r.control = func(uintptr) error { return nil }
		checkOpen(t, next, 0, testPort)
		b.Close()
		next.Close()
		r.Retire(true)
		if released.Load() != 1 {
			t.Fatal("cleanup failed")
		}
	}
}

func TestRetireDuringBind(t *testing.T) {
	for _, opening := range []bool{true, false} {
		r, released := fakeReservation()
		base := &fakeBind{selected: testPort}
		b := r.Bind(base, r.peer)
		entered, resume := make(chan struct{}), make(chan struct{})
		pause := func() error {
			close(entered)
			<-resume
			return nil
		}
		if opening {
			r.control = func(fd uintptr) error {
				if fd == 4 {
					return pause()
				}
				return nil
			}
		} else {
			base.onClose = pause
		}
		done := make(chan error, 1)
		go func() {
			if _, _, err := b.Open(0); err != nil {
				done <- err
				return
			}
			done <- b.Close()
		}()
		select {
		case <-entered:
		case err := <-done:
			t.Fatal("expected a pending socket operation", err)
		}
		retired := make(chan struct{})
		go func() { r.Retire(true); close(retired) }()
		select {
		case <-retired:
		case <-time.After(2 * time.Second):
			close(resume)
			t.Fatal("holder lock held across a socket operation")
		}
		if released.Load() != 0 {
			t.Error("released during a socket operation")
		}
		close(resume)
		if err := <-done; err != nil || released.Load() != 1 {
			t.Fatal("incomplete teardown", err)
		}
	}
}

func TestUnconfirmedCloseRetainsPort(t *testing.T) {
	for _, filterClosed := range []bool{true, false} {
		r, released := fakeReservation()
		base := &fakeBind{selected: testPort}
		if filterClosed {
			base.onClose = func() error { return errors.New("synthetic close failure") }
		}
		b := r.Bind(base, r.peer)
		checkOpen(t, b, 0, testPort)
		r.Retire(filterClosed)
		b.Close()
		r.Retire(true)
		if released.Load() != 0 {
			t.Fatal("unconfirmed close allowed port reuse")
		}
	}
}
