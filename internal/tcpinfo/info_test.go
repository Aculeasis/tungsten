package tcpinfo

import (
	"math"
	"testing"
	"time"
)

func TestTimeoutDelta(t *testing.T) {
	before := Info{ConnectionTime: time.Second, BytesOut: 20, BytesIn: 10, TimeoutEpisodes: math.MaxUint32}
	after := Info{ConnectionTime: 2 * time.Second, BytesOut: 30, BytesIn: 14, TimeoutEpisodes: 2}
	d, ok := TimeoutDelta(before, after)
	if !ok || d != 3 {
		t.Fatalf("unexpected delta: %+v, %v", d, ok)
	}
	after.ConnectionTime = 0
	if _, ok := TimeoutDelta(before, after); ok {
		t.Fatal("accepted reset clock")
	}
	after.ConnectionTime = 2 * time.Second
	after.BytesOut = 1
	if _, ok := TimeoutDelta(before, after); ok {
		t.Fatal("accepted reset byte counter")
	}
}
