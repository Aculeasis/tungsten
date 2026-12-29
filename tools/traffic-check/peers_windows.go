//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/xtls/xray-core/core"
	"tungsten/internal/model"
	"tungsten/internal/profile"
)

type protocolSet [len(destinations)]string

var mixedProtocols = protocolSet{"vless", "vmess", "wg", "awg", "socks5"}
var xrayProtocols = protocolSet{"xhttp-tls", "grpc-tls", "trojan-tls", "shadowsocks", "reality"}

func makeProfiles(ctx context.Context, exe string, protocols protocolSet) ([]ownedProfile, func(), error) {
	var nonce [12]byte
	rand.Read(nonce[:])
	prefix := "traffic-check-" + hex.EncodeToString(nonce[:])
	var closers []func()
	closeAll := func() {
		for _, closePeer := range closers {
			closePeer()
		}
	}
	var profiles []ownedProfile
	for i, ip := range destinations {
		dst := netip.AddrPortFrom(ip, probePort)
		mock, err := newMockRelease()
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		proto := protocols[i]
		hits := make(chan hit, 64)
		var fields map[string]string
		var closePeer func()
		kind := proto
		switch proto {
		case "wg", "awg":
			fields, closePeer, err = startWGPeer(ctx, dst, hits, proto == "awg", mock.serve)
		default:
			if proto != "socks5" {
				kind = "xray"
			}
			fields, closePeer, err = startProxy(ctx, proto, hits, mock)
		}
		if err != nil {
			closeAll()
			return nil, nil, fmt.Errorf("%s: %w", proto, err)
		}
		closePeer = sync.OnceFunc(closePeer)
		closers = append(closers, closePeer)
		name := fmt.Sprintf("%s-%d", prefix, i+1)
		options := model.DefaultOptions()
		options.BypassLAN = "off"
		options.OnFailure = "block"
		options.Rules = model.Rules{Apps: []string{exe}, Nets: []string{ip.String() + "/32"}}
		parsed, err := profile.Render(model.Profile{Name: name, Kind: kind, Options: options, Fields: fields})
		if err != nil {
			closeAll()
			return nil, nil, fmt.Errorf("%s: %w", proto, err)
		}
		profiles = append(profiles, ownedProfile{name: name, source: parsed.Source, dst: dst, protocol: proto, hits: hits, updates: mock, closePeer: closePeer})
	}
	return profiles, closeAll, nil
}

// Xray has one outbound, a dedicated loopback echo server. The inbound
// has no way to reach any of the requested destinations directly.
func startProxy(ctx context.Context, variant string, hits chan hit, mock *mockRelease) (result map[string]string, closeAll func(), err error) {
	echo, err := startEcho(ctx, hits, mock.serve)
	if err != nil {
		return nil, nil, err
	}
	port := echo.listener.Addr().(*net.TCPAddr).Port
	fields := map[string]string{"Server": "127.0.0.1", "Port": strconv.Itoa(port)}
	if variant == "socks5" {
		return fields, echo.close, nil
	}

	// All exits, including partial setup, own the resources opened so far.
	var server *core.Instance
	var workers sync.WaitGroup
	ctx, cancel := context.WithCancel(ctx)
	cleanup := func() {
		cancel()
		if server != nil {
			_ = server.Close()
		}
		workers.Wait()
		echo.close()
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	// Hold the port until Xray takes over. Shadowsocks uses both protocols.
	listenPort, releasePort, err := reservePort(variant == "shadowsocks")
	if err != nil {
		return nil, nil, err
	}
	defer releasePort()
	fields["Port"] = strconv.Itoa(listenPort)
	stream := map[string]any{"network": "tcp"}
	settings, err := configureProxy(ctx, variant, fields, stream, mock.server.Certificates[0], &workers)
	if err != nil {
		return nil, nil, err
	}
	data, err := json.Marshal(map[string]any{
		"log":       map[string]string{"loglevel": "none"},
		"inbounds":  []any{map[string]any{"listen": "127.0.0.1", "port": listenPort, "protocol": fields["Protocol"], "settings": settings, "streamSettings": stream}},
		"outbounds": []any{map[string]any{"protocol": "socks", "settings": map[string]any{"address": "127.0.0.1", "port": port}}},
	})
	if err != nil {
		return nil, nil, err
	}
	cfg, err := core.LoadConfig("json", bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	server, err = core.New(cfg)
	if err != nil {
		return nil, nil, err
	}
	releasePort()
	if err = server.Start(); err != nil {
		return nil, nil, err
	}
	return fields, cleanup, nil
}

func reservePort(both bool) (int, func(), error) {
	for attempt := range 32 {
		// Windows may reserve different port ranges for TCP and UDP.
		addr := "127.0.0.1:0"
		var udp net.PacketConn
		var err error
		if both && attempt%2 == 1 {
			udp, err = net.ListenPacket("udp4", addr)
			if err != nil {
				continue
			}
			addr = udp.LocalAddr().String()
		}
		tcp, err := net.Listen("tcp4", addr)
		if err != nil {
			if udp != nil {
				_ = udp.Close()
			}
			continue
		}
		if both && udp == nil {
			udp, err = net.ListenPacket("udp4", tcp.Addr().String())
			if err != nil {
				_ = tcp.Close()
				continue
			}
		}
		return tcp.Addr().(*net.TCPAddr).Port, sync.OnceFunc(func() {
			_ = tcp.Close()
			if udp != nil {
				_ = udp.Close()
			}
		}), nil
	}
	return 0, nil, errors.New("no available loopback port")
}

func configureProxy(ctx context.Context, variant string, fields map[string]string, stream map[string]any, cert tls.Certificate, workers *sync.WaitGroup) (map[string]any, error) {
	var id [16]byte
	rand.Read(id[:])
	secret := hex.EncodeToString(id[:])
	uuid := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	settings := map[string]any{}
	switch variant {
	case "shadowsocks":
		fields["Protocol"], fields["Method"], fields["Password"] = "shadowsocks", "aes-128-gcm", secret
		return map[string]any{"method": fields["Method"], "password": secret, "network": "tcp,udp"}, nil
	case "trojan-tls":
		fields["Protocol"], fields["Password"] = "trojan", secret
		settings["clients"] = []any{map[string]string{"password": secret}}
	case "vmess", "vless", "grpc-tls", "xhttp-tls", "reality":
		fields["Protocol"], fields["UUID"] = "vless", uuid
		settings["clients"] = []any{map[string]string{"id": uuid}}
		if variant == "vmess" {
			fields["Protocol"] = "vmess"
			return settings, nil
		}
		settings["decryption"] = "none"
	default:
		return nil, errors.New("unsupported test protocol")
	}
	switch variant {
	case "vless", "xhttp-tls":
		fields["Network"], fields["Path"] = "xhttp", "/echo"
		stream["network"], stream["xhttpSettings"] = "xhttp", map[string]string{"path": "/echo"}
		if variant == "vless" {
			return settings, nil
		}
	case "grpc-tls":
		fields["Network"], fields["ServiceName"] = "grpc", "echo"
		stream["network"], stream["grpcSettings"] = "grpc", map[string]string{"serviceName": "echo"}
	case "reality":
		target, err := configureReality(fields, stream, cert)
		if err != nil {
			return nil, err
		}
		serveTCP(ctx, target, workers, func(c net.Conn) {
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			_, _ = io.Copy(io.Discard, c)
		})
		return settings, nil
	}
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		return nil, err
	}
	encode := func(kind string, b []byte) []string {
		return []string{string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))}
	}
	fields["Security"], fields["ServerName"] = "tls", "localhost"
	fields["PinnedPeerCertSHA256"] = fmt.Sprintf("%x", sha256.Sum256(cert.Certificate[0]))
	stream["security"] = "tls"
	stream["tlsSettings"] = map[string]any{"certificates": []any{map[string]any{
		"certificate": encode("CERTIFICATE", cert.Certificate[0]), "key": encode("PRIVATE KEY", key),
	}}}
	return settings, nil
}

func configureReality(fields map[string]string, stream map[string]any, cert tls.Certificate) (net.Listener, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	target, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519}, NextProtos: []string{"h2", "http/1.1"}})
	if err != nil {
		return nil, err
	}
	fields["Security"], fields["ServerName"], fields["Fingerprint"] = "reality", "localhost", "chrome"
	fields["PublicKey"] = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	fields["ShortID"] = "0123456789abcdef"
	stream["security"] = "reality"
	stream["realitySettings"] = map[string]any{
		"target": target.Addr().String(), "serverNames": []string{"localhost"},
		"privateKey": base64.RawURLEncoding.EncodeToString(key.Bytes()), "shortIds": []string{fields["ShortID"]},
	}
	return target, nil
}
