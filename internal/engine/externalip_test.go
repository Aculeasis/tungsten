package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"tungsten/internal/model"
)

type locationTransport func(*http.Request) (*http.Response, error)

func (f locationTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestExternalIPResponse(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   model.ExternalIP
	}{
		{200, `{"ipAddress":"203.0.113.42","countryCode":"nl","cityName":" Amsterdam ","latitude":0}`, model.ExternalIP{Address: "203.0.113.42", Country: "NL", City: "Amsterdam"}},
		{200, `{"ipAddress":"2001:db8::1","countryCode":null,"cityName":null}`, model.ExternalIP{Address: "2001:db8::1"}},
		{200, `{"ipAddress":"192.0.2.1","countryCode":"123","cityName":"\u202eSpoof"}`, model.ExternalIP{Address: "192.0.2.1"}},
		{200, `{"ipAddress":"127.0.0.1"}`, model.ExternalIP{}},
		{200, `{"ipAddress":"::ffff:10.0.0.1"}`, model.ExternalIP{}},
		{200, `{"ipAddress":"not an IP"}`, model.ExternalIP{}},
		{200, `{"ipAddress":"203.0.113.42"}` + strings.Repeat(" ", 16<<10), model.ExternalIP{}},
		{200, `{"ipAddress":"203.0.113.42"}{}`, model.ExternalIP{}},
		{302, `{"ipAddress":"203.0.113.42"}`, model.ExternalIP{}},
		{429, `{"ipAddress":"203.0.113.42"}`, model.ExternalIP{}},
	} {
		calls := 0
		got := requestExternalIP(t.Context(), locationTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.String() != "https://free.freeipapi.com/api/v1/json" || req.Method != "GET" || req.Body != nil || len(req.Header) != 0 {
				t.Fatal("unexpected external IP request")
			}
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"https://redirect.invalid/"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		}), FreeIPAPI)
		if got.ExternalIP != tc.want || (got.Failure == "") != (tc.want.Address != "") || calls != 1 {
			t.Fatalf("status %d: unexpected response %+v after %d calls", tc.status, got, calls)
		}
	}
}

func TestIPifyResponse(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"ip":"203.0.113.8","countryCode":"NL","cityName":"Amsterdam"}`, "203.0.113.8"},
		{`{"ip":"2001:db8::8"}`, "2001:db8::8"},
		{`{"ip":"::ffff:10.0.0.1"}`, ""},
		{`{"ipAddress":"203.0.113.8"}`, ""},
		{`{"ip":"203.0.113.8"}{}`, ""},
	} {
		got := requestExternalIP(t.Context(), locationTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != "https://api64.ipify.org/?format=json" || req.Method != "GET" || req.Body != nil || len(req.Header) != 0 {
				t.Fatal("unexpected ipify request")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		}), IPify)
		if got.ExternalIP != (model.ExternalIP{Address: tc.want}) || (got.Failure == "") != (tc.want != "") {
			t.Fatalf("unexpected ipify response %+v", got)
		}
	}
}

func TestExternalIPProviderDeadline(t *testing.T) {
	for _, provider := range []IPProvider{FreeIPAPI, IPify} {
		remaining := make(chan time.Duration, 1)
		s := &Session{ctx: t.Context(), dialHTTPS: func(ctx context.Context, host string) (net.Conn, error) {
			deadline, _ := ctx.Deadline()
			remaining <- time.Until(deadline)
			return nil, context.DeadlineExceeded
		}}
		if got := s.LookupExternalIP(t.Context(), provider); got.Failure != "timeout" {
			t.Fatalf("unexpected %v failure: %s", provider, got.Failure)
		}
		if d := <-remaining; d <= 4*time.Second || d > 5*time.Second {
			t.Fatalf("%v dial deadline: %v", provider, d)
		}
	}
}

// net/http detaches connection setup from the request context. A cancelled
// check must also release a socket waiting for the server's TLS handshake.
func TestCanceledCheckClosesPendingTLS(t *testing.T) {
	for _, check := range []string{"external IP", "latency"} {
		t.Run(check, func(t *testing.T) {
			client, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &Session{ctx: t.Context(),
				dialHTTPS: func(context.Context, string) (net.Conn, error) { return client, nil },
				latency:   latencyTransport(func() (net.Conn, error) { return client, nil }),
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if check == "external IP" {
					s.LookupExternalIP(ctx, FreeIPAPI)
				} else {
					s.ProbeLatency(ctx)
				}
			}()
			var hello [1]byte
			if _, err := io.ReadFull(peer, hello[:]); err != nil {
				t.Fatal("no TLS handshake", err)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("check ignored cancellation")
			}
			if _, err := io.Copy(io.Discard, peer); err != nil {
				t.Fatal("TLS connection remained open after cancellation", err)
			}
		})
	}
}

func TestExternalIPRateLimit(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	if rateLimitDelay(now.Add(time.Hour).Format(http.TimeFormat), now) != time.Hour {
		t.Fatal("ignored HTTP date")
	}
	for value, want := range map[string]time.Duration{"90": 90 * time.Second, "": 5 * time.Minute, "invalid": 5 * time.Minute, "99999999999999999999": 5 * time.Minute} {
		got := requestExternalIP(t.Context(), locationTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {value}}, Body: http.NoBody}, nil
		}), FreeIPAPI)
		if got.RetryAfter != want || got.Failure != "HTTP 429" {
			t.Fatalf("unexpected cooldown: %+v", got)
		}
	}
}

// The loopback server rejects the request after reading the destination.
// Neither DNS nor a connection to a real address is needed for this test.
func TestExternalIPThroughSocks(t *testing.T) {
	for provider, host := range map[IPProvider]string{FreeIPAPI: "free.freeipapi.com", IPify: "api64.ipify.org"} {
		testRejectedCheck(t, host, "AsIs", func(ctx context.Context, s *Session) bool {
			info := s.LookupExternalIP(ctx, provider)
			return info.Address == "" && info.Failure != ""
		})
	}
}

func TestLatencyThroughSocks(t *testing.T) {
	testRejectedCheck(t, latencyHost, "AsIs", func(ctx context.Context, s *Session) bool {
		return s.ProbeLatency(ctx) == 0
	})
}

func TestUpdateKeepsDomainThroughSocks(t *testing.T) {
	// ForceIP normally resolves this name to a loopback address. The proxy
	// must instead receive the original domain, even with that strategy.
	const host = "localhost"
	testRejectedCheck(t, host, "ForceIP", func(ctx context.Context, s *Session) bool {
		c, err := s.DialUpdate(ctx, host)
		if err != nil {
			return true
		}
		defer c.Close()
		var b [1]byte
		_, err = c.Read(b[:])
		return err != nil
	})
}

func testRejectedCheck(t *testing.T, host, strategy string, check func(context.Context, *Session) bool) {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	deadline := time.Now().Add(4 * time.Second)
	_ = l.SetDeadline(deadline)
	cfg := fmt.Sprintf(`{"outbounds":[{"protocol":"socks","targetStrategy":%q,"settings":{"address":"127.0.0.1","port":%d}}]}`, strategy, l.Addr().(*net.TCPAddr).Port)
	s, err := Open(t.Context(), model.Profile{Kind: "socks5", Native: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- check(ctx, s) }()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(deadline)
	read := func(n int) string {
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	hello := read(2)
	if hello[0] != 5 || !strings.Contains(read(int(hello[1])), "\x00") {
		t.Fatal("SOCKS negotiation")
	}
	if _, err = c.Write([]byte{5, 0}); err != nil {
		t.Fatal(err)
	}
	head := read(5)
	if head[:4] != "\x05\x01\x00\x03" || read(int(head[4])) != host || read(2) != "\x01\xbb" {
		t.Fatal("expected a domain CONNECT on port 443")
	}
	_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
	_ = c.Close()
	select {
	case failed := <-done:
		if !failed {
			t.Fatal("a rejected request returned data")
		}
	case <-ctx.Done():
		t.Fatal("stalled lookup")
	}
	if snap := s.Snapshot(); snap.State != "ready" || snap.Tx != 0 || snap.Rx != 0 || snap.RTT != nil || snap.Loss != nil {
		t.Fatal("display-only lookup affected traffic measurements or session state")
	}
}
