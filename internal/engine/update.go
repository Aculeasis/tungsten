package engine

import (
	"context"
	"net"
	"sync"
)

// DialUpdate opens a domain destination through this session. The caller
// validates the destination against the updater's fixed host list.
func (s *Session) DialUpdate(ctx context.Context, host string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.ctx.Err() != nil || s.dialHTTPS == nil {
		return nil, net.ErrClosed
	}
	// Xray's outbound may retain the context after Dial returns. Keep it
	// alive until the stream closes, while allowing cancellation of the dial.
	flow, cancel := context.WithCancel(s.ctx)
	stopDial := context.AfterFunc(ctx, cancel)
	dialCtx := flow
	// The WG stack divides the remaining time between DNS answers. Its
	// TCP connection no longer uses the context after the dial finishes.
	if deadline, ok := ctx.Deadline(); s.wg && ok {
		var done context.CancelFunc
		dialCtx, done = context.WithDeadline(flow, deadline)
		defer done()
	}
	c, err := s.dialHTTPS(dialCtx, host)
	stopDial()
	if err != nil || ctx.Err() != nil || flow.Err() != nil {
		cancel()
		if c != nil {
			_ = c.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		return nil, net.ErrClosed
	}
	u := &updateConn{Conn: c, cancel: cancel}
	// Closing the session must also interrupt reads and writes already
	// running on an established connection.
	u.stop = context.AfterFunc(flow, func() { _ = c.Close() })
	return u, nil
}

type updateConn struct {
	net.Conn
	cancel context.CancelFunc
	stop   func() bool
	once   sync.Once
}

func (c *updateConn) Close() error {
	var err error
	c.once.Do(func() {
		c.stop()
		c.cancel()
		err = c.Conn.Close()
	})
	return err
}
