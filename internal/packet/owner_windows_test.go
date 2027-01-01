//go:build windows && amd64

package packet

import (
	"encoding/binary"
	"net/netip"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestProcessNamePreservesCase(t *testing.T) {
	want, err := os.Executable()
	if err != nil {
		t.Fatal("cannot read test executable name")
	}
	owners := newOwners()
	for range 2 {
		if got := owners.processName(uint32(os.Getpid())); got != want {
			t.Fatal("image name or cached path differs from the original spelling")
		}
	}
}

func socketConnect(key flowKey, endpoint uint64, pid uint32, at int64) divertAddress {
	socket := divertAddress{Flags: 4 << 8, Timestamp: at}
	d := socket.Data[:]
	binary.LittleEndian.PutUint64(d, endpoint)
	binary.LittleEndian.PutUint32(d[16:], pid)
	for i, ip := range []netip.Addr{key.source.Addr(), key.destination.Addr()} {
		a := ip.As16()
		for j := range 4 {
			binary.LittleEndian.PutUint32(d[20+i*16+4*j:], binary.BigEndian.Uint32(a[12-4*j:]))
		}
	}
	binary.LittleEndian.PutUint16(d[52:], key.source.Port())
	binary.LittleEndian.PutUint16(d[54:], key.destination.Port())
	d[56] = 17
	if key.network == "tcp" {
		d[56] = 6
	}
	return socket
}

func TestSocketTupleReusedByAnotherProcess(t *testing.T) {
	owners := newOwners()
	c, wire := testCapture(func(f Flow) Route { return Route{Block: f.PID != 123} })
	defer c.cancel()
	p := syntheticPacket(4, 17, 0)
	info, _ := parsePacket(p)
	key := keyFor(info.flow)
	var addr divertAddress
	c.handlePacket(p, &addr)
	before := c.flows[key]
	if before == nil || wire.count != 1 {
		t.Fatal("missing initial direct route")
	}
	c.retireOtherOwner(key, 123)
	if c.flows[key] != before || before.ctx.Err() != nil {
		t.Fatal("same owner interrupted")
	}
	socket := socketConnect(key, 100, 234, 0)
	d := socket.Data[:]
	observed, pid := owners.observe(socket)
	if observed != key || pid != 234 {
		t.Fatal("invalid CONNECT event")
	}
	c.retireOtherOwner(observed, pid)
	if before.ctx.Err() == nil || c.flows[key] != nil {
		t.Fatal("stale tuple retained")
	}
	c.identify = func(f Flow, _ *udpBatch) Flow { f.PID, f.App = owners.hint(f), "next.exe"; return f }
	c.handlePacket(p, &addr)
	if wire.count != 1 || c.flows[key].flow.PID != 234 {
		t.Fatal("old route leaked into a different process")
	}
	// Repeated assignments of an identical tuple must not leak endpoint IDs.
	for i := range 100 {
		binary.LittleEndian.PutUint64(d, uint64(i+1))
		owners.observe(socket)
	}
	if len(owners.endpoints) != 1 {
		t.Fatal("stale endpoint index")
	}
	socket.Flags = 7 << 8
	owners.observe(socket)
	if owners.hint(info.flow) != 0 {
		t.Fatal("hint retained after close")
	}
}

// Unconnected UDP sockets can reuse a local port without a CONNECT hint.
// The same tuple must not let a new owner's datagram follow a cached route.
func TestDNSRechecksOwnerOnUDPPortReuse(t *testing.T) {
	checkUDPPortReuse(t, 4, 53)
}

func TestUDPRechecksOwnerWithoutSocketEvents(t *testing.T) {
	for _, version := range []byte{4, 6} {
		checkUDPPortReuse(t, version, 443)
	}
}

func checkUDPPortReuse(t *testing.T, version byte, port uint16) {
	t.Helper()
	calls := 0
	c, wire := testCapture(func(f Flow) Route {
		calls++
		return Route{Block: f.App != "direct.exe"}
	})
	defer c.cancel()
	p := syntheticPacket(version, 17, 0)
	offset := 22
	if version == 6 {
		offset = 42
	}
	binary.BigEndian.PutUint16(p[offset:], port)
	var addr divertAddress
	for _, step := range []struct {
		pid               uint32
		app               string
		direct, decisions int
	}{
		{123, "direct.exe", 1, 1},
		{123, "direct.exe", 2, 1},
		{456, "blocked.exe", 2, 2},
		{456, "direct.exe", 3, 3},
		{0, "", 3, 3},
		{456, "direct.exe", 4, 4},
	} {
		c.identify = func(f Flow, _ *udpBatch) Flow {
			f.PID, f.App = step.pid, step.app
			return f
		}
		c.handlePacket(p, &addr)
		if wire.count != step.direct || calls != step.decisions {
			t.Fatalf("PID %d, %q: direct=%d, decisions=%d", step.pid, step.app, wire.count, calls)
		}
	}
}

func TestMissingIdentityCannotOpenDirectRoute(t *testing.T) {
	for _, proto := range []byte{6, 17} {
		c, wire := testCapture(func(Flow) Route { return Route{} })
		t.Cleanup(c.cancel)
		p := syntheticPacket(4, proto, 2)
		known := c.identify
		for _, pid := range []uint32{0, 123} {
			c.identify = func(f Flow, _ *udpBatch) Flow { f.PID = pid; return f }
			c.handlePacket(p, &divertAddress{})
			if wire.count != 0 || len(c.flows) != 0 {
				t.Fatalf("protocol %d PID %d: forwarded or cached an unattributed packet", proto, pid)
			}
		}
		c.identify = known
		c.handlePacket(p, &divertAddress{})
		if wire.count != 1 {
			t.Fatal("attribution did not recover on retry")
		}
	}
}

func TestTableScratchReuse(t *testing.T) {
	p, err := parsePacket(syntheticPacket(4, 17, 0))
	if err != nil {
		t.Fatal(err)
	}
	var b ownerBuffer
	var count int
	pid := uint32(12)
	read := func(data []byte, size *uint32) uintptr {
		count++
		if *size < 32<<10 {
			*size = 32 << 10
			return uintptr(windows.ERROR_INSUFFICIENT_BUFFER)
		}
		binary.LittleEndian.PutUint32(data, 1)
		src := p.flow.Source.Addr().As4()
		copy(data[4:8], src[:])
		binary.BigEndian.PutUint16(data[8:], p.flow.Source.Port())
		binary.LittleEndian.PutUint32(data[12:], pid)
		*size = 16
		return 0
	}
	if tableOwner(b.read(read), p.flow) != pid || count != 2 {
		t.Fatal("did not retry growing table")
	}
	pid = 13
	if tableOwner(b.read(read), p.flow) != pid || count != 3 {
		t.Fatal("did not reuse capacity or returned stale process")
	}
	if n := testing.AllocsPerRun(1000, func() {
		if tableOwner(b.read(read), p.flow) != pid {
			t.Fatal("owner")
		}
	}); n != 0 {
		t.Fatal("steady-state allocations", n)
	}
	if tableOwner(b.read(func(_ []byte, size *uint32) uintptr {
		*size = 17 << 20
		return uintptr(windows.ERROR_INSUFFICIENT_BUFFER)
	}), p.flow) != 0 || len(b.data) > 16<<20 {
		t.Fatal("unbounded table")
	}
	if tableOwner(b.read(func(_ []byte, size *uint32) uintptr { *size = 12; return 0 }), p.flow) != 0 {
		t.Fatal("stale tail after a short reply")
	}
}
