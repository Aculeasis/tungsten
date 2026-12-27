package tcpinfo

import (
	"math"
	"testing"
	"time"
)

func TestDelta(t *testing.T) {
	before := Info{ConnectionTime: time.Second, BytesOut: 20, BytesIn: 10, BytesRetransmitted: math.MaxUint32, SynRetransmits: 255}
	after := Info{ConnectionTime: 2 * time.Second, BytesOut: 30, BytesIn: 14, BytesRetransmitted: 2, SynRetransmits: 1}
	d, ok := Delta(before, after)
	if !ok || d.BytesOut != 10 || d.BytesIn != 4 || d.BytesRetransmitted != 3 || d.SynRetransmits != 2 {
		t.Fatalf("unexpected delta: %+v, %v", d, ok)
	}
	after.ConnectionTime = 0
	if _, ok := Delta(before, after); ok {
		t.Fatal("accepted reset clock")
	}
	after.ConnectionTime = 2 * time.Second
	after.BytesOut = 1
	if _, ok := Delta(before, after); ok {
		t.Fatal("accepted reset byte counter")
	}
}
