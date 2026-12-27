package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"tungsten/internal/model"
)

func testPipeIdentity(t *testing.T) (string, string) {
	t.Helper()
	info, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		t.Fatal(e)
	}
	return info.User.Sid.String(), fmt.Sprintf("%s.test.%d.%d", base, os.Getpid(), time.Now().UnixNano())
}

func TestPipe(t *testing.T) {
	sid, name := testPipeIdentity(t)
	var count atomic.Int32
	handle := func(req model.Request, elevated bool) (any, error) {
		if elevated {
			t.Error("wrong channel")
		}
		count.Add(1)
		if req.Method == "conflict" {
			return nil, model.Problem("conflictApp", "Office · SOCKS5", "Office · Xray", "demo")
		}
		return req.Name, nil
	}
	// This server runs as the test user instead of LocalSystem.
	var trusted atomic.Bool
	authorize := func(pid uint32) bool { return pid == uint32(os.Getpid()) && trusted.Load() }
	s, err := listen(name, sid, sid, authorize, handle)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s2, e := listen(name, sid, sid, authorize, handle); e == nil {
		s2.Close()
		t.Fatal("second server accepted")
	}
	verify := func(c net.Conn) error { return checkPID(c, uint32(os.Getpid())) }
	req := model.Request{Method: "test", Name: "Профиль A"}
	if _, err := call(t.Context(), name, verify, req); err == nil || count.Load() != 0 {
		t.Fatal("untrusted process reached the handler")
	}
	trusted.Store(true)
	if _, e := call(t.Context(), name, func(c net.Conn) error { return checkPID(c, 0) }, req); !errors.Is(e, ErrUntrusted) {
		select {
		case cause := <-s.cause:
			t.Fatalf("accept: %v, call: %v", cause, e)
		default:
		}
		t.Fatal(e)
	}
	data, e := call(t.Context(), name, verify, req)
	if e != nil || string(data) != `"Профиль A"` {
		t.Fatalf("round trip: %s %v", data, e)
	}
	if count.Load() != 1 {
		t.Fatal("request sent to an unverified endpoint")
	}
	_, err = call(t.Context(), name, verify, model.Request{Method: "conflict"})
	var issue *model.UserError
	if !errors.As(err, &issue) || issue.Code != "conflictApp" || issue.Text != "" ||
		len(issue.Args) != 3 || issue.Args[1] != "Office · Xray" || issue.Args[2] != "demo" {
		t.Fatal("conflict details did not survive the command channel")
	}
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown timeout")
	}
}
func TestFrames(t *testing.T) {
	for _, b := range [][]byte{{0, 0, 0, 0}, {255, 255, 255, 255}, {1, 0, 0, 0, '['}, {8, 0, 0, 0, '1'}} {
		var req model.Request
		if e := read(bytes.NewReader(b), &req); e == nil {
			t.Fatal("invalid length or JSON accepted")
		}
	}
}

func TestClientExitWhileServiceBusy(t *testing.T) {
	sid, name := testPipeIdentity(t)
	started, release := make(chan struct{}), make(chan struct{})
	s, err := listen(name, sid, sid, func(pid uint32) bool { return pid == uint32(os.Getpid()) },
		func(model.Request, bool) (any, error) {
			close(started)
			<-release
			return true, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		verify := func(c net.Conn) error { return checkPID(c, uint32(os.Getpid())) }
		_, err := call(ctx, name, verify, model.Request{Method: "select"})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("call ended before reaching the handler", err)
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach the handler")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, ErrUnavailable) {
			t.Fatal("unknown operation result must not report success", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client exit waited for a pending operation")
	}
}

func TestCloseWithPartialRequest(t *testing.T) {
	sid, name := testPipeIdentity(t)
	accepted := make(chan struct{})
	s, err := listen(name, sid, sid, func(pid uint32) bool {
		close(accepted)
		return pid == uint32(os.Getpid())
	}, func(model.Request, bool) (any, error) {
		t.Error("incomplete frame was dispatched")
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	c, err := winio.DialPipeAccess(ctx, name, clientAccess)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte{32, 0, 0, 0, '{'}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-accepted:
	case <-ctx.Done():
		t.Fatal("pipe was not accepted")
	}
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown waited for the client's frame timeout")
	}
}

func TestUpdateStream(t *testing.T) {
	sid, name := testPipeIdentity(t)
	peers := make(chan net.Conn, 1)
	s, err := listen(name, sid, sid, func(pid uint32) bool { return pid == uint32(os.Getpid()) },
		func(req model.Request, elevated bool) (any, error) {
			if elevated || req.Method != "updateDial" || req.ID != "profile" ||
				req.Revision != "session" || req.Name != "github.com" {
				t.Error("unexpected stream request")
				return nil, ErrUntrusted
			}
			return func(context.Context) (net.Conn, error) {
				conn, peer := net.Pipe()
				peers <- peer
				return conn, nil
			}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	verify := func(c net.Conn) error { return checkPID(c, uint32(os.Getpid())) }
	conn, err := dialUpdate(ctx, name, verify, "profile", "session", "github.com")
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer := <-peers
	defer peer.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	peer.SetDeadline(time.Now().Add(10 * time.Second))
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 4)
		_, err := io.ReadFull(peer, buf)
		if err == nil && string(buf) != "ping" {
			err = errors.New("unexpected stream data")
		}
		if err == nil {
			_, err = peer.Write([]byte("pong"))
		}
		// Installer payloads can exceed the command frame limit.
		block := bytes.Repeat([]byte{0x5a}, 64<<10)
		for n := 0; err == nil && n <= maxFrame; n += len(block) {
			_, err = peer.Write(block)
		}
		done <- err
	}()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "pong" {
		t.Fatalf("stream response %q: %v", buf, err)
	}
	if _, err := io.CopyN(io.Discard, conn, maxFrame+(64<<10)); err != nil {
		t.Fatal("large update stream interrupted", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not close on service shutdown")
	}
}

func TestUpdateStreamRejected(t *testing.T) {
	sid, name := testPipeIdentity(t)
	s, err := listen(name, sid, sid, func(pid uint32) bool { return pid == uint32(os.Getpid()) },
		func(model.Request, bool) (any, error) { return nil, model.Problem("profileMissing") })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	verify := func(c net.Conn) error { return checkPID(c, uint32(os.Getpid())) }
	conn, err := dialUpdate(t.Context(), name, verify, "missing", "session", "github.com")
	var problem *model.UserError
	if conn != nil || !errors.As(err, &problem) || problem.Code != "profileMissing" {
		t.Fatalf("expected a rejected stream: %v", err)
	}
}

func TestUpdateDisconnectCancelsPendingDial(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	started, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		serveUpdateStream(t.Context(), server, func(ctx context.Context) (net.Conn, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})
	}()
	<-started
	client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled client left a pending update dial")
	}
}

func TestResponseEncoding(t *testing.T) {
	for _, tt := range []struct {
		name  string
		value any
		err   error
		want  string
		code  string
	}{
		{"success", "<sample>", nil, `"\u003csample\u003e"`, ""},
		{"invalid value", make(chan int), nil, "", "invalidResponse"},
		{"nil result", nil, nil, "null", ""},
		{"handler error", "do not send", model.Problem("profileMissing"), "", "profileMissing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var data bytes.Buffer
			if err := writeResponse(&data, tt.value, tt.err); err != nil {
				t.Fatal(err)
			}
			var got response[json.RawMessage]
			if err := read(&data, &got); err != nil || data.Len() != 0 || string(got.Value) != tt.want {
				t.Fatal("expected a single complete frame containing only the requested value")
			}
			if tt.code == "" && got.Error != nil || tt.code != "" && (got.Error == nil || got.Error.Code != tt.code) {
				t.Fatal("wrong response error")
			}
		})
	}
}

func BenchmarkStateResponse(b *testing.B) {
	st := model.State{Settings: model.DefaultSettings(), Online: true}
	for range 100 {
		st.Profiles = append(st.Profiles, model.Summary{ID: "example", Name: "Sample", Kind: "socks5", State: "off"})
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := writeResponse(io.Discard, st, nil); err != nil {
			b.Fatal(err)
		}
	}
}
