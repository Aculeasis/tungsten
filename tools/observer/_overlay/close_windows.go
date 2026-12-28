// This file is compiled in the pinned AmneziaWG conn package by tools/observer.
package conn

import (
	"errors"
	"io"
	"os"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn/winrio"
	"golang.org/x/sys/windows"
)

// Serialize lifecycle calls independently of the read lock held while a
// receiver is asleep. On failure keep the registered memory intact and
// report the failure to the owner of the UDP port reservation, including
// when only part of Open succeeded.
func (b *WinRingBind) Open(port uint16) ([]ReceiveFunc, uint16, error) {
	b.lifecycle.Lock()
	defer b.lifecycle.Unlock()
	if b.closeErr != nil {
		return nil, 0, b.closeErr
	}
	if b.isOpen.Load() != 0 {
		return nil, 0, ErrBindAlreadyOpen
	}
	return b.openRings(port)
}

func (b *WinRingBind) Close() error {
	b.lifecycle.Lock()
	defer b.lifecycle.Unlock()
	if err := b.closeRings(); err != nil {
		return err
	}
	return b.closeErr
}

func (b *WinRingBind) releaseRings() error {
	return errors.Join(b.v4.releaseRings(), b.v6.releaseRings())
}

// closesocket cancels the I/O but can return before all completions are
// available. RIODeregisterBuffer requires that no request use the buffer.
// The bind's exclusive lock has already stopped all senders and receivers.
func (af *afWinRingBind) releaseRings() error {
	if af.sock != 0 && af.sock != windows.InvalidHandle {
		if err := windows.Closesocket(af.sock); err != nil {
			return os.NewSyscallError("closesocket", err)
		}
	}
	af.sock = 0
	if af.rq != 0 {
		if err := drainCompletions(af.rx.cq, af.incoming.outstanding, nil); err != nil {
			return err
		}
		if err := drainCompletions(af.tx.cq, af.outgoing.registered-af.outgoing.count, &af.outgoing); err != nil {
			return err
		}
		af.rq = 0
	}
	af.outgoing.unregister(winrio.DeregisterBuffer)
	af.CloseAndZero()
	return nil
}

func drainCompletions(cq winrio.Cq, count int, tx *sendQueue) error {
	if count < 0 || count > packetsPerRing {
		return io.ErrNoProgress
	}
	var results [64]winrio.Result
	deadline := time.Now().Add(time.Second)
	for count > 0 {
		n := winrio.DequeueCompletion(cq, results[:min(len(results), count)])
		if n == 0 {
			if time.Now().After(deadline) {
				return os.NewSyscallError("RIODequeueCompletion", os.ErrDeadlineExceeded)
			}
			time.Sleep(time.Millisecond)
		} else if tx != nil {
			if err := tx.complete(results[:n]); err != nil {
				return err
			}
		}
		count -= int(n)
	}
	return nil
}
