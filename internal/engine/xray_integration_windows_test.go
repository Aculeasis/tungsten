//go:build windows && amd64

package engine

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/xtls/xray-core/core"

	"tungsten/internal/profile"
)

// Windows can assign a TCP port which is reserved for UDP (and vice
// versa). Shadowsocks needs the same port for both listeners. Ask the OS
// for ephemeral ports, keeping both sockets until Xray takes over.
func reserveLocalInbound(t *testing.T, needUDP bool) (int, func()) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 32; attempt++ {
		var udp net.PacketConn
		addr := "127.0.0.1:0"
		if needUDP && attempt%2 == 0 {
			udp, lastErr = net.ListenPacket("udp4", addr)
			if lastErr != nil {
				continue
			}
			addr = udp.LocalAddr().String()
		}
		tcp, err := net.Listen("tcp4", addr)
		if err != nil {
			if udp != nil {
				udp.Close()
			}
			lastErr = err
			continue
		}
		if needUDP && udp == nil {
			udp, lastErr = net.ListenPacket("udp4", tcp.Addr().String())
			if lastErr != nil {
				tcp.Close()
				continue
			}
		}
		return tcp.Addr().(*net.TCPAddr).Port, func() {
			tcp.Close()
			if udp != nil {
				udp.Close()
			}
		}
	}
	t.Fatalf("reserve loopback port (UDP=%t): %v", needUDP, lastErr)
	return 0, nil
}

// These servers and credentials exist only for the duration of the test.
// No external endpoints or system network configuration are used.
func TestXrayLocalProtocols(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	const password = "synthetic-test-secret"
	for _, protocol := range []string{"vless", "vmess", "trojan", "shadowsocks"} {
		t.Run(protocol, func(t *testing.T) {
			port, release := reserveLocalInbound(t, protocol == "shadowsocks")
			var settings, link string
			switch protocol {
			case "vless":
				settings = fmt.Sprintf(`{"clients":[{"id":"%s"}],"decryption":"none"}`, id)
				link = fmt.Sprintf("vless://%s@127.0.0.1:%d?encryption=none", id, port)
			case "vmess":
				settings = fmt.Sprintf(`{"clients":[{"id":"%s","alterId":0}]}`, id)
				data := fmt.Sprintf(`{"v":"2","add":"127.0.0.1","port":"%d","id":"%s","aid":"0","scy":"auto","net":"tcp"}`, port, id)
				link = "vmess://" + base64.RawStdEncoding.EncodeToString([]byte(data))
			case "trojan":
				settings = fmt.Sprintf(`{"clients":[{"password":"%s"}]}`, password)
				link = fmt.Sprintf("trojan://%s@127.0.0.1:%d?security=none", password, port)
			case "shadowsocks":
				settings = fmt.Sprintf(`{"method":"aes-128-gcm","password":"%s","network":"tcp,udp"}`, password)
				cred := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:" + password))
				link = fmt.Sprintf("ss://%s@127.0.0.1:%d", cred, port)
			}
			portConfig := localXrayServerConfig(port, protocol, json.RawMessage(settings), nil)
			server := startLocalXray(t, portConfig, release)
			defer server.Close()
			p, err := profile.Parse("local-test", link)
			if err != nil {
				t.Fatalf("import profile: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			session, err := Open(ctx, p)
			if err != nil {
				t.Fatalf("open profile: %v", err)
			}
			defer session.Close()
			for _, network := range []string{"tcp", "udp"} {
				t.Run(network, func(t *testing.T) {
					payloads := []string{"first-test", "second-test"}
					if network == "udp" && protocol == "shadowsocks" {
						// The estimated payload for a 1500-byte route must not become a hard cap.
						payloads = append(payloads, strings.Repeat("x", 1433), strings.Repeat("y", 1434))
					}
					if err := localExchange(ctx, session, network, localEcho(t, network), payloads...); err != nil {
						t.Fatalf("exchange: %v", err)
					}
					if network == "tcp" && session.Snapshot().TCPMSS <= 0 {
						t.Fatal("missing TCP MSS from the proxy connection")
					}
				})
			}
		})
	}
}

// Generate an ephemeral certificate in memory. The TLS client pins its exact
// SHA-256 digest and never changes the operating system trust store.
func localCertificate(t *testing.T) (certPEM, keyPEM []byte, digest string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	sum := sha256.Sum256(der)
	return certPEM, keyPEM, hex.EncodeToString(sum[:])
}

// Local peers only allow egress to IPv4 loopback.
func localXrayServerConfig(port int, protocol string, settings any, stream map[string]any) map[string]any {
	inbound := map[string]any{"listen": "127.0.0.1", "port": port, "protocol": protocol, "settings": settings}
	if stream != nil {
		inbound["streamSettings"] = stream
	}
	return map[string]any{
		"log":      map[string]any{"loglevel": "none"},
		"inbounds": []any{inbound},
		"outbounds": []any{map[string]any{"protocol": "freedom", "settings": map[string]any{
			"firewall": []any{map[string]any{"action": "allow", "ip": []string{"127.0.0.1/32"}}, map[string]any{"action": "block"}},
		}}},
	}
}

func localXrayJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// release closes the reserved sockets immediately before the listener starts.
// The caller owns the returned instance and closes it.
func startLocalXray(t *testing.T, config map[string]any, release func()) *core.Instance {
	t.Helper()
	cfg, err := core.LoadConfig("json", strings.NewReader(localXrayJSON(t, config)))
	if err != nil {
		release()
		t.Fatalf("server configuration: %v", err)
	}
	server, err := core.New(cfg)
	release()
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	if err := server.Start(); err != nil {
		_ = server.Close()
		t.Fatalf("start server: %v", err)
	}
	return server
}

func localVlessConfig(port int, stream map[string]any) map[string]any {
	return localXrayServerConfig(port, "vless", map[string]any{
		"clients": []any{map[string]any{"id": localVlessID}}, "decryption": "none",
	}, stream)
}

const localVlessID = "11111111-2222-4333-8444-555555555555"

func openLocalVless(t *testing.T, ctx context.Context, port int, id string, stream map[string]any) *Session {
	t.Helper()
	doc := map[string]any{"outbounds": []any{map[string]any{
		"protocol":       "vless",
		"settings":       map[string]any{"address": "127.0.0.1", "port": port, "id": id, "encryption": "none"},
		"streamSettings": stream,
	}}}
	p, err := profile.Parse("local-vless-test", localXrayJSON(t, doc))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	session, err := Open(ctx, p)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return session
}

// Exchange preserves datagram boundaries and bounds logical Xray pipe reads.
func localExchange(ctx context.Context, session *Session, network, target string, payloads ...string) error {
	conn, err := session.Dial(ctx, network, target)
	if err != nil {
		return err
	}
	defer conn.Close()
	done := make(chan error, 1)
	go func() {
		for _, payload := range payloads {
			if _, err := conn.Write([]byte(payload)); err != nil {
				done <- err
				return
			}
			reply := make([]byte, len(payload)+1)
			var n int
			var err error
			if network == "udp" {
				n, err = conn.Read(reply)
			} else {
				n, err = io.ReadFull(conn, reply[:len(payload)])
			}
			if err != nil {
				done <- err
				return
			}
			if string(reply[:n]) != payload {
				done <- fmt.Errorf("unexpected echo")
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type localSecurity struct {
	server, client, invalid map[string]any
}

func localTLSClient(certDigest string) map[string]any {
	return map[string]any{"security": "tls", "tlsSettings": map[string]any{
		"serverName": "localhost", "pinnedPeerCertSha256": certDigest, "disableSystemRoot": true,
	}}
}

func makeLocalSecurity(t *testing.T, security string) localSecurity {
	t.Helper()
	cert, key, digest := localCertificate(t)
	if security == "tls" {
		return localSecurity{
			server: map[string]any{"security": "tls", "tlsSettings": map[string]any{
				"certificates": []any{map[string]any{"certificate": []string{string(cert)}, "key": []string{string(key)}}},
			}},
			client: localTLSClient(digest), invalid: localTLSClient(strings.Repeat("00", 32)),
		}
	}
	// REALITY uses a local TLS handshake target and never contacts a public site.
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	target, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519}, NextProtos: []string{"h2", "http/1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = target.Close() })
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(20 * time.Second))
				_, _ = io.Copy(io.Discard, c)
			}()
		}
	}()
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	client := func(public []byte) map[string]any {
		return map[string]any{"security": "reality", "realitySettings": map[string]any{
			"serverName": "localhost", "fingerprint": "chrome",
			"publicKey": enc.EncodeToString(public), "shortId": "0123456789abcdef",
		}}
	}
	return localSecurity{
		server: map[string]any{"security": "reality", "realitySettings": map[string]any{
			"target": target.Addr().String(), "serverNames": []string{"localhost"},
			"privateKey": enc.EncodeToString(private.Bytes()), "shortIds": []string{"0123456789abcdef"},
		}},
		client: client(private.PublicKey().Bytes()), invalid: client(other.PublicKey().Bytes()),
	}
}

func TestXrayLocalVLESSSecurity(t *testing.T) {
	for _, security := range []string{"tls", "reality"} {
		t.Run(security, func(t *testing.T) {
			settings := makeLocalSecurity(t, security)
			port, release := reserveLocalInbound(t, false)
			defer release()
			server := startLocalXray(t, localVlessConfig(port, settings.server), release)
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			session := openLocalVless(t, ctx, port, localVlessID, settings.client)
			defer session.Close()
			if err := localExchange(ctx, session, "tcp", localEcho(t, "tcp"), "secure-echo"); err != nil {
				t.Fatalf("secure exchange: %v", err)
			}
			if session.Snapshot().TCPMSS <= 0 {
				t.Fatal("missing TCP MSS from the secure transport")
			}
		})
	}
}

func localEcho(t *testing.T, network string) string {
	t.Helper()
	if network == "udp" {
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		go func() {
			buf := make([]byte, 65535)
			for {
				n, addr, err := c.ReadFrom(buf)
				if err != nil {
					return
				}
				_, _ = c.WriteTo(buf[:n], addr)
			}
		}()
		return c.LocalAddr().String()
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(8 * time.Second))
		_, _ = io.Copy(c, c)
	}()
	return l.Addr().String()
}
