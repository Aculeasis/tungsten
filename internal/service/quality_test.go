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

func TestTCPRetriesOverLastMinute(t *testing.T) {
	var w qualityWindow
	start := time.Now()
	check := func(second int, lost, total, expectedLoss, expectedTotal uint64) {
		t.Helper()
		link := model.Link{Quality: "tcp", LossCount: lost, SampleCount: total}
		w.update(start.Add(time.Duration(second)*time.Second), &link)
		if link.RecentCount != expectedLoss || link.RecentTotal != expectedTotal || link.SampleCount != total || link.LossCount != lost {
			t.Fatalf("at %d got %+v expected %d/%d", second, link, expectedLoss, expectedTotal)
		}
	}
	check(0, 0, 100, 0, 100)
	for sec := 1; sec < 60; sec++ {
		n := uint64(100 + sec*10)
		check(sec, 0, n, 0, n)
	}
	check(60, 5, 700, 5, 600)
	check(61, 5, 710, 5, 600)
	for sec := 62; sec <= 120; sec++ {
		n := uint64(100 + sec*10)
		lost := uint64(5)
		if sec == 120 {
			lost = 0
		}
		check(sec, 5, n, lost, 600)
	}
	check(121, 3, 1310, 0, 600)
	check(190, 3, 1510, 0, 0)
	check(191, 3, 1510, 0, 0)
	check(192, 4, 1520, 1, 10)
	check(262, 4, 1520, 0, 0)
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
