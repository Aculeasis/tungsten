// Package engine owns protocol runtimes. Session status comes from the protocol.
// Profile documents must be compiled and validated before reaching this layer.
package engine

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"tungsten/internal/model"
	"tungsten/internal/udpport"
)

type Snapshot struct {
	model.Link
	State, Message string
	Since          int64
	Tx, Rx         uint64
}

type Session struct {
	ctx            context.Context
	cancel         context.CancelFunc
	wg             bool
	dial           func(context.Context, string, string) (net.Conn, error)
	dialHTTPS      func(context.Context, string) (net.Conn, error)
	latency        *http.Transport
	shutdown       func()
	once           sync.Once
	mu             sync.RWMutex
	state, message string
	since          int64
	tx, rx         atomic.Uint64
	connected      atomic.Bool
	measure        func() model.Link
}

func Validate(p model.Profile) error {
	_, err := prepare(p, nil)
	return err
}

// Parsing is also the preflight check. Keep its result for this Open only,
// since the service may change WG routes between validation and startup.
func prepare(p model.Profile, port *udpport.Reservation) (func(*Session) error, error) {
	if p.Native == "" {
		return nil, errors.New("Требуется проверить несовместимые настройки профиля перед подключением")
	}
	switch p.Kind {
	case "wg", "awg":
		cfg, err := parseWG(p.Native)
		if err != nil {
			return nil, err
		}
		return func(s *Session) error { return s.openWG(cfg, port) }, nil
	case "xray", "socks5":
		cfg, err := parseXray(p.Native)
		if err != nil {
			return nil, err
		}
		return func(s *Session) error { return s.openXray(cfg) }, nil
	default:
		return nil, errors.New("Неизвестный тип профиля")
	}
}

func Open(parent context.Context, p model.Profile) (*Session, error) {
	return OpenWithTransport(parent, p, nil)
}

func OpenWithTransport(parent context.Context, p model.Profile, port *udpport.Reservation) (*Session, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	start, err := prepare(p, port)
	if err != nil {
		return nil, err
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Session{ctx: ctx, cancel: cancel, wg: p.Kind == "wg" || p.Kind == "awg", state: "starting", since: time.Now().Unix()}
	if err = start(s); err != nil {
		s.Close()
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Session) transition(state, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	if s.state != state && state == "connected" {
		s.since = time.Now().Unix()
	}
	s.state, s.message = state, msg
	s.connected.Store(state == "connected")
}
func (s *Session) Snapshot() Snapshot {
	s.mu.RLock()
	v := Snapshot{State: s.state, Message: s.message, Since: s.since, Tx: s.tx.Load(), Rx: s.rx.Load()}
	s.mu.RUnlock()
	if s.measure != nil && v.State == "connected" {
		v.Link = s.measure()
	}
	return v
}
func (s *Session) Close() {
	s.once.Do(func() {
		s.cancel()
		if s.shutdown != nil {
			s.shutdown()
		}
	})
}

func (s *Session) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	if s.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if network != "tcp" && network != "udp" {
		return nil, errors.New("Поддерживаются только TCP и UDP")
	}
	c, err := s.dial(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return &counted{Conn: c, s: s}, nil
}

type counted struct {
	net.Conn
	s *Session
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.s.rx.Add(uint64(n))
		if !c.s.wg && !c.s.connected.Load() {
			c.s.transition("connected", "")
		}
	}
	return n, err
}
func (c *counted) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.s.tx.Add(uint64(n))
	}
	return n, err
}
func (c *counted) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return errors.ErrUnsupported
}
