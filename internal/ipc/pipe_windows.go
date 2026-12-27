// Package ipc implements the local, versioned Tungsten command channel.
// The traffic path never uses this channel.
package ipc

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
	"tungsten/internal/model"
)

const ServiceName = instance.ServiceName
const base = instance.Pipe
const maxFrame = 24 << 20

// GR|GW without FILE_CREATE_PIPE_INSTANCE (same value as FILE_APPEND_DATA).
const clientAccess = 0x12019b
const maxClients = 12

var ErrUnavailable = errors.New("Нет связи со службой Tungsten")
var ErrUntrusted = errors.New("Не удалось подтвердить, что канал принадлежит службе Tungsten")
var ErrFrame = errors.New("Некорректный размер сообщения службы")
var errEncoding = model.Problem("invalidResponse")

type Handle func(model.Request, bool) (any, error)
type Do func(model.Request) (json.RawMessage, error)

func Local(handle Handle) Do {
	return func(req model.Request) (json.RawMessage, error) {
		data, err := handle(req, false)
		if err != nil {
			return nil, err
		}
		return json.Marshal(data)
	}
}

type Server struct {
	authorize func(uint32) bool
	cause     chan error
	pipes     [2]net.Listener
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	once      sync.Once
	wg        sync.WaitGroup
}

func Listen(owner string, authorize func(uint32) bool, handle Handle) (*Server, error) {
	return listen(base, owner, "S-1-5-18", authorize, handle)
}
func listen(name, owner, serverSID string, authorize func(uint32) bool, handle Handle) (*Server, error) {
	sid, e := windows.StringToSid(owner)
	if e != nil || !sid.IsValid() || sid.String() != owner {
		return nil, errors.New("Требуется SID владельца Tungsten")
	}
	if authorize == nil {
		return nil, ErrUntrusted
	}
	s := &Server{authorize: authorize, done: make(chan struct{}), cause: make(chan error, 2)}
	for i, suffix := range []string{"", ".admin"} {
		sd := "D:P(A;;GA;;;" + serverSID + ")(A;;GA;;;BA)"
		if i == 0 {
			sd += "(A;;0x12019b;;;" + owner + ")"
		}
		s.pipes[i], e = winio.ListenPipe(name+suffix, &winio.PipeConfig{SecurityDescriptor: sd, InputBufferSize: 32768, OutputBufferSize: 32768})
		if e != nil {
			if i == 1 {
				s.pipes[0].Close()
			}
			return nil, e
		}
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	for i, p := range s.pipes {
		s.wg.Add(1)
		go s.accept(p, i == 1, handle)
	}
	go func() { s.wg.Wait(); close(s.done) }()
	return s, nil
}

func (s *Server) accept(p net.Listener, admin bool, handle Handle) {
	defer s.wg.Done()
	limit := make(chan struct{}, maxClients)
	for {
		c, e := p.Accept()
		if e != nil {
			s.cause <- e
			s.Close()
			return
		}
		select {
		case limit <- struct{}{}:
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer func() { <-limit }()
				defer c.Close()
				h, ok := c.(interface{ Fd() uintptr })
				var pid uint32
				if !ok || windows.GetNamedPipeClientProcessId(windows.Handle(h.Fd()), &pid) != nil ||
					pid == 0 || !s.authorize(pid) {
					return
				}
				// Closing the listener doesn't interrupt an accepted pipe waiting
				// for a partial request or for its client to read the response.
				stop := context.AfterFunc(s.ctx, func() { c.Close() })
				defer stop()
				serve(s.ctx, c, admin, handle)
			}()
		default:
			c.Close()
		}
	}
}
func (s *Server) Close() {
	s.once.Do(func() {
		s.cancel()
		for _, p := range s.pipes {
			p.Close()
		}
	})
}
func (s *Server) Stopping() <-chan struct{} { return s.ctx.Done() }
func (s *Server) Done() <-chan struct{}     { return s.done }

// Encode the concrete result once on the server. The desktop decodes only
// the envelope here and passes the raw result to the requesting view.
type response[T any] struct {
	Value T                `json:"value,omitempty"`
	Error *model.UserError `json:"error,omitempty"`
}

func serve(ctx context.Context, c net.Conn, admin bool, handle Handle) {
	// Close malformed sessions without including input bytes in any errors.
	defer func() { _ = recover() }()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var req model.Request
	if read(c, &req) != nil {
		return
	}
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if req.Method == "updateDial" && admin {
		_ = writeResponse(c, nil, errors.New("Недостаточно прав для этой команды"))
		return
	}
	v, e := handle(req, admin)
	if req.Method == "updateDial" {
		if e != nil {
			_ = writeResponse(c, nil, e)
			return
		}
		dial, ok := v.(func(context.Context) (net.Conn, error))
		if !ok {
			_ = writeResponse(c, nil, errEncoding)
			return
		}
		serveUpdateStream(ctx, c, dial)
		return
	}
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = writeResponse(c, v, e)
}

// The framed acknowledgement precedes the TLS bytes. The service never
// interprets the stream or receives the update payload as a JSON message.
func serveUpdateStream(ctx context.Context, pipe net.Conn, dial func(context.Context) (net.Conn, error)) {
	dialCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	// No TLS bytes arrive before our acknowledgement. Start the reader
	// now so closing the desktop pipe also cancels DNS or a pending dial.
	pipe.SetReadDeadline(time.Time{})
	ready := make(chan net.Conn, 1)
	defer close(ready)
	done := make(chan struct{})
	go func() {
		defer close(done)
		src := bufio.NewReader(pipe)
		_, err := src.Peek(1)
		if err != nil {
			cancel()
		}
		if conn := <-ready; conn != nil {
			if err == nil {
				_, _ = io.Copy(conn, src)
			}
			conn.Close()
			pipe.Close()
		}
	}()
	conn, err := dial(dialCtx)
	cancel()
	pipe.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err != nil {
		_ = writeResponse(pipe, nil, err)
		return
	}
	if conn == nil {
		_ = writeResponse(pipe, nil, errEncoding)
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { pipe.Close(); conn.Close() })
	defer stop()
	if writeResponse(pipe, true, nil) != nil {
		return
	}
	pipe.SetDeadline(time.Time{})
	ready <- conn
	_, _ = io.Copy(pipe, conn)
	conn.Close()
	pipe.Close()
	<-done
}

func writeResponse(w io.Writer, value any, err error) error {
	if err == nil {
		if value == nil {
			value = json.RawMessage("null")
		}
		err = write(w, response[any]{Value: value})
		// Only encoding and size errors occur before the first byte is sent.
		if err != ErrFrame && err != errEncoding {
			return err
		}
	}
	return write(w, response[any]{Error: model.UserMessage(err)})
}
func read(r io.Reader, dst any) error {
	var size [4]byte
	if _, e := io.ReadFull(r, size[:]); e != nil {
		return e
	}
	n := binary.LittleEndian.Uint32(size[:])
	if n == 0 || n > maxFrame {
		return ErrFrame
	}
	b := make([]byte, n)
	if _, e := io.ReadFull(r, b); e != nil {
		return e
	}
	if json.Unmarshal(b, dst) != nil {
		return errors.New("Ошибка формата сообщения")
	}
	return nil
}
func write(w io.Writer, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return errEncoding
	}
	if len(b) > maxFrame {
		return ErrFrame
	}
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(b)))
	for _, data := range [][]byte{size[:], b} {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
	}
	return nil
}

func ServiceStatus() (windows.SERVICE_STATUS_PROCESS, error) {
	var info windows.SERVICE_STATUS_PROCESS
	scm, e := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if e != nil {
		return info, e
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(ServiceName)
	svc, e := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if e != nil {
		return info, e
	}
	defer windows.CloseServiceHandle(svc)
	var n uint32
	e = windows.QueryServiceStatusEx(svc, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &n)
	return info, e
}

func checkServer(c net.Conn) error {
	info, e := ServiceStatus()
	if e != nil || info.CurrentState != windows.SERVICE_RUNNING {
		return ErrUnavailable
	}
	return checkPID(c, info.ProcessId)
}
func checkPID(c net.Conn, expected uint32) error {
	h, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return ErrUntrusted
	}
	var pid uint32
	if windows.GetNamedPipeServerProcessId(windows.Handle(h.Fd()), &pid) != nil || pid == 0 || pid != expected {
		return ErrUntrusted
	}
	return nil
}

// Canceling ctx stops the client waiting for a reply. A request already
// accepted by the service remains the service's responsibility.
func Remote(ctx context.Context, admin bool) Do {
	name := base
	if admin {
		name += ".admin"
	}
	return func(req model.Request) (json.RawMessage, error) { return call(ctx, name, checkServer, req) }
}
func call(ctx context.Context, name string, verify func(net.Conn) error, req model.Request) (json.RawMessage, error) {
	timeout := 30 * time.Second
	switch req.Method {
	case "state", "clearLogs", "updateRoute":
		timeout = 4 * time.Second
	case "start", "select", "stop", "stopAll", "save":
		timeout = 25 * time.Minute
	}
	c, value, e := requestPipe(ctx, name, verify, req, timeout)
	if e != nil {
		return nil, e
	}
	defer c.Close()
	return value, nil
}

// requestPipe returns an authenticated connection after reading one response.
// The caller owns the connection once this function returns successfully.
func requestPipe(ctx context.Context, name string, verify func(net.Conn) error, req model.Request, timeout time.Duration) (net.Conn, json.RawMessage, error) {
	dial, cancel := context.WithTimeout(ctx, 2*time.Second)
	c, e := winio.DialPipeAccess(dial, name, clientAccess)
	cancel()
	if e != nil {
		return nil, nil, fmt.Errorf("%w (%v)", ErrUnavailable, e)
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	ok := false
	defer func() {
		stop()
		if !ok {
			c.Close()
		}
	}()
	if e = verify(c); e != nil {
		return nil, nil, e
	}
	if e = c.SetDeadline(time.Now().Add(timeout)); e != nil {
		return nil, nil, e
	}
	if e = write(c, req); e != nil {
		return nil, nil, e
	}
	var res response[json.RawMessage]
	if e = read(c, &res); e != nil {
		return nil, nil, fmt.Errorf("%w. Результат команды неизвестен", ErrUnavailable)
	}
	if res.Error != nil {
		return nil, nil, res.Error
	}
	if len(res.Value) == 0 {
		return nil, nil, ErrUnavailable
	}
	if !stop() || ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if e = c.SetDeadline(time.Time{}); e != nil {
		return nil, nil, e
	}
	ok = true
	return c, res.Value, nil
}

// DialUpdate opens a service-owned stream to an approved update host.
// The caller performs TLS on this connection and owns its lifetime after
// the handshake. Canceling the dial context later does not close the stream.
func DialUpdate(ctx context.Context, profileID, sessionID, host string) (net.Conn, error) {
	return dialUpdate(ctx, base, checkServer, profileID, sessionID, host)
}

func dialUpdate(ctx context.Context, name string, verify func(net.Conn) error, profileID, sessionID, host string) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req := model.Request{Method: "updateDial", ID: profileID, Revision: sessionID, Name: host}
	c, value, err := requestPipe(dialCtx, name, verify, req, 30*time.Second)
	if err != nil {
		return nil, err
	}
	if string(value) != "true" {
		c.Close()
		return nil, ErrUntrusted
	}
	return c, nil
}
