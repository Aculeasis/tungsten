//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"tungsten/internal/ipc"
	"tungsten/internal/model"
	"tungsten/internal/profile"
)

// Keep the probes on their original TEST-NET addresses. Both proxies in
// the cycle can echo the original destination of either WireGuard peer.
func failoverProfiles(peers []ownedProfile) ([]ownedProfile, error) {
	if len(peers) != len(mixedProtocols) {
		return nil, errors.New("incomplete failover peers")
	}
	nets := []string{}
	for _, p := range peers[2:] {
		nets = append(nets, p.dst.Addr().String()+"/32")
	}
	peers[1].dst = peers[4].dst
	conflict, auth := peers[0], peers[4]
	conflict.name += "-conflict"
	auth.name += "-auth"
	peers = append(peers, conflict, auth)
	for _, i := range []int{1, 3, 4, 6} {
		p, err := profile.Parse(peers[i].name, peers[i].source)
		if err != nil {
			return nil, err
		}
		if i == 3 {
			p.Fields["RekeyTimeout"], p.Fields["KeepaliveTimeout"], p.Fields["MaxHandshakeAttempts"] = "1", "1", "2"
		} else {
			p.Options.Rules.Nets = nets
		}
		if i == 6 {
			// The echo server supports only unauthenticated clients.
			p.Fields["Username"] = "synthetic"
		}
		p, err = profile.Render(p)
		if err != nil {
			return nil, err
		}
		peers[i].source = p.Source
	}
	return peers, nil
}

func setFallback(do ipc.Do, from, to ownedProfile) error {
	p, err := call[model.Profile](do, model.Request{Method: "read", ID: from.id})
	if err != nil {
		return err
	}
	if p.ID != from.id || p.Name != from.name || p.Source != from.source {
		return errors.New("profile changed before setting fallback")
	}
	p.FallbackID = to.id
	saved, err := call[model.Profile](do, model.Request{Method: "save", Mode: "text", Profile: p})
	if err != nil {
		return err
	}
	if saved.ID != p.ID || saved.Name != p.Name || saved.Source != p.Source || saved.FallbackID != to.id {
		return errors.New("fallback link not saved")
	}
	return nil
}

func summary(s model.State, id string) model.Summary {
	for _, item := range s.Profiles {
		if item.ID == id {
			return item
		}
	}
	return model.Summary{}
}

type failoverProbe struct {
	do   ipc.Do
	dial dialFunc
}

func (f failoverProbe) wait(ctx context.Context, timeout time.Duration, match func(model.State) bool) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		s, err := state(f.do)
		if err != nil {
			return err
		}
		if match(s) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Confirm delivery through the expected peer and wait until the installed
// service has observed a reply. This rules out direct traffic as a success.
func (f failoverProbe) echo(ctx context.Context, p ownedProfile, dst netip.AddrPort, keep bool) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := f.dial(ctx, "tcp", dst.String())
	if err != nil {
		return nil, err
	}
	if err = exchange(ctx, c, "tcp", "failover"); err == nil {
		select {
		case h := <-p.hits:
			if h.network != "tcp" || h.dst != dst {
				err = errors.New("unexpected fallback destination")
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err == nil {
		err = f.wait(ctx, 5*time.Second, func(s model.State) bool {
			q := summary(s, p.id)
			return q.Active && q.State == "connected" && q.Rx != 0
		})
	}
	if err != nil || !keep {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Provoke a real transport failure. A single unanswered UDP datagram
// prompts an encrypted peer's handshake retries without TCP retransmits.
func (f failoverProbe) lose(ctx context.Context, from, to ownedProfile, code, outcome string) error {
	before, err := state(f.do)
	if err != nil {
		return err
	}
	if q := summary(before, from.id); !q.Active || q.FallbackID != to.id {
		return errors.New("wrong active profile or fallback")
	}
	timeout := 35 * time.Second
	if from.protocol == "wg" {
		timeout = 165 * time.Second
	}
	if code != "serverAuth" {
		from.closePeer()
	}
	conn, err := f.dial(ctx, "udp", from.dst.String())
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("failover")); err != nil {
		return err
	}
	var rejected string
	var failedAt time.Time
	var old, next model.Summary
	err = f.wait(ctx, timeout, func(s model.State) bool {
		old, next = summary(s, from.id), summary(s, to.id)
		if old.State != "error" || old.Problem == nil || old.Problem.Code != code {
			return false
		}
		if old.Active && failedAt.IsZero() {
			failedAt = time.Now()
		}
		switch outcome {
		case "active":
			return old.Active && next.Active && next.State == "connected" && s.FailoverID == before.FailoverID && len(s.FailoverErrors) == 0
		case "conflict":
			for _, e := range s.FailoverErrors {
				if e.FromID == from.id && e.ToID == to.id && e.Problem != nil && e.Problem.Code == "conflictAppNetwork" {
					rejected = e.ID
				}
			}
			return old.Active && !next.Active && rejected != "" && s.FailoverID == before.FailoverID
		default:
			return !old.Active && next.Active && next.State == "ready" && s.FailoverID != before.FailoverID
		}
	})
	if err != nil {
		problem := ""
		if old.Problem != nil {
			problem = old.Problem.Code
		}
		return fmt.Errorf("%s %s, source %s/%s active=%t, target %s active=%t: %w", from.protocol, outcome, old.State, problem, old.Active, next.State, next.Active, err)
	}
	if outcome == "delayed" && (failedAt.IsZero() || time.Since(failedAt) < 9*time.Second) {
		return errors.New("second switch skipped the 10-second delay")
	}
	if rejected != "" {
		if _, err = f.do(model.Request{Method: "ackFailover", ID: rejected}); err != nil {
			return err
		}
		return f.wait(ctx, 2*time.Second, func(s model.State) bool { return len(s.FailoverErrors) == 0 })
	}
	return nil
}

func runFailover(ctx context.Context, do ipc.Do, peers []ownedProfile, dial dialFunc) (result error) {
	if err := preflight(do); err != nil {
		return err
	}
	ps, err := failoverProfiles(peers)
	if err != nil {
		return err
	}
	attempted := 0
	defer func() { result = errors.Join(result, cleanup(do, ps[:attempted])) }()
	for i := range ps {
		if err := ctx.Err(); err != nil {
			return err
		}
		attempted++
		if err := ps[i].save(do); err != nil {
			return fmt.Errorf("save failover profile %d: %w", i+1, err)
		}
	}
	control, b, wg, awg, a, conflict, auth := ps[0], ps[1], ps[2], ps[3], ps[4], ps[5], ps[6]
	for _, p := range []ownedProfile{auth, awg, wg, b} {
		if err := setFallback(do, p, a); err != nil {
			return err
		}
	}
	if err := setFallback(do, a, b); err != nil {
		return err
	}
	f := failoverProbe{do, dial}
	start := func(p ownedProfile) error { _, err := do(model.Request{Method: "start", ID: p.id}); return err }
	stop := func(p ownedProfile) error { _, err := do(model.Request{Method: "stop", ID: p.id}); return err }
	if err := start(control); err != nil {
		return err
	}
	c, err := f.echo(ctx, control, control.dst, true)
	if err != nil {
		return err
	}
	defer c.Close()
	for _, p := range []ownedProfile{auth, awg, wg} {
		if err := start(p); err != nil {
			return err
		}
		code := "serverAuth"
		if p.id != auth.id {
			code = "wgTimeout"
			if _, err := f.echo(ctx, p, p.dst, false); err != nil {
				return fmt.Errorf("%s before loss: %w", p.protocol, err)
			}
		}
		if err := f.lose(ctx, p, a, code, "switch"); err != nil {
			return err
		}
		if _, err := f.echo(ctx, a, p.dst, false); err != nil {
			return fmt.Errorf("%s after switch: %w", p.protocol, err)
		}
		if err := stop(a); err != nil {
			return err
		}
		fmt.Printf("PASS %s %s -> SOCKS5 TCP\n", p.protocol, code)
	}
	if err := start(a); err != nil {
		return err
	}
	if _, err := f.echo(ctx, a, a.dst, false); err != nil {
		return err
	}
	if err := f.lose(ctx, a, b, "serverUnreachable", "switch"); err != nil {
		return err
	}
	if _, err := f.echo(ctx, b, a.dst, false); err != nil {
		return err
	}
	// Bring back the original proxy on the same address. It must not be
	// selected until its replacement fails and the delay has elapsed.
	primary, err := profile.Parse(a.name, a.source)
	if err != nil {
		return err
	}
	back, err := startEchoPort(ctx, primary.Fields["Port"], a.hits, nil)
	if err != nil {
		return fmt.Errorf("restart original proxy: %w", err)
	}
	if err := f.lose(ctx, b, a, "serverUnreachable", "delayed"); err != nil {
		back.close()
		return err
	}
	_, err = f.echo(ctx, a, a.dst, false)
	back.close()
	if err != nil {
		return fmt.Errorf("reverse switch: %w", err)
	}
	fmt.Println("PASS SOCKS5 -> VMess -> SOCKS5 TCP with delay")
	for i, target := range []ownedProfile{control, conflict} {
		if err := stop(a); err != nil {
			return err
		}
		if err := setFallback(do, a, target); err != nil {
			return err
		}
		if err := start(a); err != nil {
			return err
		}
		outcome := []string{"active", "conflict"}[i]
		if err := f.lose(ctx, a, target, "serverUnreachable", outcome); err != nil {
			return err
		}
		fmt.Println("PASS fallback", outcome)
	}
	// Restart the AWG profile while its peer is still offline. A stream
	// of unsent datagrams must not continually reset handshake detection.
	if err := stop(a); err != nil {
		return err
	}
	if err := start(awg); err != nil {
		return err
	}
	udp, err := dial(ctx, "udp", awg.dst.String())
	if err != nil {
		return err
	}
	defer udp.Close()
	var sent int
	err = f.wait(ctx, 15*time.Second, func(s model.State) bool {
		q := summary(s, awg.id)
		if !q.Active {
			return q.State == "error" && q.Problem != nil && q.Problem.Code == "wgTimeout" &&
				summary(s, a.id).Active && sent >= 4
		}
		if _, e := udp.Write([]byte("failover")); e == nil {
			sent++
		}
		return false
	})
	if err != nil {
		return fmt.Errorf("busy AWG failed to switch: %w", err)
	}
	fmt.Println("PASS busy AWG -> SOCKS5")
	if err := exchange(ctx, c, "tcp", "same control stream"); err != nil {
		return fmt.Errorf("unrelated connection interrupted: %w", err)
	}
	fmt.Println("PASS failover isolation")
	return nil
}
