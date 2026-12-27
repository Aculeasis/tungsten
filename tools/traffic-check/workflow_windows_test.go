//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/profile"
	"tungsten/internal/routing"
)

type fakeService struct {
	profiles  map[string]model.Profile
	active    map[string]bool
	mutations []model.Request
	saveErr   error
	tokens    map[string]string
}

func newFake() *fakeService {
	return &fakeService{tokens: map[string]string{}, profiles: map[string]model.Profile{}, active: map[string]bool{}}
}

func (s *fakeService) do(r model.Request) (json.RawMessage, error) {
	var out any = true
	switch r.Method {
	case "state":
		v := model.State{Online: true, Version: model.Version, Settings: model.DefaultSettings()}
		v.Settings.MultiConnect, v.Settings.HideExternalIP = true, true
		for id, p := range s.profiles {
			q := model.Summary{ID: id, Name: p.Name, Active: s.active[id]}
			if q.Active {
				q.Tx, q.Rx = 10, 10
			}
			v.Profiles = append(v.Profiles, q)
		}
		out = v
	case "save":
		s.mutations = append(s.mutations, r)
		p, err := profile.Parse(r.Profile.Name, r.Profile.Source)
		if err != nil {
			return nil, err
		}
		if err := engine.Validate(p); err != nil {
			return nil, err
		}
		if _, err := routing.Compile(p, model.DefaultSettings()); err != nil {
			return nil, err
		}
		p.ID = fmt.Sprint(len(s.profiles) + 1)
		s.profiles[p.ID] = p
		if s.saveErr != nil {
			return nil, s.saveErr
		}
		out = p
	case "read":
		p, ok := s.profiles[r.ID]
		if !ok {
			return nil, errors.New("missing profile")
		}
		out = p
	case "updateRoute":
		if !s.active[r.ID] {
			return nil, errors.New("not active")
		}
		out = model.UpdateRoute{ID: r.ID, Session: s.tokens[r.ID]}
	case "start", "stop", "delete":
		s.mutations = append(s.mutations, r)
		if _, ok := s.profiles[r.ID]; !ok {
			return nil, errors.New("foreign id")
		}
		switch r.Method {
		case "start":
			s.active[r.ID] = true
			s.tokens[r.ID] = fmt.Sprint(len(s.mutations))
		case "stop":
			s.active[r.ID] = false
		case "delete":
			if s.active[r.ID] {
				return nil, errors.New("still active")
			}
			delete(s.profiles, r.ID)
		}
	default:
		return nil, errors.New("unexpected method")
	}
	return json.Marshal(out)
}

// Client libraries can bind UDP on all interfaces even when their peer
// is loopback. Keep those tests out of an ordinary developer test run.
var isolatedGuest = flag.Bool("confirm-isolated-disposable-vm", false, "run protocol clients in an isolated disposable VM")

func requireIsolatedGuest(t *testing.T) {
	t.Helper()
	if !*isolatedGuest {
		t.Skip("requires -confirm-isolated-disposable-vm for real client UDP sockets")
	}
}

func syntheticProfiles(t *testing.T) []ownedProfile {
	t.Helper()
	var profiles []ownedProfile
	for i, ip := range destinations {
		name := fmt.Sprintf("test-%d", i)
		p, err := profile.Render(model.Profile{Name: name, Kind: "socks5", Options: model.DefaultOptions(),
			Fields: map[string]string{"Server": "127.0.0.1", "Port": "12345"}})
		if err != nil {
			t.Fatal(err)
		}
		m, err := newMockRelease()
		if err != nil {
			t.Fatal(err)
		}
		profiles = append(profiles, ownedProfile{name: name, source: p.Source, protocol: "synthetic",
			dst: netip.AddrPortFrom(ip, probePort), hits: make(chan hit, 2), updates: m})
	}
	return profiles
}

func TestWorkflowWithSyntheticIPC(t *testing.T) {
	s := newFake()
	profiles := syntheticProfiles(t)
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		for _, p := range profiles {
			if p.dst.String() == address {
				p.hits <- hit{network, p.dst}
				a, b := net.Pipe()
				go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
				return a, nil
			}
		}
		return nil, errors.New("unexpected destination")
	}
	dialUpdate := func(_ context.Context, id, token, host string) (net.Conn, error) {
		if !s.active[id] || s.tokens[id] != token {
			return nil, errors.New("stale route")
		}
		for _, p := range profiles {
			if p.id == id {
				a, b := net.Pipe()
				go p.updates.serve(b)
				return a, nil
			}
		}
		return nil, errors.New("wrong route")
	}
	checkWorkflow(t, t.Context(), s, profiles, dial, dialUpdate)
}

func TestWorkflowWithLocalEngines(t *testing.T) {
	requireIsolatedGuest(t)
	t.Run("mixed", func(t *testing.T) { exerciseProfiles(t, mixedProtocols) })
	t.Run("xray", func(t *testing.T) { exerciseProfiles(t, xrayProtocols) })
}

func exerciseProfiles(t *testing.T, protocols protocolSet) {
	s := newFake()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	profiles, closePeers, err := makeProfiles(ctx, `C:\test\traffic-check.exe`, protocols)
	if err != nil {
		t.Fatal(err)
	}
	defer closePeers()
	sessions := map[string]*engine.Session{}
	byAddress := map[string]*engine.Session{}
	for i, p := range profiles {
		parsed, err := profile.Parse(p.name, p.source)
		if err != nil {
			t.Fatal(err)
		}
		session, err := engine.Open(ctx, parsed)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		sessions[fmt.Sprint(i+1)] = session
		byAddress[p.dst.String()] = session
	}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		session := byAddress[address]
		if session == nil {
			return nil, errors.New("unexpected destination")
		}
		return session.Dial(ctx, network, address)
	}
	dialUpdate := func(ctx context.Context, id, token, host string) (net.Conn, error) {
		if !s.active[id] || s.tokens[id] != token {
			return nil, errors.New("stale route")
		}
		return sessions[id].DialUpdate(ctx, host)
	}
	checkWorkflow(t, ctx, s, profiles, dial, dialUpdate)
}

func checkWorkflow(t *testing.T, ctx context.Context, s *fakeService, profiles []ownedProfile, dial dialFunc, dialUpdate serviceDial) {
	t.Helper()
	if err := run(ctx, s.do, profiles, dial, dialUpdate); err != nil {
		t.Fatal(err)
	}
	if len(s.profiles) != 0 {
		t.Fatal("profiles left behind")
	}
	var starts, deletes int
	for _, r := range s.mutations {
		if r.Method == "start" {
			starts++
		}
		if r.Method == "delete" {
			deletes++
		}
	}
	if starts != 6 || deletes != 5 {
		t.Fatalf("starts=%d deletes=%d", starts, deletes)
	}
}

func TestCleanupLostSaveAndModifiedProfile(t *testing.T) {
	s := newFake()
	s.saveErr = errors.New("lost response")
	p := syntheticProfiles(t)
	err := run(t.Context(), s.do, p, nil, nil)
	if !errors.Is(err, s.saveErr) || len(s.profiles) != 0 || len(s.mutations) != 2 ||
		s.mutations[0].Method != "save" || s.mutations[1].Method != "delete" || s.mutations[1].ID != "1" {
		t.Fatal("lost save response was not cleaned up")
	}
	s.profiles["foreign"] = model.Profile{ID: "foreign", Name: p[0].name, Source: "modified"}
	if err := cleanup(s.do, p[:1]); err == nil {
		t.Fatal("modified profile accepted")
	}
	if _, ok := s.profiles["foreign"]; !ok {
		t.Fatal("modified profile deleted")
	}
}

func TestSafetyChecks(t *testing.T) {
	s := newFake()
	s.profiles["other"] = model.Profile{ID: "other", Name: "other"}
	if err := preflight(s.do); err == nil {
		t.Fatal("nonempty service accepted")
	}
	if allowed(netip.MustParseAddrPort("192.0.2.11:80")) || allowed(netip.MustParseAddrPort("127.0.0.1:46123")) {
		t.Fatal("unexpected SOCKS destination accepted")
	}
}
