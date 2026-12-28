//go:build windows && amd64

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"tungsten/internal/model"
	"tungsten/internal/packet"
)

func TestTransportPlanEligibility(t *testing.T) {
	const dst = "192.0.2.2:51820"
	const native = "[Interface]\n[Peer]\nEndpoint = " + dst + "\n"
	for _, tt := range []struct {
		kind, endpoint, port string
		multi, peers, want   bool
	}{
		{"wg", dst, "", false, false, true},
		{"awg", dst, "0", false, false, true},
		{"awg", dst, "53000", false, false, false},
		{"wg", dst, "", true, false, false},
		{"wg", dst, "", false, true, false},
		{"wg", "vpn.example:51820", "", false, false, false},
		{"wg", "[2001:db8::1]:51820", "", false, false, false},
		{"wg", "127.0.0.1:51820", "", false, false, false},
		{"wg", "192.0.2.2:0", "", false, false, false},
		{"socks5", dst, "", false, false, false},
	} {
		var m Manager
		p := model.Profile{ID: "target", Native: native, Kind: tt.kind, Fields: map[string]string{
			"Endpoint": tt.endpoint, "ListenPort": tt.port,
		}}
		if tt.peers {
			p.Native += "[Peer]\nEndpoint = 192.0.2.3:51820\n"
		}
		m.data.Selected = p.ID
		m.data.Settings.MultiConnect = tt.multi
		m.data.Profiles = []model.Profile{
			{ID: "fixed", Kind: "wg", Fields: map[string]string{"ListenPort": " 53020 "}},
			p,
		}
		plan := m.transportPlan()
		if plan.Peer.IsValid() != tt.want || tt.want &&
			(plan.Peer != netip.MustParseAddrPort(dst) || !slices.Equal(plan.Avoid, []uint16{53020})) {
			t.Errorf("unexpected plan for %+v", tt)
		}
	}
}

func TestTransportCaptureOrderAndConcurrentEdit(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	must(t, m, profileReq(1)) // a different profile is initially selected
	const first, next = "192.0.2.2:51820", "192.0.2.3:51821"
	key := func(v byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{v}, 32)) }
	src := "[Interface]\nPrivateKey = " + key(1) + "\nAddress = 192.0.2.42/32\n" +
		"[Peer]\nPublicKey = " + key(2) + "\nEndpoint = " + first + "\nAllowedIPs = 0.0.0.0/0\n"
	wg := must(t, m, model.Request{Method: "save", Mode: "text", Profile: model.Profile{Name: "Test WG", Source: src}}).(model.Profile)
	guard := &dummyCapture{done: make(chan struct{})}
	captures := 0
	m.intercept = func(context.Context, string, packet.Decide) (capture, error) {
		captures++
		if m.data.Selected != wg.ID || m.transportPlan().Peer.String() != first {
			t.Error("capture opened before selecting the validated profile")
		}
		return guard, nil
	}
	open := m.open
	var endpoints []string
	entered, resume := make(chan struct{}), make(chan struct{})
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		if m.capture != guard {
			t.Error("transport opened before interception")
		}
		endpoints = append(endpoints, p.Fields["Endpoint"])
		if len(endpoints) == 1 {
			close(entered)
			<-resume
		}
		return open(ctx, p)
	}
	start, save := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := m.Call(model.Request{Method: "start", ID: wg.ID}, false)
		start <- err
	}()
	select {
	case err := <-start:
		t.Fatal("start finished before opening the transport", err)
	case <-entered:
	}
	if m.op.TryLock() {
		m.op.Unlock()
		t.Error("opening a transport outside the operation lock")
	}
	edit := wg
	edit.Source = strings.Replace(edit.Source, first, next, 1)
	go func() {
		_, err := m.Call(model.Request{Method: "save", Mode: "text", Profile: edit}, false)
		save <- err
	}()
	close(resume)
	if startErr, saveErr := <-start, <-save; startErr != nil || saveErr != nil {
		t.Fatal(startErr, saveErr)
	}
	// A timer retry uses the live source. Only explicit reconnect should
	// use the edited endpoint, still under the same capture.
	m.op.Lock()
	m.sessions[wg.ID].transport.(*dummyEngine).snap.State = "error"
	now := time.Now()
	m.tick(now)
	m.tick(now.Add(10 * time.Second))
	m.op.Unlock()
	saved := must(t, m, model.Request{Method: "read", ID: wg.ID}).(model.Profile)
	must(t, m, model.Request{Method: "save", Mode: "text", Profile: saved, Reconnect: true})
	if captures != 1 || !slices.Equal(endpoints, []string{first, first, next}) {
		t.Fatal("replaced active plan or used an edited endpoint too early", captures, endpoints)
	}
	must(t, m, model.Request{Method: "stop", ID: wg.ID})
	m.intercept = func(context.Context, string, packet.Decide) (capture, error) {
		return nil, errors.New("synthetic capture failure")
	}
	if _, err := m.Call(model.Request{Method: "start", ID: wg.ID}, false); err == nil || m.capture != nil || len(endpoints) != 3 {
		t.Fatal("started a transport after interception failed")
	}
}
