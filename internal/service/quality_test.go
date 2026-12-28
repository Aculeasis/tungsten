package service

import (
	"testing"
	"time"

	"tungsten/internal/model"
)

func TestPacketLossOverLastTenMinutes(t *testing.T) {
	var w qualityWindow
	start := time.Now()
	for sec := 0; sec <= 1201; sec++ {
		// One initial loss and a burst at the one-minute mark.
		link := model.Link{Quality: "handshake", LossCount: 1, SampleCount: uint64(100 + sec*10)}
		if sec >= 60 {
			link.LossCount += 5
		}
		w.update(start.Add(time.Duration(sec)*time.Second), &link)
		wantLost, wantTotal := link.LossCount, link.SampleCount
		if sec >= 600 {
			wantLost, wantTotal = 5, 6000
		}
		if sec >= 660 {
			wantLost = 0
		}
		if link.RecentCount != wantLost || link.RecentTotal != wantTotal {
			t.Fatalf("at %ds got %d/%d, want %d/%d", sec, link.RecentCount, link.RecentTotal, wantLost, wantTotal)
		}
	}
	link := model.Link{Quality: "handshake", LossCount: 6, SampleCount: 12110}
	w.update(start.Add(31*time.Minute), &link)
	if link.RecentCount != 0 || link.RecentTotal != 0 || link.LossCount != 6 || link.SampleCount != 12110 {
		t.Fatalf("expected only session totals after idle, got %+v", link)
	}
}

func TestRecentWindowIsAllocationFree(t *testing.T) {
	var w qualityWindow
	now := time.Now()
	link := model.Link{SampleCount: 1}
	if n := testing.AllocsPerRun(1000, func() {
		link.SampleCount++
		now = now.Add(time.Second)
		w.update(now, &link)
	}); n != 0 {
		t.Fatal(n)
	}
}
