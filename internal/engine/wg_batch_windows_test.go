package engine

import (
	"bytes"
	"io"
	"net/netip"
	"os"
	"testing"
	"testing/synctest"

	"github.com/amnezia-vpn/amneziawg-go/v3/tun"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

type testQueueTUN struct {
	tun.Device
	ep *channel.Endpoint
}

func (d *testQueueTUN) SetLinkMTU(n int) { d.ep.SetMTU(uint32(n)) }
func (d *testQueueTUN) SetWriteNotify(w channel.Notification) *channel.Endpoint {
	d.ep.AddNotify(w)
	return d.ep
}
func (d *testQueueTUN) Close() error {
	d.ep.Close()
	return nil
}

func (d *testQueueTUN) push(data ...byte) bool {
	p := stack.NewPacketBuffer(stack.PacketBufferOptions{
		ReserveHeaderBytes: 8, Payload: buffer.MakeWithData(data),
	})
	p.NetworkHeader().Push(1)[0] = 0x45
	var pkts stack.PacketBufferList
	pkts.PushBack(p)
	n, err := d.ep.WritePackets(pkts)
	pkts.DecRef()
	return n == 1 && err == nil
}

func TestWGReadQueue(t *testing.T) {
	for _, limit := range []int{1, 2, 32} {
		q := &testQueueTUN{ep: channel.New(1024, 1400, "")}
		d := batchWGReads(q, limit)
		if d.BatchSize() != min(limit, wgReadBatch) {
			t.Fatal("wrong bind limit")
		}
		for i := range 3 {
			if !q.push(byte(i)) {
				t.Fatal("enqueue")
			}
		}
		bufs := make([][]byte, 4)
		for i := range bufs {
			bufs[i] = bytes.Repeat([]byte{0xcc}, 5)
		}
		sizes := make([]int, len(bufs))
		for first := 0; first < 3; {
			n, err := d.Read(bufs, sizes, 2)
			if err != nil || n != min(limit, 3-first) {
				t.Fatalf("batch size %d, %v", n, err)
			}
			for i := range n {
				want := []byte{0xcc, 0xcc, 0x45, byte(first + i), 0xcc}
				if sizes[i] != 2 || !bytes.Equal(bufs[i], want) {
					t.Fatal("wrong offset, span or packet order")
				}
			}
			first += n
		}
		if q.ep.NumQueued() != 0 || d.Close() != nil {
			t.Fatal("queue not drained")
		}
	}
}

func TestWGReadTruncation(t *testing.T) {
	q := &testQueueTUN{ep: channel.New(1024, 1400, "")}
	d := batchWGReads(q, 4)
	defer d.Close()
	if !q.push(1, 2, 3) || !q.push(4) {
		t.Fatal("enqueue")
	}
	bufs := [][]byte{{1, 2}, {0, 0}}
	sizes := []int{9, 9}
	if _, err := d.Read(bufs, sizes[:1], 0); err != io.ErrShortBuffer || q.ep.NumQueued() != 2 {
		t.Fatal("invalid vector consumed data")
	}
	n, err := d.Read(bufs, sizes, 0)
	if n != 2 || err != nil || sizes[0] != 0 || sizes[1] != 2 ||
		!bytes.Equal(bufs[0], []byte{1, 2}) || !bytes.Equal(bufs[1], []byte{0x45, 4}) {
		t.Fatal("truncated a frame or lost the following packet")
	}
}

func TestWGReadBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &testQueueTUN{ep: channel.New(1024, 1400, "")}
		d := batchWGReads(q, 1)
		for range 2*wgReadBatch - 1 {
			if !q.push(0) {
				t.Fatal("enqueue")
			}
		}
		for _, shutdown := range []bool{false, true} {
			done := make(chan bool, 1)
			go func() { done <- q.push(1) }()
			synctest.Wait()
			if len(done) != 0 || q.ep.NumQueued() != 2*wgReadBatch {
				t.Fatal("writer did not stop at the queue threshold")
			}
			if shutdown {
				if err := d.Close(); err != nil || q.ep.NumQueued() != 0 {
					t.Fatal("close did not drain pending packets")
				}
			} else if n, err := d.Read([][]byte{{0, 0}}, []int{0}, 0); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			synctest.Wait()
			if len(done) != 1 || !<-done {
				t.Fatal("writer did not resume")
			}
		}
	})
}

func TestWGReadIdleClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &testQueueTUN{ep: channel.New(1024, 1400, "")}
		d := batchWGReads(q, 1)
		done := make(chan error, 1)
		go func() {
			_, err := d.Read([][]byte{{0, 0}}, []int{0}, 0)
			done <- err
		}()
		synctest.Wait()
		if len(done) != 0 || d.Close() != nil {
			t.Fatal("idle read or close failed")
		}
		synctest.Wait()
		if len(done) != 1 || <-done != os.ErrClosed {
			t.Fatal("reader did not observe close")
		}
	})
}

func TestWGReadObserver(t *testing.T) {
	dev, _, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil, 1400)
	if err != nil {
		t.Fatal(err)
	}
	d := batchWGReads(dev, 8)
	defer d.Close()
	if d == dev {
		if os.Getenv("TUNGSTEN_REQUIRE_OBSERVER") == "1" {
			t.Fatal("packaged engine missing queue access")
		}
		return
	}
	d.(*wgBatchTUN).SetLinkMTU(1300)
	if mtu, err := d.MTU(); err != nil || mtu != 1300 || d.BatchSize() != 8 {
		t.Fatal("observer failed to expose live MTU and queue")
	}
}

type immediateNotifyTUN struct{ *testQueueTUN }

func (q immediateNotifyTUN) SetWriteNotify(w channel.Notification) *channel.Endpoint {
	w.WriteNotify()
	return q.testQueueTUN.SetWriteNotify(w)
}

func TestWGReadConcurrentWriters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := immediateNotifyTUN{&testQueueTUN{ep: channel.New(1024, 1400, "")}}
		d := batchWGReads(q, wgReadBatch)
		defer d.Close()
		const writers, packets = 4, 200
		done := make(chan bool, writers)
		for id := range writers {
			go func() {
				for i := range packets {
					if !q.push(byte(id), byte(i)) {
						done <- false
						return
					}
				}
				done <- true
			}()
		}
		synctest.Wait()
		// Enqueue precedes notification. Each additional writer may have
		// placed one frame before observing the threshold.
		if n := q.ep.NumQueued(); n < 2*wgReadBatch || n >= 2*wgReadBatch+writers || len(done) != 0 {
			t.Fatalf("unexpected queue depth %d with %d completed writers", n, len(done))
		}
		var next [writers]int
		var bufs [wgReadBatch][]byte
		var sizes [wgReadBatch]int
		for i := range bufs {
			bufs[i] = make([]byte, 3)
		}
		for left := writers * packets; left > 0; {
			n, err := d.Read(bufs[:], sizes[:], 0)
			if err != nil || n == 0 || n > left {
				t.Fatal(n, err)
			}
			for i, b := range bufs[:n] {
				if sizes[i] != 3 || int(b[1]) >= writers || next[b[1]] != int(b[2]) {
					t.Fatal("unexpected frame", b)
				}
				next[b[1]]++
			}
			left -= n
		}
		for range writers {
			if !<-done {
				t.Fatal("writer failed")
			}
		}
	})
}
