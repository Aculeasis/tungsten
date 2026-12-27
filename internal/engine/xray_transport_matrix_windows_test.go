//go:build windows && amd64

package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Each transport runs against its own loopback Xray inbound. UDP is
// carried by VLESS and delivered to a local UDP echo socket.
func TestXrayLocalTransportMatrix(t *testing.T) {
	for _, transport := range []struct {
		name     string
		settings map[string]any
	}{
		{"tcp", nil},
		{"ws", map[string]any{"wsSettings": map[string]any{"path": "/test-ws"}}},
		{"grpc", map[string]any{"grpcSettings": map[string]any{"serviceName": "test-grpc"}}},
		{"httpupgrade", map[string]any{"httpupgradeSettings": map[string]any{"path": "/test-upgrade"}}},
		{"xhttp", map[string]any{"xhttpSettings": map[string]any{"path": "/test-xhttp"}}},
		{"xhttp:packet-up", map[string]any{"xhttpSettings": map[string]any{"path": "/test-xhttp", "mode": "packet-up"}}},
		{"xhttp:stream-up", map[string]any{"xhttpSettings": map[string]any{"path": "/test-xhttp", "mode": "stream-up"}}},
		{"xhttp:stream-one", map[string]any{"xhttpSettings": map[string]any{"path": "/test-xhttp", "mode": "stream-one"}}},
		{"ws+tls", map[string]any{"wsSettings": map[string]any{"path": "/test-ws"}}},
		{"grpc+tls", map[string]any{"grpcSettings": map[string]any{"serviceName": "test-grpc"}}},
		{"xhttp+tls", map[string]any{"xhttpSettings": map[string]any{"path": "/test-xhttp"}}},
	} {
		t.Run(transport.name, func(t *testing.T) {
			port, release := reserveLocalInbound(t, false)
			defer release()
			name, security, _ := strings.Cut(transport.name, "+")
			network, _, _ := strings.Cut(name, ":")
			serverStream := map[string]any{"network": network}
			clientStream := map[string]any{"network": network}
			for key, value := range transport.settings {
				serverStream[key], clientStream[key] = value, value
			}
			if security == "tls" {
				settings := makeLocalSecurity(t, security)
				for k, v := range settings.server {
					serverStream[k] = v
				}
				for k, v := range settings.client {
					clientStream[k] = v
				}
			}
			server := startLocalXray(t, localVlessConfig(port, serverStream), release)
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			session := openLocalVless(t, ctx, port, localVlessID, clientStream)
			defer session.Close()
			for _, network := range []string{"tcp", "udp"} {
				t.Run(network, func(t *testing.T) {
					if err := localExchange(ctx, session, network, localEcho(t, network), "first", "second", strings.Repeat("x", 1200)); err != nil {
						t.Fatalf("exchange: %v", err)
					}
				})
			}
		})
	}
}

// A loopback forwarding observer records physical client connection attempts.
// Even when the peer is stopped, the observer accepts and attempts the
// upstream connection, making a negative result observable.
func localPeerObserver(t *testing.T, peerPort int) (int, *atomic.Uint64) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	attempts := new(atomic.Uint64)
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				upstream, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", peerPort), 2*time.Second)
				attempts.Add(1)
				if err != nil {
					return
				}
				defer upstream.Close()
				deadline := time.Now().Add(30 * time.Second)
				_ = client.SetDeadline(deadline)
				_ = upstream.SetDeadline(deadline)
				done := make(chan struct{})
				go func() {
					_, _ = io.Copy(upstream, client)
					_ = upstream.Close()
					close(done)
				}()
				_, _ = io.Copy(client, upstream)
				_ = client.Close()
				<-done
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, attempts
}

// All configured addresses, including the REALITY target, are loopback.
// The observer confirms each attempted connection before checking fallback.
func TestXrayLocalFailureRecovery(t *testing.T) {
	const wrongID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	for _, security := range []string{"tls", "reality"} {
		t.Run(security, func(t *testing.T) {
			settings := makeLocalSecurity(t, security)
			port, release := reserveLocalInbound(t, false)
			defer release()
			config := localVlessConfig(port, settings.server)
			server := startLocalXray(t, config, release)
			defer func() {
				if server != nil {
					_ = server.Close()
				}
			}()
			observerPort, attempts := localPeerObserver(t, port)
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			good := openLocalVless(t, ctx, observerPort, localVlessID, settings.client)
			defer good.Close()
			if err := localExchange(ctx, good, "tcp", localEcho(t, "tcp"), "ping"); err != nil {
				t.Fatalf("initial exchange: %v", err)
			}
			if good.Snapshot().TCPMSS <= 0 {
				t.Fatal("missing TCP MSS")
			}

			checkFailure := func(t *testing.T, session *Session) {
				t.Helper()
				target, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					t.Fatal(err)
				}
				defer target.Close()
				before := attempts.Load()
				attemptCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				err = localExchange(attemptCtx, session, "tcp", target.Addr().String(), "ping")
				cancel()
				if err == nil {
					t.Fatal("invalid exchange succeeded")
				}
				if attempts.Load() <= before {
					t.Fatal("no physical connection attempt observed")
				}
				_ = target.SetDeadline(time.Now().Add(300 * time.Millisecond))
				c, err := target.Accept()
				if err == nil {
					c.Close()
					t.Fatal("target reached by direct fallback")
				}
				if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
					t.Fatalf("accept: %v", err)
				}
			}
			for _, bad := range []struct {
				name, id string
				stream   map[string]any
			}{
				{"credentials", wrongID, settings.client},
				{"security", localVlessID, settings.invalid},
			} {
				t.Run(bad.name, func(t *testing.T) {
					session := openLocalVless(t, ctx, observerPort, bad.id, bad.stream)
					defer session.Close()
					checkFailure(t, session)
				})
			}
			if err := server.Close(); err != nil {
				t.Fatal(err)
			}
			server = nil
			checkFailure(t, good)
			server = startLocalXray(t, config, release)
			if err := localExchange(ctx, good, "tcp", localEcho(t, "tcp"), "ping"); err != nil {
				t.Fatalf("exchange after peer restart: %v", err)
			}
		})
	}
}
