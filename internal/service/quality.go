package service

import (
	"time"

	"tungsten/internal/model"
)

const packetLossWindow = 10 * time.Minute

// One bounded ring per active profile, sampled once a second by the service.
// Keep both endpoints so a full window has a baseline to subtract.
// There is no timer, clock read or allocation for this window per packet.
type qualityWindow struct {
	first   time.Time
	samples [packetLossWindow/time.Second + 1]qualityPoint
	next    int
}
type qualityPoint struct {
	at          time.Time
	lost, total uint64
}

func (w *qualityWindow) update(now time.Time, link *model.Link) {
	link.RecentCount, link.RecentTotal = 0, 0
	if link.SampleCount == 0 {
		return
	}
	if w.first.IsZero() {
		w.first = now
	}
	window := packetLossWindow
	if link.Quality == "tcp" {
		window = time.Minute
	}
	samples := w.samples[:window/time.Second+1]
	cur := qualityPoint{at: now, lost: link.LossCount, total: link.SampleCount}
	samples[w.next] = cur
	w.next = (w.next + 1) % len(samples)
	base := qualityPoint{}
	if now.Sub(w.first) >= window {
		// Ignore samples before the window after a long pause.
		// Allow half a tick of scheduling jitter at the boundary.
		base = cur
		for i := range samples {
			p := samples[i]
			if p.at.Before(base.at) && now.Sub(p.at) <= window+500*time.Millisecond {
				base = p
			}
		}
	}
	if cur.total <= base.total {
		return
	}
	link.RecentTotal = cur.total - base.total
	// A late WG packet can correct a gap in an earlier time window.
	// An unsigned subtraction here would report a huge false loss.
	if cur.lost > base.lost {
		link.RecentCount = cur.lost - base.lost
	}
}
