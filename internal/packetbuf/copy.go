// Package packetbuf copies gVisor packets into caller-owned storage.
package packetbuf

import (
	"io"

	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// Copy writes the complete packet, excluding unused header space, without
// making an intermediate view. The caller retains its reference to p.
func Copy(dst []byte, p *stack.PacketBuffer) (int, error) {
	size := p.Size()
	if len(dst) < size {
		return 0, io.ErrShortBuffer
	}
	views, skip := p.AsViewList()
	n := 0
	for v := views.Front(); v != nil; v = v.Next() {
		b := v.AsSlice()
		if skip >= len(b) {
			skip -= len(b)
			continue
		}
		b = b[skip:]
		skip = 0
		if len(b) > size-n {
			return n, io.ErrUnexpectedEOF
		}
		n += copy(dst[n:], b)
	}
	if n != size || skip != 0 {
		return n, io.ErrUnexpectedEOF
	}
	return n, nil
}
