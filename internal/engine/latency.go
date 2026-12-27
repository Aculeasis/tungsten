package engine

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"time"
)

const latencyHost = "speed.cloudflare.com"

func latencyTransport(dial func() (net.Conn, error)) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != latencyHost+":443" || ctx.Err() != nil {
				return nil, errors.New("proxy check unavailable")
			}
			return dial()
		},
		DisableCompression:     true,
		MaxConnsPerHost:        1,
		IdleConnTimeout:        45 * time.Second,
		TLSHandshakeTimeout:    5 * time.Second,
		MaxResponseHeaderBytes: 16 << 10,
	}
}

// ProbeLatency measures HTTP response latency after obtaining a TLS
// connection. Both cold and reused connections exclude setup time.
// RoundTrip never follows redirects. A failed check is display-only.
func (s *Session) ProbeLatency(parent context.Context) time.Duration {
	if s.latency == nil || s.ctx.Err() != nil || parent.Err() != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	var start time.Time
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { start = time.Now() },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+latencyHost+"/__down?bytes=1", nil)
	if err != nil {
		return 0
	}
	resp, err := s.latency.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			// A detached TLS handshake can still own the only connection slot.
			s.latency.CloseIdleConnections()
		}
		return 0
	}
	defer resp.Body.Close()
	elapsed := time.Since(start)
	if resp.StatusCode != http.StatusOK || start.IsZero() {
		return 0
	}
	// Consume exactly the expected body and EOF to allow connection reuse.
	if n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 2)); err != nil || n != 1 {
		return 0
	}
	// A loopback reply can fit in one Windows clock tick. Reserve zero for failure.
	return max(elapsed, time.Nanosecond)
}
