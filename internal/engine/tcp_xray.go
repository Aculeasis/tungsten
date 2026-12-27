package engine

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"

	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet"

	"tungsten/internal/model"
	"tungsten/internal/tcpinfo"
)

// Xray's system dialer is process-wide. The context carries the owning
// session's tracker through the dispatcher; sockets are never assigned by
// address, which could be shared by multiple profiles.
type tcpTrackerKey struct{}
type systemObserver struct{ base internet.DefaultSystemDialer }
type tcpFlow struct {
	tracker   *tcpTracker
	last      atomic.Pointer[trackedTCP]
	udpHeader int
}

var installObserver sync.Once

func installTCPObserver() {
	installObserver.Do(func() { internet.UseAlternativeSystemDialer(&systemObserver{}) })
}

func (d *systemObserver) DestIpAddress() xnet.IP { return d.base.DestIpAddress() }
func (d *systemObserver) Dial(ctx context.Context, src xnet.Address, dst xnet.Destination, opt *internet.SocketConfig) (net.Conn, error) {
	c, err := d.base.Dial(ctx, src, dst, opt)
	if flow, ok := ctx.Value(tcpTrackerKey{}).(*tcpFlow); err == nil && ok {
		switch socket := c.(type) {
		case *net.TCPConn:
			flow.last.Store(flow.tracker.add(socket))
		case *xnet.PacketConnWrapper:
			flow.observeUDP(socket, routeMTU)
		}
	}
	return c, err
}

const maxTrackedTCP = 256

type trackedTCP struct {
	conn     *net.TCPConn
	previous tcpinfo.Info
	index    int
}

func (slot *trackedTCP) freshRTT(info tcpinfo.Info) bool {
	return info.RTT > 0 && (info.RTT != slot.previous.RTT || info.BytesOut != slot.previous.BytesOut || info.BytesIn != slot.previous.BytesIn)
}

// All socket counters start at zero when Xray opens the transport. The
// first sample includes any bytes sent before the first UI refresh.
type tcpTotals struct {
	sent, retrans    uint64
	timeouts, probes uint64
	mss              int
	rttMS            float64
	rttAt            int64
	measured         bool
}

func (t *tcpTotals) add(slot *trackedTCP, info tcpinfo.Info) {
	if info.MSS > 0 {
		t.mss = int(info.MSS)
	}
	if delta, ok := tcpinfo.Delta(slot.previous, info); ok {
		t.sent += delta.BytesOut
		t.retrans += uint64(delta.BytesRetransmitted)
		t.timeouts += uint64(delta.TimeoutEpisodes)
		t.probes += uint64(delta.ProbeEpisodes)
	}
	slot.previous = info
	t.measured = true
}

func (t *tcpTotals) result() model.Link {
	if !t.measured {
		return model.Link{}
	}
	link := model.Link{Quality: "tcp", TCPMSS: t.mss, TCPTimeouts: t.timeouts, TCPProbes: t.probes}
	if t.rttMS > 0 {
		v := t.rttMS
		link.RTT = &v
		link.RTTAt = t.rttAt
	}
	if t.sent > 0 {
		v := min(100.0, 100*float64(t.retrans)/float64(t.sent))
		link.Loss = &v
		link.LossCount, link.SampleCount = t.retrans, t.sent
	}
	return link
}

type tcpTracker struct {
	mu         sync.Mutex
	udpPayload int
	slots      [maxTrackedTCP]*trackedTCP
	next       int
	dirty      bool
	closed     bool
	sampleMu   sync.Mutex
	totals     tcpTotals // protected by sampleMu, never held during dial
	lastSample time.Time
	cached     atomic.Pointer[model.Link]
}

func (t *tcpTracker) setUDPPayload(size int) {
	t.mu.Lock()
	if !t.closed && size != t.udpPayload {
		t.udpPayload = size
		t.dirty = true
	}
	t.mu.Unlock()
}

func (t *tcpTracker) add(c *net.TCPConn) *trackedTCP {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	slot := &trackedTCP{conn: c, index: t.next}
	t.slots[t.next] = slot
	t.next = (t.next + 1) % len(t.slots)
	// Mark stale, but keep the last valid result available to readers
	// while a different goroutine is taking the next sample.
	t.dirty = true
	return slot
}

// A short request can finish before the first periodic sample. Best effort:
// never queue behind another measurement or change Xray's *net.TCPConn type.
// The transport may outlive this logical connection (e.g. multiplexing), so
// keep the slot and advance its cumulative counters without counting twice.
func (flow *tcpFlow) beforeClose() {
	slot := flow.last.Load()
	t := flow.tracker
	if slot == nil || t == nil || !t.sampleMu.TryLock() {
		return
	}
	defer t.sampleMu.Unlock()
	t.mu.Lock()
	valid := t.slots[slot.index] == slot && !t.closed
	t.mu.Unlock()
	if !valid {
		return
	}
	info, err := tcpinfo.Sample(slot.conn)
	if err != nil || info.State != 4 {
		return
	}
	if slot.freshRTT(info) {
		t.totals.rttMS = float64(info.RTT) / float64(time.Millisecond)
		t.totals.rttAt = time.Now().Unix()
	}
	t.totals.add(slot, info)
	t.lastSample = time.Time{}
}

func (t *tcpTracker) close() {
	t.mu.Lock()
	t.closed = true
	clear(t.slots[:])
	t.cached.Store(nil)
	t.mu.Unlock()
}

func (t *tcpTracker) measure() model.Link {
	// Snapshot never waits behind another sampler. Dial only takes the short
	// registry lock; socket queries run outside it and off the packet path.
	if !t.sampleMu.TryLock() {
		if cached := t.cached.Load(); cached != nil {
			return *cached
		}
		return model.Link{}
	}
	defer t.sampleMu.Unlock()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return model.Link{}
	}
	if !t.dirty && time.Since(t.lastSample) < 900*time.Millisecond {
		if cached := t.cached.Load(); cached != nil {
			t.mu.Unlock()
			return *cached
		}
	}
	slots := t.slots
	t.dirty = false
	t.mu.Unlock()
	var rttSum float64
	var count int
	for i, slot := range slots {
		if slot == nil {
			continue
		}
		info, err := tcpinfo.Sample(slot.conn)
		if err != nil || info.State != 4 { // TCPSTATE_ESTABLISHED
			t.mu.Lock()
			if t.slots[i] == slot {
				t.slots[i] = nil
			}
			t.mu.Unlock()
			continue
		}
		if slot.freshRTT(info) {
			rttSum += float64(info.RTT) / float64(time.Millisecond)
			count++
		}
		t.totals.add(slot, info)
	}
	if count > 0 {
		t.totals.rttMS = rttSum / float64(count)
		t.totals.rttAt = time.Now().Unix()
	}
	// Keep the most recent measured RTT and the session ratio on idle.
	link := t.totals.result()
	t.lastSample = time.Now()
	t.mu.Lock()
	if !t.closed {
		link.UDPPayload = t.udpPayload
		t.cached.Store(&link)
	} else {
		link = model.Link{}
	}
	t.mu.Unlock()
	return link
}
