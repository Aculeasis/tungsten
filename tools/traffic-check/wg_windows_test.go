//go:build windows && amd64

package main

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/profile"
)

func TestLocalWGPeers(t *testing.T) {
	requireIsolatedGuest(t)
	for _, amnezia := range []bool{false, true} {
		name := "wg"
		if amnezia {
			name = "awg"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			dst := netip.MustParseAddrPort("192.0.2.11:46123")
			hits := make(chan hit, 16)
			fields, closePeer, err := startWGPeer(ctx, dst, hits, amnezia, func(c net.Conn) { _, _ = io.Copy(c, c) })
			if err != nil {
				t.Fatal(err)
			}
			defer closePeer()
			options := model.DefaultOptions()
			options.Rules.Nets = []string{dst.Addr().String() + "/32"}
			p, err := profile.Render(model.Profile{Name: name, Kind: name, Fields: fields, Options: options})
			if err != nil {
				t.Fatal(err)
			}
			s, err := engine.Open(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for _, network := range []string{"tcp", "udp"} {
				c, err := s.Dial(ctx, network, dst.String())
				if err != nil {
					t.Fatal(err)
				}
				if err = exchange(ctx, c, network, "synthetic"); err != nil {
					c.Close()
					t.Fatal(err)
				}
				c.Close()
				select {
				case h := <-hits:
					if h.network != network || h.dst != dst {
						t.Fatal("unexpected hit")
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			for _, host := range []string{"api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"} {
				c, err := s.DialUpdate(ctx, host)
				if err != nil {
					t.Fatalf("%s: %v", host, err)
				}
				err = exchange(ctx, c, "tcp", "synthetic-update")
				c.Close()
				if err != nil {
					t.Fatalf("%s: %v", host, err)
				}
			}
		})
	}
}
