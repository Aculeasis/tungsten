package engine

import (
	"bytes"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/xtls/xray-core/common/buf"
)

type replySource struct {
	net.Conn
	blocks buf.MultiBuffer
	err    error
}

func (r *replySource) ReadMultiBuffer() (buf.MultiBuffer, error) {
	blocks, err := r.blocks, r.err
	r.blocks, r.err = nil, io.EOF
	return blocks, err
}

type replyWriter func([]byte) (int, error)

func (f replyWriter) Write(p []byte) (int, error) { return f(p) }

func TestProxyReplies(t *testing.T) {
	for _, tc := range []struct {
		name           string
		udp            bool
		blocks, writes []int
	}{
		{"single", false, []int{64}, []int{64}},
		{"burst", false, []int{4096, 0, 8192, 24576, 65535}, []int{32768, 32768, 32768, 4095}},
		{"large", false, []int{65535}, []int{32768, 32767}},
		{"empty stream", false, []int{0}, nil},
		{"datagrams", true, []int{256, 0, 65507, 13, 0}, []int{256, 0, 65507, 13, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &replySource{err: io.EOF}
			var want, got bytes.Buffer
			for i, n := range tc.blocks {
				p := bytes.Repeat([]byte{byte(i + 1)}, n)
				want.Write(p)
				r.blocks = append(r.blocks, buf.FromBytes(p))
			}
			s := &Session{ctx: t.Context()}
			c := &counted{Conn: &xrayConn{Conn: r, udp: tc.udp}, s: s}
			var writes []int
			handled, err := c.CopyProxyReplies(replyWriter(func(p []byte) (int, error) {
				writes = append(writes, len(p))
				return got.Write(p)
			}), tc.udp)
			if !handled || err != nil || !slices.Equal(writes, tc.writes) || !bytes.Equal(got.Bytes(), want.Bytes()) {
				t.Fatalf("handled=%t err=%v writes=%v got %d bytes, want %d", handled, err, writes, got.Len(), want.Len())
			}
			if snap := s.Snapshot(); snap.Rx != uint64(want.Len()) || snap.Tx != 0 || (snap.State == "connected") != (want.Len() > 0) {
				t.Fatalf("counters=%+v", snap)
			}
		})
	}
}

func TestProxyReplyRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Session{ctx: t.Context()}
		s.transition("connected", nil)
		initial := s.Snapshot().Since
		s.SubmitError(errors.New("proxy/socks: unexpected server version: 4"))
		reply := func(p []byte) Snapshot {
			t.Helper()
			time.Sleep(time.Second)
			r := &replySource{blocks: buf.MultiBuffer{buf.FromBytes(p)}, err: io.EOF}
			c := &counted{Conn: &xrayConn{Conn: r, udp: true}, s: s}
			if handled, err := c.CopyProxyReplies(io.Discard, true); !handled || err != nil {
				t.Fatalf("handled=%t err=%v", handled, err)
			}
			return s.Snapshot()
		}
		if v := reply(nil); v.State != "error" || v.Problem == nil || v.Problem.Code != "serverUnreachable" || v.Rx != 0 {
			t.Fatalf("empty datagram cleared the failure: %+v", v)
		}
		recovered := reply([]byte("ok"))
		if recovered.State != "connected" || recovered.Problem != nil || recovered.Rx != 2 || !recovered.Since.After(initial) {
			t.Fatalf("reply did not start a new connected interval: %+v", recovered)
		}
		if v := reply([]byte("more")); v.Rx != 6 || !v.Since.Equal(recovered.Since) {
			t.Fatalf("subsequent reply restarted the connected interval: %+v", v)
		}
	})
}

func TestProxyReplyFailureReleasesUnreadTail(t *testing.T) {
	for _, udp := range []bool{false, true} {
		var blocks buf.MultiBuffer
		for range 6 {
			b := buf.NewWithSize(8192)
			clear(b.Extend(8192))
			blocks = append(blocks, b)
		}
		r := &replySource{blocks: slices.Clone(blocks)}
		s := &Session{ctx: t.Context()}
		c := &counted{Conn: &xrayConn{Conn: r, udp: udp}, s: s}
		handled, err := c.CopyProxyReplies(replyWriter(func(p []byte) (int, error) { return 1, nil }), udp)
		want := uint64(32768)
		if udp {
			want = 8192
		}
		if !handled || err != io.ErrShortWrite || s.rx.Load() != want {
			t.Fatalf("udp=%t handled=%t err=%v rx=%d", udp, handled, err, s.rx.Load())
		}
		for _, b := range blocks {
			if b.Cap() != 0 {
				t.Fatal("unreleased reply block")
			}
		}
	}
}

func TestProxyDatagramBeforeReadError(t *testing.T) {
	// A missing buffer and a real, empty datagram are different. Deliver
	// queued data before returning the error from the same read.
	r := &replySource{blocks: buf.MultiBuffer{nil, buf.FromBytes(nil), buf.FromBytes([]byte("last"))}, err: io.ErrUnexpectedEOF}
	s := &Session{ctx: t.Context()}
	c := &counted{Conn: &xrayConn{Conn: r, udp: true}, s: s}
	var got []string
	handled, err := c.CopyProxyReplies(replyWriter(func(p []byte) (int, error) {
		got = append(got, string(p))
		return len(p), nil
	}), true)
	if !handled || err != io.ErrUnexpectedEOF || !slices.Equal(got, []string{"", "last"}) || s.rx.Load() != 4 {
		t.Fatalf("handled=%t err=%v datagrams=%q rx=%d", handled, err, got, s.rx.Load())
	}
}

func TestProxyReplyFallback(t *testing.T) {
	r := &replySource{err: io.ErrUnexpectedEOF}
	c := &counted{s: &Session{ctx: t.Context()}}
	for _, conn := range []net.Conn{r, &xrayConn{Conn: r, udp: true}, &xrayConn{}} {
		c.Conn = conn
		if handled, err := c.CopyProxyReplies(io.Discard, false); handled || err != nil || r.err != io.ErrUnexpectedEOF {
			t.Fatal("attempted to consume a different transport")
		}
	}
	c.Conn = &xrayConn{Conn: r}
	if handled, err := c.CopyProxyReplies(io.Discard, false); !handled || err != io.ErrUnexpectedEOF {
		t.Fatalf("handled=%t read error=%v", handled, err)
	}
}
