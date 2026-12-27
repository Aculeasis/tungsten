package service

import (
	"time"

	"tungsten/internal/model"
)

// One bounded ring per active profile, sampled by the service tick only.
// There is no timer, clock read or allocation for this window per packet.
type qualityWindow struct {
	first   time.Time
	samples [61]qualityPoint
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
	cur := qualityPoint{at: now, lost: link.LossCount, total: link.SampleCount}
	w.samples[w.next] = cur
	w.next = (w.next + 1) % len(w.samples)
	base := qualityPoint{}
	if now.Sub(w.first) >= time.Minute {
		// If there was a long pause, never attribute bytes spanning that
		// pause to the last minute. A missing interval is not a zero.
		base = cur
		for i := range w.samples {
			p := w.samples[i]
			if p.at.Before(base.at) && now.Sub(p.at) <= time.Minute+500*time.Millisecond {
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
