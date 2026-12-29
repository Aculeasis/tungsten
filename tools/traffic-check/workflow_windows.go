//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"time"

	"tungsten/internal/ipc"
	"tungsten/internal/model"
)

const probePort = 46123

var destinations = [...]netip.Addr{
	netip.MustParseAddr("192.0.2.11"), netip.MustParseAddr("192.0.2.12"),
	netip.MustParseAddr("198.51.100.11"), netip.MustParseAddr("198.51.100.12"),
	netip.MustParseAddr("203.0.113.11"),
}

func call[T any](do ipc.Do, req model.Request) (T, error) {
	var value T
	b, err := do(req)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(b, &value); err != nil {
		return value, errors.New("Некорректный ответ службы")
	}
	return value, nil
}

func state(do ipc.Do) (model.State, error) {
	return call[model.State](do, model.Request{Method: "state"})
}

func preflight(do ipc.Do) error {
	s, err := state(do)
	if err != nil {
		return fmt.Errorf("Служба недоступна: %w", err)
	}
	if !s.Online || s.Version != model.Version || len(s.Profiles) != 0 || s.Selected != "" {
		return errors.New("Требуется свежая служба Tungsten без профилей")
	}
	// Refuse customized settings so the probe cannot alter existing policy.
	normalize := func(v model.Settings) model.Settings {
		if len(v.AutoProfiles) == 0 {
			v.AutoProfiles = nil
		}
		if len(v.Rules.Apps) == 0 {
			v.Rules.Apps = nil
		}
		if len(v.Rules.ExcludeApps) == 0 {
			v.Rules.ExcludeApps = nil
		}
		if len(v.Rules.Nets) == 0 {
			v.Rules.Nets = nil
		}
		if len(v.Rules.ExcludeNets) == 0 {
			v.Rules.ExcludeNets = nil
		}
		return v
	}
	want := model.DefaultSettings()
	want.MultiConnect, want.HideExternalIP = true, true
	if !reflect.DeepEqual(normalize(s.Settings), normalize(want)) {
		return errors.New("На свежей установке включите только одновременные подключения и скрытие внешнего IP")
	}
	return nil
}

type ownedProfile struct {
	name, source, id string
	protocol         string
	dst              netip.AddrPort
	hits             chan hit
	updates          *mockRelease
	closePeer        func()
}

func (p *ownedProfile) save(do ipc.Do) error {
	saved, err := call[model.Profile](do, model.Request{Method: "save", Mode: "text", Profile: model.Profile{Name: p.name, Source: p.source}})
	if err != nil {
		return err
	}
	if saved.ID == "" || saved.Name != p.name || saved.Source != p.source || saved.FallbackID != "" {
		return errors.New("Служба не подтвердила профиль")
	}
	p.id = saved.ID
	return nil
}

// Cleanup checks both the name and the exact source before stopping or deleting.
// This also handles a save whose IPC response was lost after the commit.
func cleanup(do ipc.Do, attempted []ownedProfile) error {
	var errs []error
	for _, p := range attempted {
		s, err := state(do)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, item := range s.Profiles {
			if item.Name != p.name {
				continue
			}
			q, err := call[model.Profile](do, model.Request{Method: "read", ID: item.ID})
			if err != nil || q.ID != item.ID || q.Name != p.name || q.Source != p.source || (p.id != "" && p.id != item.ID) {
				errs = append(errs, fmt.Errorf("Профиль %s изменён или не подтверждён, оставлен без изменений", p.name))
				continue
			}
			if item.Active {
				if _, err = do(model.Request{Method: "stop", ID: item.ID}); err != nil {
					errs = append(errs, err)
					continue
				}
			}
			if _, err = do(model.Request{Method: "delete", ID: item.ID}); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

type hit struct {
	network string
	dst     netip.AddrPort
}
type dialFunc func(context.Context, string, string) (net.Conn, error)

func exchange(ctx context.Context, conn net.Conn, network, payload string) error {
	deadline := time.Now().Add(12 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if _, err := conn.Write([]byte(payload)); err != nil {
		return err
	}
	buf := make([]byte, len(payload)+1)
	var n int
	var err error
	if network == "udp" {
		n, err = conn.Read(buf)
	} else {
		n, err = io.ReadFull(conn, buf[:len(payload)])
	}
	if err != nil {
		return err
	}
	if string(buf[:n]) != payload {
		return errors.New("Ответ echo не совпадает")
	}
	return nil
}

type serviceDial func(context.Context, string, string, string) (net.Conn, error)

func run(ctx context.Context, do ipc.Do, profiles []ownedProfile, dial dialFunc, dialUpdate serviceDial) (result error) {
	if err := preflight(do); err != nil {
		return err
	}
	if len(profiles) != len(destinations) {
		return errors.New("incomplete test peers")
	}
	var attempted []ownedProfile
	defer func() { result = errors.Join(result, cleanup(do, attempted)) }()
	for i := range profiles {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := &profiles[i]
		attempted = append(attempted, *p)
		if err := p.save(do); err != nil {
			return fmt.Errorf("Сохранение профиля %d: %w", i+1, err)
		}
		attempted[len(attempted)-1].id = p.id
		if _, err := do(model.Request{Method: "start", ID: p.id}); err != nil {
			return fmt.Errorf("Запуск профиля %d: %w", i+1, err)
		}
	}
	var connections []net.Conn
	defer func() {
		for _, c := range connections {
			_ = c.Close()
		}
	}()
	for i, p := range profiles {
		for _, network := range []string{"tcp", "udp"} {
			conn, err := dial(ctx, network, p.dst.String())
			if err != nil {
				return fmt.Errorf("Профиль %d, %s: %w", i+1, network, err)
			}
			connections = append(connections, conn)
			size := 1200
			if network == "tcp" {
				size = 32 << 10
			}
			payload := fmt.Sprintf("traffic-check-%d-%s", i+1, network)
			if err := exchange(ctx, conn, network, payload+strings.Repeat("x", size-len(payload))); err != nil {
				return fmt.Errorf("Профиль %d, %s: %w", i+1, network, err)
			}
			// A direct connection must never count as a successful test.
			select {
			case h := <-p.hits:
				if h.network != network || h.dst != p.dst {
					return errors.New("Получен запрос для другого профиля")
				}
			case <-time.After(12 * time.Second):
				return errors.New("Сервер не подтвердил запрос")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	// The service samples counters periodically.
	for {
		s, err := state(do)
		if err != nil {
			return err
		}
		active := make(map[string]model.Summary)
		for _, q := range s.Profiles {
			if q.Active && q.Tx > 0 && q.Rx > 0 {
				active[q.ID] = q
			}
		}
		ok := true
		for _, p := range profiles {
			ok = ok && active[p.id].Active
		}
		if ok {
			for _, p := range profiles {
				if q := active[p.id]; q.Kind == "xray" {
					fmt.Printf("INFO %s TCP-sample=%t\n", p.protocol, q.TCPMSS > 0)
				}
			}
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Статистика не подтверждена: %w", ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}

	var first model.UpdateRoute
	for i, p := range profiles {
		route, err := waitRoute(ctx, do, p.id)
		if err != nil {
			return fmt.Errorf("%s route: %w", p.protocol, err)
		}
		if i == 0 {
			first = route
		}
		err = p.updates.check(ctx, func(ctx context.Context, host string) (net.Conn, error) {
			return dialUpdate(ctx, route.ID, route.Session, host)
		})
		if err != nil {
			return fmt.Errorf("%s update: %w", p.protocol, err)
		}
		fmt.Printf("PASS %s TCP UDP HTTPS\n", p.protocol)
	}
	// Interrupt the next download at the CDN redirect, after the signed
	// manifest has been verified. The old route must not be reselected.
	rejected := errors.New("stopped update session rejected")
	err := profiles[0].updates.check(ctx, func(ctx context.Context, host string) (net.Conn, error) {
		if host != assetHost {
			return dialUpdate(ctx, first.ID, first.Session, host)
		}
		if _, err := do(model.Request{Method: "stop", ID: first.ID}); err != nil {
			return nil, err
		}
		c, err := dialUpdate(ctx, first.ID, first.Session, host)
		if err != nil && ctx.Err() == nil {
			return nil, rejected
		}
		return c, err
	})
	if !errors.Is(err, rejected) {
		return fmt.Errorf("expected a rejected redirect after disconnect, got %v", err)
	}
	fmt.Println("PASS interrupted redirect")
	// The remaining tunnels must keep their original TCP streams.
	for i := 1; i < len(profiles); i++ {
		if err := exchange(ctx, connections[2*i], "tcp", "remaining-profile"); err != nil {
			return fmt.Errorf("Изоляция %s: %w", profiles[i].protocol, err)
		}
		select {
		case <-profiles[i].hits:
			return errors.New("Существующее соединение было заменено")
		default:
		}
	}
	s, err := state(do)
	if err != nil {
		return err
	}
	for i, p := range profiles {
		found := false
		for _, q := range s.Profiles {
			if q.ID == p.id && q.Active == (i != 0) {
				found = true
				break
			}
		}
		if !found {
			return errors.New("Состояние профилей после остановки не совпало")
		}
	}
	if _, err := do(model.Request{Method: "start", ID: first.ID}); err != nil {
		return err
	}
	fresh, err := waitRoute(ctx, do, first.ID)
	if err != nil {
		return err
	}
	if fresh.Session == first.Session {
		return errors.New("session token reused")
	}
	if c, err := dialUpdate(ctx, first.ID, first.Session, "api.github.com"); err == nil {
		_ = c.Close()
		return errors.New("stale update session accepted")
	}
	if err := profiles[0].updates.check(ctx, func(ctx context.Context, host string) (net.Conn, error) {
		return dialUpdate(ctx, fresh.ID, fresh.Session, host)
	}); err != nil {
		return fmt.Errorf("update after reconnect: %w", err)
	}
	fmt.Println("PASS isolation reconnect")
	return nil
}

func waitRoute(ctx context.Context, do ipc.Do, id string) (model.UpdateRoute, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		r, err := call[model.UpdateRoute](do, model.Request{Method: "updateRoute", ID: id})
		if err != nil {
			return model.UpdateRoute{}, err
		}
		if r.Direct {
			return model.UpdateRoute{}, errors.New("unexpected direct route")
		}
		if !r.Busy && !r.Waiting {
			if r.ID != id || r.Session == "" {
				return model.UpdateRoute{}, errors.New("unexpected VPN route")
			}
			return r, nil
		}
		select {
		case <-ctx.Done():
			return model.UpdateRoute{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
