package engine

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestUpdateStreamLifetime(t *testing.T) {
	sessionCtx, closeSession := context.WithCancel(context.Background())
	defer closeSession()
	client, peer := net.Pipe()
	defer peer.Close()
	s := &Session{ctx: sessionCtx, dialHTTPS: func(ctx context.Context, host string) (net.Conn, error) {
		if host != "github.com" || ctx.Err() != nil {
			t.Fatal("invalid dial")
		}
		return client, nil
	}}
	requestCtx, cancel := context.WithCancel(context.Background())
	conn, err := s.DialUpdate(requestCtx, "github.com")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// HTTP transports can cancel the dial context after connection setup.
	cancel()
	go func() { _, _ = peer.Write([]byte("x")) }()
	b := make([]byte, 1)
	if _, err := conn.Read(b); err != nil || b[0] != 'x' {
		t.Fatalf("stream closed after dial: %v", err)
	}
	closeSession()
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(b); err == nil {
		t.Fatal("stream survived session close")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("session close did not interrupt stream")
	}
}

func TestUpdateDialCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{ctx: context.Background(), dialHTTPS: func(flow context.Context, _ string) (net.Conn, error) {
		cancel()
		<-flow.Done()
		return nil, flow.Err()
	}}
	if _, err := s.DialUpdate(ctx, "github.com"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestWGUpdateDialDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	s := &Session{ctx: t.Context(), wg: true, dialHTTPS: func(flow context.Context, _ string) (net.Conn, error) {
		if got, ok := flow.Deadline(); !ok || !got.Equal(deadline) {
			t.Fatal("wireguard stack cannot budget time across addresses")
		}
		return nil, net.ErrClosed
	}}
	if _, err := s.DialUpdate(ctx, "github.com"); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}
