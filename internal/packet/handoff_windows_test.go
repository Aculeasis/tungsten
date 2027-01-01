//go:build windows && amd64

package packet

import "testing"

// Offline. The callback models a SOCKET CONNECT already handled after the
// old identity was read and before the network worker published its route.
func TestConnectBeforeFlowPublication(t *testing.T) {
	for _, cut := range []string{"identify", "policy"} {
		t.Run(cut, func(t *testing.T) {
			p := syntheticPacket(4, 17, 0) // UDP/443, not DNS
			info, err := parsePacket(p)
			if err != nil {
				t.Fatal(err)
			}
			key := keyFor(info.flow)
			c, _ := testCapture(nil)
			defer c.cancel()
			const previous, next = uint32(123), uint32(457)
			pid := previous
			change := func(where string) {
				if cut == where && pid == previous {
					pid = next
					c.retireOtherOwner(key, pid)
				}
			}
			c.identify = func(f Flow, _ *udpBatch) Flow {
				f.PID, f.App = pid, "synthetic.exe"
				change("identify")
				return f
			}
			c.decide = func(f Flow) Route {
				change("policy")
				return Route{Block: f.PID == previous}
			}
			if c.classifyPacket(p, &divertAddress{}) || c.flows[key] != nil {
				t.Fatal("sent the blocked packet with the replacement owner's permissions")
			}
			if pid != next {
				t.Fatal("missed synthetic CONNECT")
			}
			if !c.classifyPacket(p, &divertAddress{}) {
				t.Fatal("cached previous PID after CONNECT was processed")
			}
			if s := c.flows[key]; s == nil || s.closed || s.flow.PID != next {
				t.Fatal("stale live flow")
			}
		})
	}
}

func TestUDPRouteSuspendedDuringOwnerCheck(t *testing.T) {
	c, _ := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	packet := syntheticPacket(4, 17, 0)
	info, _ := parsePacket(packet)
	key := keyFor(info.flow)
	if !c.classifyPacket(packet, &divertAddress{}) {
		t.Fatal("missing initial direct route")
	}
	check := func(f Flow) uint32 {
		if c.classifyPacket(packet, &divertAddress{}) {
			t.Error("reused a pending direct route")
		}
		if _, _, ok := c.lookup(key); ok {
			t.Error("pending route visible to relay")
		}
		return f.PID
	}
	c.confirmOwner(key, 4, check)
	if !c.classifyPacket(packet, &divertAddress{}) {
		t.Fatal("confirmed route was not restored")
	}
	c.confirmOwner(key, 4, func(f Flow) uint32 { return check(f) + 1 })
	if c.flows[key] != nil {
		t.Fatal("old owner retained")
	}
}
