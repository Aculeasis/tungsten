package engine

import (
	"math"
	"testing"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
)

func TestPassiveMetrics(t *testing.T) {
	var q wgQuality
	var p device.Peer
	q.attach(&p)
	v, _ := q.peers.Load(&p)
	rx := &v.(*wgPeer).rx
	check := func(expected float64) {
		t.Helper()
		loss := q.sample().Loss
		if expected < 0 {
			if loss != nil {
				t.Fatalf("expected no data, got %f", *loss)
			}
			return
		}
		if loss == nil || math.Abs(*loss-expected) > 1e-8 {
			t.Fatalf("expected %.5f, span %d, received %d", expected, rx.span, rx.seen)
		}
	}
	check(-1)
	rx.accept(1, 99)
	check(-1)
	rx.accept(1, 102)
	check(50)
	rx.accept(1, 101)
	check(25)
	rx.accept(1, 100)
	check(0)
	rx.accept(1, 98)
	check(0)
	rx.accept(2, 0)
	rx.accept(2, 1)
	check(0)
	rx.accept(1, 104)
	check(100.0 / 9)
	rx.accept(2, 2)
	rx.accept(1, 103)
	check(0)
	q.log("%v - Received handshake response", &p)
	if q.sample().RTT != nil {
		t.Fatal("unpaired handshake")
	}
	q.log("%v - Sending handshake initiation", &p)
	v.(*wgPeer).started = handshakeClock() - qpcFrequency()*28/1000
	q.log("%v - Received handshake response", &p)
	ms := q.sample().RTT
	if ms == nil || *ms < 28 || *ms > 1000 {
		t.Fatal("handshake timing")
	}
	var burst wgQuality
	burst.attach(&p)
	s, _ := burst.peers.Load(&p)
	for i := range uint64(53) {
		if i != 5 {
			s.(*wgPeer).rx.accept(3, i)
		}
	}
	if loss := burst.sample().Loss; loss == nil || math.Abs(*loss-100.0/53) > 1e-8 {
		t.Fatal("idle after non-aligned burst must keep the actual denominator")
	}
}
func TestIndependentSinglePacketsDoNotMeasureLoss(t *testing.T) {
	var q wgQuality
	var p device.Peer
	q.attach(&p)
	v, _ := q.peers.Load(&p)
	rx := &v.(*wgPeer).rx
	rx.accept(1, 2000)
	rx.accept(2, 1)
	if q.sample().Loss != nil {
		t.Fatal("two independent sequence numbers do not establish zero loss")
	}
	rx.accept(2, 3)
	if link := q.sample(); link.LossCount != 1 || link.SampleCount != 4 || link.Loss == nil || *link.Loss != 25 {
		t.Fatal("missing packet after the first comparable pair")
	}
}

func BenchmarkWGObservation(b *testing.B) {
	var r reception
	observe := r.accept
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		observe(123, uint64(i))
	}
	if r.seen != uint64(b.N) {
		b.Fatal(r.seen)
	}
}
