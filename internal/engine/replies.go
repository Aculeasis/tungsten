package engine

import (
	"io"

	"github.com/xtls/xray-core/common/buf"
	"github.com/xtls/xray-core/common/bytespool"

	"tungsten/internal/packetbuf"
)

// RelayWriter reuses a single writer for a tunnel upload. DNS and other
// callers that set deadlines continue to use the ordinary net.Conn methods.
func (c *counted) RelayWriter() io.Writer {
	if r, ok := c.Conn.(*relayConn); ok {
		return packetbuf.NewEndpointWriter(r.ep, r.wq, r.udp, c.sent)
	}
	return c
}

// CopyProxyReplies lets the non-DNS relay wait on its source without a
// separate read buffer per connection. A false result leaves the stream untouched.
func (c *counted) CopyProxyReplies(dst io.Writer, datagram bool) (bool, error) {
	if relay, ok := c.Conn.(*relayConn); ok && relay.udp == datagram {
		return true, packetbuf.CopyEndpoint(dst, relay.ep, relay.wq, datagram, c.received)
	}
	x, ok := c.Conn.(*xrayConn)
	if !ok || x.udp != datagram {
		return false, nil
	}
	reader, ok := x.Conn.(buf.Reader)
	if !ok {
		return false, nil
	}
	for {
		blocks, err := reader.ReadMultiBuffer()
		if writeErr := c.deliverReplies(dst, blocks, datagram); writeErr != nil {
			return true, writeErr
		}
		if err == io.EOF {
			return true, nil
		}
		if err != nil {
			return true, err
		}
	}
}

func (c *counted) deliverReplies(dst io.Writer, blocks buf.MultiBuffer, datagram bool) error {
	// Release any unread tail on failure. SplitBytes recycles consumed blocks.
	defer func() { buf.ReleaseMulti(blocks) }()
	const chunk = 32 * 1024 // match io.Copy for TCP
	if len(blocks) == 0 {
		return nil
	}
	if datagram || (len(blocks) == 1 && blocks[0].Len() <= chunk) {
		for len(blocks) > 0 {
			// Each UDP block is a datagram, including an empty one.
			b := blocks[0]
			if b != nil && (datagram || b.Len() > 0) {
				if err := c.writeReply(dst, b.Bytes()); err != nil {
					return err
				}
			}
			b.Release()
			blocks[0] = nil
			blocks = blocks[1:]
		}
		return nil
	}
	// Preserve batching for bursts of small TCP blocks. Return the
	// temporary storage before waiting for more data from the pipe.
	scratch := bytespool.Alloc(chunk)
	defer bytespool.Free(scratch)
	for len(blocks) > 0 {
		var n int
		blocks, n = buf.SplitBytes(blocks, scratch)
		if n > 0 {
			err := c.writeReply(dst, scratch[:n])
			clear(scratch[:n])
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *counted) writeReply(dst io.Writer, p []byte) error {
	c.received(len(p))
	n, err := dst.Write(p)
	if err == nil && n != len(p) {
		return io.ErrShortWrite
	}
	return err
}
