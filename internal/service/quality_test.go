package service

import (
	"testing"
	"time"

	"tungsten/internal/model"
)

func TestRecentQualityReflectsBurstsAndIdle(t *testing.T) {
	var w qualityWindow
	start := time.Now()
	check := func(second int, lost, total, expectedLoss, expectedTotal uint64) {
		t.Helper()
		link := model.Link{LossCount: lost, SampleCount: total}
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
