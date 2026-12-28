//go:build windows && amd64

package udpport

import (
	"errors"
	"net/netip"
	"sync"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
)

// The packaged backends call control synchronously for each family just
// before bind. A regular module build lacks this optional integration.
type controlledBind interface {
	conn.Bind
	SetBindControl(func(uintptr) error)
}

type reservedBind struct {
	controlledBind
	reservation *Reservation
	samePeer    bool
	mu          sync.Mutex
	open        bool
}

func (r *Reservation) Bind(base conn.Bind, peer netip.AddrPort) conn.Bind {
	b, ok := base.(controlledBind)
	if r == nil || !ok {
		return base
	}
	return &reservedBind{controlledBind: b, reservation: r, samePeer: peer == r.peer}
}

func (b *reservedBind) claim(port uint16) bool {
	r := b.reservation
	r.mu.Lock()
	defer r.mu.Unlock()
	// A re-open may request the previously selected port explicitly. Also
	// honor a fixed ListenPort added after this capture was started. Never
	// substitute a different port or lend the reservation to two sessions.
	wantsPort := port == r.port || port == 0 && b.samePeer
	if !wantsPort || r.retired || r.owner != nil {
		return false
	}
	r.owner = b
	return true
}

func (b *reservedBind) unclaim(closed bool) {
	r := b.reservation
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == b {
		r.owner = nil
		if !closed {
			// Ownership could not be returned safely. Keep the reservation
			// until process exit as for an unconfirmed filter close.
			r.retired = true
			r.release = nil
		}
		r.releaseIfIdle()
	}
}

func (b *reservedBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	if b.claim(port) {
		b.SetBindControl(b.reservation.control)
		// With a token, port zero selects the single reserved port. The
		// backend then uses that port for the second address family.
		fns, actual, err := b.controlledBind.Open(0)
		b.SetBindControl(nil)
		if err == nil && actual == b.reservation.port {
			b.open = true
			return fns, actual, nil
		}
		if errors.Is(err, conn.ErrBindAlreadyOpen) {
			b.unclaim(false)
			return nil, 0, err
		}
		closeErr := b.controlledBind.Close()
		b.unclaim(closeErr == nil)
		if closeErr != nil {
			return nil, 0, closeErr
		}
	}
	// Unsupported options or a failed association leave the port reserved
	// and unreachable to other apps. Retry using the original WG request.
	fns, actual, err := b.controlledBind.Open(port)
	b.open = err == nil
	return fns, actual, err
}

func (b *reservedBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return nil
	}
	err := b.controlledBind.Close()
	b.open = false
	b.unclaim(err == nil)
	return err
}
