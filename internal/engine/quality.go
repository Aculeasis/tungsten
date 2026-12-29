package engine

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"tungsten/internal/model"
)

// One sequential receiver per peer writes these counters. Input contains
// only accepted packets. The protocol has already rejected duplicates.
// Epochs can overlap briefly during rotation. A first observation does
// not imply any loss before it, and there is no invented tail on idle.
type epoch struct {
	id        uint32
	used      bool
	low, high uint64
}

type reception struct {
	epochs                          [3]epoch
	active                          int
	span, seen                      uint64
	publishedSeen, publishedMissing atomic.Uint64
}

func (r *reception) accept(id uint32, n uint64) {
	e := &r.epochs[r.active]
	if !e.used || e.id != id {
		e = nil
		for i := range r.epochs {
			if r.epochs[i].used && r.epochs[i].id == id {
				e = &r.epochs[i]
				break
			}
		}
		if e == nil {
			r.active = (r.active + 1) % len(r.epochs)
			e = &r.epochs[r.active]
			*e = epoch{id: id, used: true, low: n, high: n}
			r.span++
			r.seen++
			// Until at least one pair has been seen in a single epoch,
			// independent sequence numbers cannot establish even 0% loss.
			if r.publishedSeen.Load() != 0 {
				r.publishedSeen.Store(r.seen)
			}
			return
		}
	}
	contiguous := n == e.high+1
	if n > e.high {
		r.span += n - e.high
		e.high = n
	} else if n < e.low {
		r.span += e.low - n
		e.low = n
	}
	r.seen++
	// A single atomic store for contiguous packets keeps the denominator
	// exact even when a short burst is followed by a long idle period.
	if !contiguous {
		r.publishedMissing.Store(r.span - min(r.span, r.seen))
	}
	r.publishedSeen.Store(r.seen)
}

type wgPeer struct {
	rx         reception
	mu         sync.Mutex
	started    int64
	unanswered uint64
	firstSend  int64
	confirmed  int64
}
type handshakeRTT struct {
	nanos, at int64
}
type wgQuality struct {
	peers         sync.Map // *device.Peer -> *wgPeer
	rtt           atomic.Pointer[handshakeRTT]
	gaveUp        atomic.Bool
	attemptLimit  uint64
	retryInterval time.Duration
}

func newWGQuality(maxAttempts, rekeyTimeout string) *wgQuality {
	upper := func(value string, fallback uint32) uint32 {
		var r device.UintRange
		if value != "" && r.FromString(value) == nil && !r.IsZero() {
			return r.Hi()
		}
		return fallback
	}
	// Match the pinned engine's "giving up" threshold (maxAttempts + 2
	// transmissions). A range must allow even its longest retry sequence.
	return &wgQuality{
		attemptLimit:  uint64(upper(maxAttempts, device.MaxTimerHandshakes)) + 2,
		retryInterval: time.Duration(upper(rekeyTimeout, uint32(device.RekeyTimeout/time.Second))) * time.Second,
	}
}

func (q *wgQuality) attach(p *device.Peer) {
	stats := new(wgPeer)
	q.peers.Store(p, stats)
	if observer, ok := any(p).(interface{ ObserveInbound(func(uint32, uint64)) }); ok {
		observer.ObserveInbound(stats.rx.accept)
	}
}

// A payload reply can arrive before the device reports that its old
// handshake ran out of retries. That timeout no longer describes the link.
func (q *wgQuality) replied(p *device.Peer) {
	if v, ok := q.peers.Load(p); ok {
		a := v.(*wgPeer)
		a.mu.Lock()
		a.unanswered = 0
		a.mu.Unlock()
	}
}

func (q *wgQuality) log(format string, args ...any) {
	const (
		sent      = "%v - Sending handshake initiation"
		received  = "%v - Received handshake initiation"
		response  = "%v - Received handshake response"
		exhausted = "%s - Handshake did not complete after %d attempts, giving up"
	)
	switch format {
	case exhausted, sent, received, response:
	default:
		return
	}
	if len(args) == 0 {
		return
	}
	p, ok := args[0].(*device.Peer)
	if !ok {
		return
	}
	v, ok := q.peers.Load(p)
	if !ok {
		return
	}
	a := v.(*wgPeer)
	counter, observed := any(p).(interface{ LatestHandshakeNano() int64 })
	a.mu.Lock()
	defer a.mu.Unlock()
	now := handshakeClock()
	if format == sent {
		// The packaged peer reports confirmation even on remote initiation.
		if observed {
			if stamp := counter.LatestHandshakeNano(); stamp != a.confirmed {
				a.confirmed, a.unanswered = stamp, 0
			}
		}
		// Queued data can restart native retries. Require both the full
		// window and the actual attempts, even with zero-based ranges.
		if a.unanswered == 0 {
			a.firstSend = now
		}
		a.started = now
		a.unanswered++
		if q.attemptLimit > 0 && a.unanswered > q.attemptLimit &&
			uint64(time.Duration(handshakeElapsed(a.firstSend, now))/q.retryInterval) >= q.attemptLimit {
			q.gaveUp.Store(true)
		}
		return
	}
	if format == exhausted && a.unanswered > 0 {
		q.gaveUp.Store(true)
	}
	if format == response {
		if dt := handshakeElapsed(a.started, now); dt > 0 {
			q.rtt.Store(&handshakeRTT{nanos: dt, at: time.Now().Unix()})
		}
	}
	a.started = 0
	if format != received || !observed {
		a.unanswered = 0
	}
}

func (q *wgQuality) sample() model.Link {
	link := model.Link{Quality: "handshake"}
	if dt := q.rtt.Load(); dt != nil {
		ms := float64(dt.nanos) / float64(time.Millisecond)
		link.RTT = &ms
		link.RTTAt = dt.at
	}
	var missing, total uint64
	q.peers.Range(func(_, item any) bool {
		r := &item.(*wgPeer).rx
		// Form the denominator from observed and missing counts together.
		// Reading during a large gap cannot yield more losses than packets.
		lost := r.publishedMissing.Load()
		if span := r.publishedSeen.Load() + lost; span > 1 {
			total += span
			missing += lost
		}
		return true
	})
	if total > 1 {
		loss := 100 * float64(missing) / float64(total)
		link.Loss = &loss
		link.LossCount, link.SampleCount = missing, total
	}
	return link
}
