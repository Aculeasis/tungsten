package packetbuf

import (
	"bytes"
	"io"
	"testing"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

func TestCopySkipsUnusedHeaderSpace(t *testing.T) {
	for _, reserve := range []int{0, 4, 64} {
		for _, push := range []bool{false, true} {
			if reserve == 0 && push {
				continue
			}
			payload := buffer.MakeWithData([]byte("abc"))
			tail := buffer.MakeWithData([]byte("def"))
			payload.Merge(&tail)
			p := stack.NewPacketBuffer(stack.PacketBufferOptions{ReserveHeaderBytes: reserve, Payload: payload})
			want := "abcdef"
			if push {
				copy(p.TransportHeader().Push(2), "TP")
				copy(p.NetworkHeader().Push(2), "IP")
				want = "IPTP" + want
			}
			dst := bytes.Repeat([]byte{0xcc}, len(want)+2)
			n, err := Copy(dst[1:], p)
			if err != nil || n != len(want) || string(dst[1:1+n]) != want || dst[0] != 0xcc || dst[len(dst)-1] != 0xcc {
				t.Fatalf("reserve=%d push=%t n=%d err=%v buf=%x", reserve, push, n, err, dst)
			}
			clear(dst)
			v := p.ToView()
			if string(v.AsSlice()) != want {
				t.Fatal("destination aliases packet storage")
			}
			v.Release()
			p.DecRef()
		}
	}
}

func TestCopyShortAndEmpty(t *testing.T) {
	p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData([]byte("abc"))})
	defer p.DecRef()
	dst := []byte{1, 2}
	if n, err := Copy(dst, p); n != 0 || err != io.ErrShortBuffer || !bytes.Equal(dst, []byte{1, 2}) {
		t.Fatal(n, err, dst)
	}
	empty := stack.NewPacketBuffer(stack.PacketBufferOptions{ReserveHeaderBytes: 16})
	defer empty.DecRef()
	if n, err := Copy(nil, empty); n != 0 || err != nil {
		t.Fatal(n, err)
	}
}
