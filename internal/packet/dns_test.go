package packet

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

// A query for an A record under the reserved .test domain.
const dnsSection = "\x00\x01\x00\x00\x00\x00\x00\x00\x04demo\x04test\x00\x00\x01\x00\x01"
const dnsQuestion = "\x12\x34\x01\x00" + dnsSection
const dnsAnswer = "\x12\x34\x81\x83" + dnsSection

func TestDNSRelayFailover(t *testing.T) {
	const primary = "192.0.2.53:53"
	const secondary = "192.0.2.54:53"
	for _, tt := range []struct {
		name, network string
		want          []string
	}{
		{"udp timeout", "udp", []string{"udp " + primary, "udp " + secondary}},
		{"tcp timeout", "tcp", []string{"tcp " + primary, "tcp " + secondary}},
		{"tcp-only proxy", "udp", []string{"udp " + primary, "udp " + secondary, "tcp " + primary}},
		{"valid negative answer", "udp", []string{"udp " + primary}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			var calls []string
			route := Route{Profile: "test", Dial: func(ctx context.Context, network, dst string) (net.Conn, error) {
				calls = append(calls, network+" "+dst)
				if tt.name == "tcp-only proxy" && network == "udp" {
					return nil, errors.New("UDP unsupported")
				}
				a, b := net.Pipe()
				answer := len(calls) == len(tt.want)
				go func() {
					defer b.Close()
					buf := make([]byte, 65537)
					query, err := readDNS(b, buf, network == "tcp")
					if err != nil || string(query) != dnsQuestion {
						return
					}
					if !answer {
						<-ctx.Done()
						return
					}
					_ = writeDNS(b, []byte(dnsAnswer), network == "tcp")
				}()
				return a, nil
			}}
			servers := []netip.Addr{netip.MustParseAddr("2001:db8::53"), netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("192.0.2.54")}
			if tt.name == "tcp-only proxy" {
				servers = servers[1:]
			}
			r := DNSRoute(route, servers, false)
			app, local := net.Pipe()
			defer app.Close()
			done := make(chan struct{})
			go func() { defer close(done); relayDNS(ctx, local, *r, tt.network, 150*time.Millisecond) }()
			if err := writeDNS(app, []byte(dnsQuestion), tt.network == "tcp"); err != nil {
				t.Fatal(err)
			}
			got, err := readDNS(app, make([]byte, 65537), tt.network == "tcp")
			cancel()
			<-done
			if err != nil || !bytes.Equal(got, []byte(dnsAnswer)) || !slices.Equal(calls, tt.want) {
				t.Fatalf("unexpected DNS exchange: %v, %v", calls, err)
			}
		})
	}
}

func TestDNSCancelAndNoReplay(t *testing.T) {
	for _, tc := range []string{"cancel", "update"} {
		t.Run(tc, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			r := DNSRoute(Route{Profile: "test", Dial: func(context.Context, string, string) (net.Conn, error) {
				calls++
				if tc == "cancel" {
					cancel()
				}
				return nil, errors.New("unavailable")
			}}, []netip.Addr{netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("192.0.2.54")}, false)
			query := []byte(dnsQuestion)
			if tc == "update" {
				query[2] = 5 << 3
			}
			if resolveDNS(parent, *r, "udp", query, make([]byte, 65537), time.Second) != nil || calls != 1 {
				t.Fatal("unexpected DNS retry")
			}
		})
	}
}
