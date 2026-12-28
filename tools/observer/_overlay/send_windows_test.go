// This file is compiled in the pinned AmneziaWG conn package by tools/observer.
package conn

import (
	"errors"
	"io"
	"testing"
	"unsafe"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn/winrio"
	"golang.org/x/sys/windows"
)

// No RIO initialization or socket calls. Run against the observer modfile
// with go test -run '^TestTungstenSend' github.com/amnezia-vpn/amneziawg-go/v3/conn.
func TestTungstenSendRegistrations(t *testing.T) {
	s := new(sendStorage)
	for _, limit := range []int{0, 1, packetsPerRing - 1, packetsPerRing, packetsPerRing} {
		q := sendQueue{storage: s}
		calls := 0
		err := q.register(packetsPerRing, func(base unsafe.Pointer, length uint32) (winrio.BufferId, error) {
			if calls == limit {
				return 0, io.ErrUnexpectedEOF
			}
			if base != unsafe.Pointer(&s.packets[calls]) || length != 2048 {
				t.Fatal("wrong send registration", calls, length)
			}
			calls++
			return winrio.BufferId(calls * 3), nil
		})
		if calls != limit || q.registered != limit || q.count != limit || (limit == packetsPerRing && err != nil) ||
			(limit < packetsPerRing && !errors.Is(err, io.ErrUnexpectedEOF)) {
			t.Fatal("incorrect registration count or error", limit, calls, q.registered, err)
		}
		for i := range limit {
			d := s.buffers[i]
			if d.data.Id != winrio.BufferId((i+1)*3) || d.addr.Id != d.data.Id ||
				d.addr.Offset != 0 || d.addr.Length != 32 || d.data.Offset != 32 || d.data.Length != 0 {
				t.Fatal("wrong descriptor pair", i, d)
			}
		}
		released := 0
		unregister := func(id winrio.BufferId) {
			released++
			if id != winrio.BufferId(released*3) {
				t.Fatal("wrong registration released", id)
			}
		}
		q.unregister(unregister)
		q.unregister(unregister)
		if released != limit || q.storage != nil {
			t.Fatal("partial cleanup", limit, released)
		}
	}
}

func TestTungstenSendGrowth(t *testing.T) {
	var af afWinRingBind
	defer af.tx.CloseAndZero()
	if err := af.reserveSendStorage(); err != nil {
		t.Fatal(err)
	}
	q := &af.outgoing
	calls := 0
	register := func(base unsafe.Pointer, length uint32) (winrio.BufferId, error) {
		if calls == sendChunk+1 {
			return 0, windows.WSAENOBUFS
		}
		if base != unsafe.Pointer(&q.storage.packets[calls]) {
			t.Fatal("registration reused an active slot")
		}
		calls++
		return winrio.BufferId(calls), nil
	}
	if err := q.grow(register); err != nil {
		t.Fatal(err)
	}
	for q.count > 0 {
		q.submitted(q.free[q.count-1], nil)
	}
	if err := q.grow(register); !errors.Is(err, windows.WSAENOBUFS) {
		t.Fatalf("partial growth: %v", err)
	}
	if q.registered != sendChunk+1 || q.count != 1 || q.free[0] != sendChunk {
		t.Fatal("growth lost an active or newly registered send")
	}
	q.submitted(q.free[0], nil)
	if err := q.complete([]winrio.Result{{RequestContext: sendChunk + 1}, {RequestContext: 1}}); err != nil ||
		q.registered-q.count != sendChunk-1 {
		t.Fatal("incorrect drain count across allocations")
	}
}

func TestTungstenSendReservedPages(t *testing.T) {
	var af afWinRingBind
	defer af.tx.CloseAndZero()
	if err := af.reserveSendStorage(); err != nil {
		t.Fatal(err)
	}
	q := &af.outgoing
	count := 0
	for q.registered < packetsPerRing {
		err := q.grow(func(base unsafe.Pointer, length uint32) (winrio.BufferId, error) {
			// Exercise the real page commits, without registering any socket.
			b := unsafe.Slice((*byte)(base), length)
			b[0], b[len(b)-1] = 1, 2
			count++
			return winrio.BufferId(count), nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := range q.storage.packets {
		p := &q.storage.packets[i]
		if p.data[len(p.data)-1] != 2 || q.storage.buffers[i].data.Id != winrio.BufferId(i+1) {
			t.Fatalf("committed storage overwritten at slot %d", i)
		}
	}
}

func TestTungstenSendSubmission(t *testing.T) {
	q := sendQueue{registered: 2, count: 2}
	if q.submitted(1, windows.WSAENOBUFS) || q.count != 2 || q.posted != 0 || q.inUse[1] {
		t.Fatal("synchronous rejection consumed a slot")
	}
	if !q.submitted(1, windows.ERROR_IO_PENDING) || !q.submitted(0, nil) ||
		q.count != 0 || q.posted != 2 || !q.inUse[0] || !q.inUse[1] {
		t.Fatal("accepted send did not retain its slot")
	}
	if err := q.complete([]winrio.Result{{RequestContext: 1}}); err != nil ||
		q.count != 1 || q.inUse[0] || !q.inUse[1] {
		t.Fatal("completion released the wrong slot", err)
	}
}

func TestTungstenSendCompletions(t *testing.T) {
	q := sendQueue{registered: packetsPerRing, posted: 32, stalled: true}
	for i := range q.inUse {
		q.inUse[i] = true
	}
	if err := q.complete(nil); err != nil || !q.stalled || q.count != 0 {
		t.Fatal("busy ring released without a completion", err)
	}
	if err := q.complete([]winrio.Result{{RequestContext: packetsPerRing}, {RequestContext: 1, Status: 1}}); err != nil ||
		q.stalled || q.posted != 0 || q.count != 2 || q.free[0] != packetsPerRing-1 || q.free[1] != 0 {
		t.Fatal("out-of-order or failed completion lost", err)
	}
	for _, tag := range []uint64{0, 1, packetsPerRing + 1} {
		if err := q.complete([]winrio.Result{{RequestContext: tag}}); !errors.Is(err, io.ErrNoProgress) || q.count != 2 {
			t.Fatal("invalid or duplicate completion released a slot", tag, err)
		}
	}
}
