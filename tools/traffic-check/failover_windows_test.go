//go:build windows && amd64

package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/profile"
	"tungsten/internal/routing"
)

func TestFailoverProfiles(t *testing.T) {
	randomKey := func() string {
		var b [32]byte
		rand.Read(b[:])
		return base64.StdEncoding.EncodeToString(b[:])
	}
	var peers []ownedProfile
	for i, kind := range []string{"socks5", "xray", "wg", "awg", "socks5"} {
		fields := map[string]string{"Server": "127.0.0.1", "Port": "4444"}
		switch kind {
		case "wg", "awg":
			fields = map[string]string{
				"PrivateKey": randomKey(), "PublicKey": randomKey(),
				"Address": "192.0.2.254/32", "Endpoint": "127.0.0.1:4444",
			}
			if kind == "awg" {
				fields["S4"] = "20"
			}
		case "xray":
			fields["Protocol"] = "vmess"
			fields["UUID"] = "11111111-2222-4333-8444-555555555555"
		}
		o := model.DefaultOptions()
		o.Rules = model.Rules{Apps: []string{"probe.exe"}, Nets: []string{destinations[i].String() + "/32"}}
		p, err := profile.Render(model.Profile{Name: fmt.Sprint(i), Kind: kind, Fields: fields, Options: o})
		if err != nil {
			t.Fatal(err)
		}
		peers = append(peers, ownedProfile{name: p.Name, source: p.Source, dst: netip.AddrPortFrom(destinations[i], probePort)})
	}
	ps, err := failoverProfiles(peers)
	if err != nil {
		t.Fatal(err)
	}
	policies := make([]*routing.Policy, len(ps))
	for i, peer := range ps {
		p, err := profile.ParseNew(peer.name, peer.source)
		if err != nil || p.Source != peer.source || engine.Validate(p) != nil {
			t.Fatalf("invalid probe document %d", i)
		}
		p.ID = peer.name
		if i == 6 && p.Fields["Username"] == "" {
			t.Fatal("authentication rejection profile lost its username")
		}
		policies[i], err = routing.Compile(p, model.DefaultSettings())
		if err != nil {
			t.Fatal(err)
		}
		for _, ip := range destinations[2:] {
			if i == 1 || i == 4 {
				if got := routing.Select([]routing.Candidate{{Policy: policies[i]}}, "probe.exe", ip); got.ID != p.ID {
					t.Fatal("proxy did not cover original test destination")
				}
			}
		}
	}
	if routing.Check([]*routing.Policy{policies[0], policies[4]}) != nil ||
		routing.Check([]*routing.Policy{policies[1], policies[4]}) == nil ||
		routing.Check([]*routing.Policy{policies[0], policies[5]}) == nil {
		t.Fatal("unexpected failover rule conflicts")
	}
}

func TestFailoverRejectsEarlySwitch(t *testing.T) {
	for _, delay := range []time.Duration{0, 5 * time.Second, 10 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				from := ownedProfile{id: "a", closePeer: func() {}}
				to := ownedProfile{id: "b"}
				var started time.Time
				probe := failoverProbe{
					do: func(r model.Request) (json.RawMessage, error) {
						a := model.Summary{ID: from.id, FallbackID: to.id, Active: true, State: "connected"}
						b := model.Summary{ID: to.id}
						var s model.State
						if !started.IsZero() {
							a.State, a.Problem = "error", model.Problem("serverUnreachable")
							if time.Since(started) >= delay {
								a.Active, b.Active, b.State, s.FailoverID = false, true, "ready", "switch"
							}
						}
						s.Profiles = []model.Summary{a, b}
						return json.Marshal(s)
					},
					dial: func(context.Context, string, string) (net.Conn, error) {
						started = time.Now()
						a, b := net.Pipe()
						go func() { defer b.Close(); _, _ = io.Copy(io.Discard, b) }()
						return a, nil
					},
				}
				err := probe.lose(t.Context(), from, to, "serverUnreachable", "delayed")
				if (err == nil) != (delay == 10*time.Second) {
					t.Fatalf("wrong result for %s: %v", delay, err)
				}
			})
		})
	}
}
