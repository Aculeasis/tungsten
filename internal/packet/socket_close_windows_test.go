//go:build windows && amd64

package packet

import (
	"encoding/binary"
	"testing"
)

func socketClose(endpoint uint64, at int64) divertAddress {
	a := divertAddress{Flags: 7 << 8, Timestamp: at}
	binary.LittleEndian.PutUint64(a.Data[:], endpoint)
	a.Data[56] = 17
	return a
}

func TestUDPClosePortReuseWithoutConnect(t *testing.T) {
	for _, version := range []byte{4, 6} {
		for _, directFirst := range []bool{true, false} {
			o := newOwners()
			c, wire := testCapture(func(f Flow) Route {
				if (f.PID == 123) == directFirst {
					return Route{}
				}
				return Route{Block: true, Profile: "blocked"}
			})
			p := syntheticPacket(version, 17, 0)
			info, _ := parsePacket(p)
			key := keyFor(info.flow)
			c.handleSocket(o, socketConnect(key, 100, 123, 10))
			c.handlePacket(p, &divertAddress{Timestamp: 20})
			first := c.flows[key]
			if first == nil || (wire.count == 1) != directFirst {
				t.Fatal("unexpected initial decision")
			}
			// The hint must expire for identification without losing the CLOSE pairing.
			h := o.hints[key]
			h.at -= 1_000_000_000
			o.hints[key] = h
			if o.hint(info.flow) != 0 {
				t.Fatal("expired hint still used")
			}
			c.handleSocket(o, socketClose(100, 30))
			c.identify = func(f Flow, _ *udpBatch) Flow { f.PID, f.App = 456, "next.exe"; return f }
			c.handlePacket(p, &divertAddress{Timestamp: 40})
			if second := c.flows[key]; second == nil || second.flow.PID != 456 || wire.count != 1 || first.ctx.Err() == nil {
				t.Fatalf("IPv%d directFirst=%v: stale UDP decision after port reuse", version, directFirst)
			}
			c.cancel()
		}
	}
}

func TestUDPCloseDelayedEvents(t *testing.T) {
	c, _ := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	o := newOwners()
	p := syntheticPacket(4, 17, 0)
	info, _ := parsePacket(p)
	key := keyFor(info.flow)
	c.handleSocket(o, socketConnect(key, 100, 123, 10))
	c.handleSocket(o, socketConnect(key, 101, 123, 30))
	c.handlePacket(p, &divertAddress{Timestamp: 40})
	current := c.flows[key]
	for _, event := range []divertAddress{
		socketClose(100, 50),             // old endpoint
		socketClose(101, 20),             // reused endpoint
		socketConnect(key, 100, 456, 10), // old tuple
		socketConnect(key, 101, 456, 10), // old endpoint incarnation
	} {
		c.handleSocket(o, event)
		if h := o.hints[key]; h.endpoint != 101 || h.pid != 123 || c.flows[key] != current {
			t.Fatal("stale event displaced the current socket")
		}
	}
	c.handleSocket(o, socketClose(101, 35)) // newer packet from the same PID
	c.handleSocket(o, socketClose(101, 50)) // duplicate
	if c.flows[key] != current || len(o.endpoints) != 0 || len(o.hints) != 0 {
		t.Fatal("late close retired a newer flow or retained stale hints")
	}
}

func TestSocketClosePreservesUnrelatedFlows(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proto byte
		pid   uint32
		relay bool
	}{
		{"tcp", 6, 123, false}, {"different owner", 17, 456, false}, {"pending relay", 17, 123, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := testCapture(func(Flow) Route { return Route{} })
			defer c.cancel()
			o := newOwners()
			p := syntheticPacket(4, tc.proto, 2)
			info, _ := parsePacket(p)
			key := keyFor(info.flow)
			c.handleSocket(o, socketConnect(key, 100, tc.pid, 10))
			c.handlePacket(p, &divertAddress{Timestamp: 20})
			s := c.flows[key]
			if tc.relay {
				s.route.Profile = "active"
			}
			closeEvent := socketClose(100, 30)
			closeEvent.Data[56] = tc.proto
			c.handleSocket(o, closeEvent)
			if c.flows[key] != s || s.ctx.Err() != nil {
				t.Fatal("unrelated flow was interrupted")
			}
		})
	}
}

func TestUDPCloseRequiresConfirmedBinding(t *testing.T) {
	p := syntheticPacket(4, 17, 0)
	info, _ := parsePacket(p)
	key := keyFor(info.flow)
	for _, tc := range []struct {
		name    string
		pid     uint32
		at      int64
		rebound bool
	}{
		{"unknown time", 123, 0, false},
		{"system", 4, 10, false},
		{"rebound to unspecified address", 123, 10, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newOwners()
			c, _ := testCapture(func(Flow) Route { return Route{} })
			defer c.cancel()
			c.handleSocket(o, socketConnect(key, 100, tc.pid, tc.at))
			c.handlePacket(p, &divertAddress{Timestamp: 20})
			if tc.rebound {
				next := socketConnect(key, 100, 123, 25)
				clear(next.Data[36:52])
				c.handleSocket(o, next)
			}
			events := c.ownerEvents
			c.handleSocket(o, socketClose(100, 30))
			if c.flows[key] == nil || len(o.endpoints) != 0 || len(o.hints) != 0 || c.ownerEvents != events {
				t.Fatal("unconfirmed close affected a cached decision or retained a binding")
			}
		})
	}
}

func TestUDPCloseDuringAttribution(t *testing.T) {
	o := newOwners()
	p := syntheticPacket(4, 17, 0)
	info, _ := parsePacket(p)
	key := keyFor(info.flow)
	c, wire := testCapture(nil)
	defer c.cancel()
	c.handleSocket(o, socketConnect(key, 100, 123, 10))
	c.identify = func(f Flow, _ *udpBatch) Flow { f.PID, f.App = o.hint(f), "synthetic.exe"; return f }
	c.decide = func(f Flow) Route {
		c.handleSocket(o, socketClose(100, 30))
		return Route{}
	}
	c.handlePacket(p, &divertAddress{Timestamp: 20})
	if c.flows[key] != nil || wire.count != 0 {
		t.Fatal("published old owner's decision across a close")
	}
}
