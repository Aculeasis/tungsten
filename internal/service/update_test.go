package service

import (
	"context"
	"errors"
	"net"
	"testing"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/storage"
)

type updateTestEngine struct {
	dummyEngine
	host string
}

func (d *updateTestEngine) DialUpdate(_ context.Context, host string) (net.Conn, error) {
	d.host = host
	c, peer := net.Pipe()
	_ = peer.Close()
	return c, nil
}

func TestUpdateRouteSelection(t *testing.T) {
	a := &updateTestEngine{dummyEngine: dummyEngine{snap: engine.Snapshot{State: "connected"}}}
	b := &updateTestEngine{dummyEngine: dummyEngine{snap: engine.Snapshot{State: "ready"}}}
	m := &Manager{
		data: storage.Data{Selected: "b", Settings: model.Settings{MultiConnect: true},
			Profiles: []model.Profile{{ID: "a", Name: "A", Kind: "wg"}, {ID: "b", Name: "B", Kind: "socks5"}}},
		sessions: map[string]*active{
			"a": {source: model.Profile{ID: "a", Kind: "wg"}, transport: a, updateToken: "one"},
			"b": {source: model.Profile{ID: "b", Kind: "socks5"}, transport: b, updateToken: "two"},
		},
	}
	r, err := m.updateRoute("")
	if err != nil || r.ID != "b" || r.Name != "B" || r.Session != "two" {
		t.Fatalf("selected route: %+v %v", r, err)
	}
	r, err = m.updateRoute("a")
	if err != nil || r.ID != "a" {
		t.Fatalf("pinned route: %+v %v", r, err)
	}
	b.snap.State = "error"
	r, err = m.updateRoute("")
	if err != nil || r.ID != "a" {
		t.Fatalf("automatic fallback: %+v %v", r, err)
	}
	if _, err = m.updateRoute("b"); !errors.Is(err, errUpdateTunnel) {
		t.Fatal("pinned failure should not switch profiles")
	}
	a.snap.State = "starting"
	r, err = m.updateRoute("")
	if err != nil || !r.Waiting {
		t.Fatalf("starting route: %+v %v", r, err)
	}
	delete(m.sessions, "a")
	delete(m.sessions, "b")
	r, err = m.updateRoute("b")
	if err != nil || r != (model.UpdateRoute{Direct: true}) {
		t.Fatalf("no active sessions: %+v %v", r, err)
	}
}

func TestUpdateDialRequiresCurrentSessionAndAllowedHost(t *testing.T) {
	d := &updateTestEngine{dummyEngine: dummyEngine{snap: engine.Snapshot{State: "connected"}}}
	m := &Manager{sessions: map[string]*active{
		"a": {source: model.Profile{Kind: "wg"}, transport: d, updateToken: "current"},
	}}
	for _, req := range []model.Request{
		{ID: "a", Revision: "old", Name: "github.com"},
		{ID: "a", Revision: "current", Name: "example.com"},
		{ID: "a", Revision: "current", Name: "github.com:443"},
		{ID: "other", Revision: "current", Name: "github.com"},
	} {
		v, err := m.updateDial(req)
		if err == nil {
			_, err = v.(func(context.Context) (net.Conn, error))(t.Context())
		}
		if err == nil {
			t.Fatalf("accepted invalid request: %+v", req)
		}
	}
	v, err := m.updateDial(model.Request{ID: "a", Revision: "current", Name: "github.com"})
	if err != nil {
		t.Fatal(err)
	}
	dial := v.(func(context.Context) (net.Conn, error))
	m.op.Lock()
	if v, err := m.Call(model.Request{Method: "updateRoute"}, false); err != nil || v != (model.UpdateRoute{Busy: true}) {
		t.Fatal("manager contention confused with a connecting VPN", v, err)
	}
	m.view.Store(&published{live: []model.Summary{{ID: "a", Active: true, State: "starting"}}})
	if v, err := m.Call(model.Request{Method: "updateRoute"}, false); err != nil || v != (model.UpdateRoute{Waiting: true}) {
		t.Fatal("busy manager forgot the starting VPN", v, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := dial(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("busy manager ignored cancellation")
	}
	m.op.Unlock()
	c, err := dial(context.Background())
	if err != nil || d.host != "github.com" {
		t.Fatalf("dial failed: %v", err)
	}
	_ = c.Close()
	m.sessions["a"].updateToken = "new"
	if _, err := dial(t.Context()); !errors.Is(err, errUpdateTunnel) {
		t.Fatal("stale dial switched to a reconnected session")
	}
}
