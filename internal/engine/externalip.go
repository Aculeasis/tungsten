package engine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tungsten/internal/model"
)

type IPProvider uint8

const (
	FreeIPAPI IPProvider = iota
	IPify
)

func (p IPProvider) String() string {
	switch p {
	case FreeIPAPI:
		return "FreeIPAPI"
	case IPify:
		return "ipify"
	}
	return "unknown"
}

func (p IPProvider) endpoint() (host, path string) {
	switch p {
	case FreeIPAPI:
		return "free.freeipapi.com", "/api/v1/json"
	case IPify:
		return "api64.ipify.org", "/?format=json"
	}
	return "", ""
}

// Failure contains only a local diagnostic, never a URL, address or server text.
type ExternalIPResult struct {
	model.ExternalIP
	Failure    string
	RetryAfter time.Duration
}

func rateLimitDelay(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if until, err := http.ParseTime(value); err == nil && until.After(now) {
		return until.Sub(now)
	}
	return 5 * time.Minute
}

func lookupFailure(err error) ExternalIPResult {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var network net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return ExternalIPResult{Failure: "timeout"}
	case errors.As(err, &dns):
		return ExternalIPResult{Failure: "DNS resolution failed"}
	case errors.As(err, &cert):
		return ExternalIPResult{Failure: "TLS certificate verification failed"}
	default:
		return ExternalIPResult{Failure: "tunnel request failed"}
	}
}

// LookupExternalIP is display-only, after a confirmed connection. Do not
// use Session.Dial (traffic accounting), system proxies or a direct fallback.
func (s *Session) LookupExternalIP(parent context.Context, provider IPProvider) ExternalIPResult {
	host, _ := provider.endpoint()
	// DNS, TCP, TLS and reading the response share one deadline per provider.
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	transport := &http.Transport{
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(_ context.Context, network, addr string) (net.Conn, error) {
			// net/http may detach a dial from the request's cancellation.
			if network != "tcp" || addr != host+":443" || s.dialHTTPS == nil || ctx.Err() != nil || s.ctx.Err() != nil {
				return nil, errors.New("external IP lookup unavailable")
			}
			return s.dialHTTPS(ctx, host)
		},
	}
	// This one-shot transport also owns any TLS handshake that net/http
	// detached from the request. Cancel it when the lookup returns.
	defer transport.CloseIdleConnections()
	return requestExternalIP(ctx, transport, provider)
}

func requestExternalIP(ctx context.Context, transport http.RoundTripper, provider IPProvider) ExternalIPResult {
	host, path := provider.endpoint()
	if host == "" {
		return ExternalIPResult{Failure: "unknown provider"}
	}
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+path, nil)
	if err != nil {
		return lookupFailure(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return lookupFailure(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		out := ExternalIPResult{Failure: "HTTP " + strconv.Itoa(resp.StatusCode)}
		if resp.StatusCode == http.StatusTooManyRequests {
			out.RetryAfter = rateLimitDelay(resp.Header.Get("Retry-After"), time.Now())
		}
		return out
	}
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var info struct {
		IP      string `json:"ipAddress"`
		IPify   string `json:"ip"`
		Country string `json:"countryCode"`
		City    string `json:"cityName"`
	}
	if err != nil {
		return lookupFailure(err)
	}
	if len(data) > limit || json.Unmarshal(data, &info) != nil {
		return ExternalIPResult{Failure: "invalid response"}
	}
	if provider == IPify {
		info.IP, info.Country, info.City = info.IPify, "", ""
	}
	ip, err := netip.ParseAddr(info.IP)
	ip = ip.Unmap()
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ExternalIPResult{Failure: "invalid IP address"}
	}
	out := model.ExternalIP{Address: ip.String()}
	code := strings.ToUpper(info.Country)
	if len(code) == 2 && code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z' {
		out.Country = code
	}
	city := strings.TrimSpace(info.City)
	if utf8.RuneCountInString(city) <= 64 && strings.IndexFunc(city, func(r rune) bool {
		return !unicode.IsPrint(r) || r == unicode.ReplacementChar
	}) < 0 {
		out.City = city
	}
	return ExternalIPResult{ExternalIP: out}
}
