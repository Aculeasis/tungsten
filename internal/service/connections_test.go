package service

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
)

func TestSingleSwitchValidatesBeforeReplacing(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	if m.data.Settings.MultiConnect {
		t.Fatal("multiple connections must be opt-in")
	}
	first := must(t, m, profileReq(1)).(model.Profile)
	second := must(t, m, model.Request{Method: "duplicate", ID: first.ID}).(model.Profile)
	must(t, m, model.Request{Method: "select", ID: second.ID})
	if m.capture != nil || len(m.sessions) != 0 {
		t.Fatal("idle selection started a connection")
	}
	must(t, m, model.Request{Method: "start", ID: first.ID})
	live := m.sessions[first.ID].transport.(*dummyEngine)
	guard := m.capture.(*dummyCapture)
	if m.state(false).Selected != first.ID {
		t.Fatal("panel not following active profile")
	}
	invalid := must(t, m, profileReq(3)).(model.Profile)
	m.find(invalid.ID).Native = ""
	if _, err := m.Call(model.Request{Method: "select", ID: invalid.ID}, false); err == nil {
		t.Fatal("invalid replacement accepted")
	}
	if live.closed || m.state(false).Selected != first.ID || len(guard.stopped) != 0 || appRoute(m, "app1").Profile != first.ID {
		t.Fatal("failed validation disturbed the old connection")
	}
	open := m.open
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		if r := appRoute(m, "app1"); !r.Block || r.Profile != second.ID || len(m.sessions) != 1 || m.capture != guard || !live.closed {
			t.Fatal("gap in protection or old transport still running")
		}
		return open(ctx, p)
	}
	must(t, m, model.Request{Method: "select", ID: second.ID})
	if !slices.Equal(guard.stopped, []string{first.ID}) || m.state(false).Selected != second.ID ||
		!slices.Equal(m.data.Restore, []string{second.ID}) || m.sessions[first.ID] != nil || appRoute(m, "app1").Profile != second.ID {
		t.Fatal("switch did not replace previous connection")
	}
	m.open = open
	must(t, m, model.Request{Method: "start", ID: first.ID})
	if len(m.sessions) != 1 || m.sessions[first.ID] == nil || m.state(false).Selected != first.ID {
		t.Fatal("start bypassed single profile mode")
	}
}

func TestDisableMultiConnectKeepsOnlyExistingSessionSelected(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	single := m.data.Settings
	enableMultiConnect(t, m)
	a := must(t, m, profileReq(1)).(model.Profile)
	b := must(t, m, profileReq(2)).(model.Profile)
	for _, p := range []model.Profile{a, b} {
		must(t, m, model.Request{Method: "start", ID: p.ID})
	}
	req := model.Request{Method: "settings", Settings: single}
	if _, err := m.Call(req, false); err == nil || !m.data.Settings.MultiConnect || len(m.sessions) != 2 {
		t.Fatal("disabling multi-connect must not silently stop connections")
	}
	keep := m.sessions[b.ID]
	must(t, m, model.Request{Method: "stop", ID: a.ID})
	must(t, m, req)
	if m.data.Settings.MultiConnect || m.state(false).Selected != b.ID || m.sessions[b.ID] != keep {
		t.Fatal("remaining connection lost")
	}
}

func TestSingleStartupRespectsSavedGroup(t *testing.T) {
	for _, startup := range []string{"selected", "restore"} {
		t.Run(startup, func(t *testing.T) {
			m := testManager(t, t.TempDir(), false)
			a := must(t, m, profileReq(1)).(model.Profile)
			b := must(t, m, profileReq(2)).(model.Profile)
			cfg := m.data.Settings
			cfg.Startup = startup
			cfg.AutoProfiles = []string{b.ID, a.ID}
			must(t, m, model.Request{Method: "settings", Settings: cfg})
			m.data.Restore = slices.Clone(cfg.AutoProfiles)
			want := b.ID
			if startup == "restore" {
				want = a.ID
			}
			m.autoConnect()
			if m.state(false).Selected != want || len(m.sessions) != 1 || m.sessions[want] == nil || len(m.data.Settings.AutoProfiles) != 2 {
				t.Fatal("startup changed existing groups or connected the wrong profile")
			}
		})
	}
}

func TestInvalidAutoProfilesFailBeforeSaving(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	p := must(t, m, profileReq(1)).(model.Profile)
	for _, test := range []struct {
		ids  []string
		code string
	}{
		{[]string{p.ID, p.ID}, "invalidSettings"},
		{make([]string, model.MaxActive+1), "profileLimit"},
		{[]string{"missing"}, "profileMissing"},
	} {
		s := m.data.Settings
		s.AutoProfiles = test.ids
		_, err := m.Call(model.Request{Method: "settings", Settings: s}, false)
		if err == nil || model.UserMessage(err).Code != test.code || len(m.data.Settings.AutoProfiles) != 0 || m.recovery {
			t.Fatalf("wanted %s without modifying storage, got %v", test.code, err)
		}
	}
}

func savedPair(t *testing.T, m *Manager) []string {
	t.Helper()
	enableMultiConnect(t, m)
	a := must(t, m, profileReq(1)).(model.Profile)
	b := must(t, m, profileReq(2)).(model.Profile)
	d := m.data
	d.Settings.Startup = "restore"
	d.Restore = []string{a.ID, b.ID}
	if err := m.commitIndex(d); err != nil {
		t.Fatal(err)
	}
	return d.Restore
}

func TestPartialStartupKeepsRestoreList(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, false)
	ids := savedPair(t, m)
	backup := must(t, m, model.Request{Method: "duplicate", ID: ids[0]}).(model.Profile)
	linkProfiles(t, m, ids[0], backup.ID)
	// Simulate a preflight failure after the group has passed routing checks.
	m.find(ids[1]).Native = ""
	m.autoConnect()
	if len(m.sessions) != 1 || m.sessions[ids[0]] == nil || m.problems[ids[1]] == nil {
		t.Fatal("expected one live session and one failed preflight")
	}
	must(t, m, model.Request{Method: "stop", ID: backup.ID}) // stale request, no live session
	failSession(m, ids[0], time.Now())
	if m.sessions[backup.ID] == nil || !slices.Equal(m.data.Restore, ids) {
		t.Fatal("a no-op stop or automatic replacement truncated the restore group")
	}
	m.Close()
	next := testManager(t, dir, false)
	if !slices.Equal(next.data.Restore, ids) {
		t.Fatal("partial startup overwrote the last saved group")
	}
	next.autoConnect()
	if len(next.sessions) != 2 {
		t.Fatal("startup did not retry both profiles")
	}
}

func TestStopAllInterruptsStartupGroup(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	ids := savedPair(t, m)
	open := m.open
	entered := make(chan struct{})
	attempts := 0
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		attempts++
		if p.ID == ids[0] {
			close(entered)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
				return nil, context.DeadlineExceeded
			}
		}
		return open(ctx, p)
	}
	done := make(chan struct{})
	go func() { m.Run(); close(done) }()
	defer func() { m.Close(); <-done }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no automatic open attempt")
	}
	must(t, m, model.Request{Method: "stopAll"})
	if attempts != 1 || len(m.sessions) != 0 || m.capture != nil || len(m.data.Restore) != 0 {
		t.Fatalf("stop all left a session or started another profile (%d attempts)", attempts)
	}
	must(t, m, model.Request{Method: "start", ID: ids[1]})
	if attempts != 2 {
		t.Fatal("cancellation affected a later manual start")
	}
}

func TestStopDuringRetryCleanup(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	first := must(t, m, profileReq(1)).(model.Profile)
	other := must(t, m, profileReq(2)).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: first.ID})
	must(t, m, model.Request{Method: "start", ID: other.ID})
	live := m.sessions[other.ID].transport
	dying := m.sessions[first.ID]
	dying.transport.(*dummyEngine).snap.State = "error"
	now := time.Now()
	m.tick(now)

	// Stop arrives after the retry has begun but before its open is published.
	stopped := make(chan error, 1)
	dying.stopUp = func() {
		go func() {
			_, err := m.Call(model.Request{Method: "stop", ID: first.ID}, false)
			stopped <- err
		}()
		deadline := time.Now().Add(2 * time.Second)
		for !m.stopping(first.ID) {
			if time.Now().After(deadline) {
				t.Error("stop did not signal the retry")
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	open := m.open
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		t.Error("opened a transport after stop was queued")
		return open(ctx, p)
	}
	m.op.Lock()
	m.tick(now.Add(10 * time.Second))
	m.op.Unlock()
	select {
	case err := <-stopped:
		if err != nil || m.sessions[first.ID] != nil || m.sessions[other.ID].transport != live || m.stopping(first.ID) {
			t.Fatal("stop left a stale retry or affected another session", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not complete")
	}
	m.open = open
	must(t, m, model.Request{Method: "start", ID: first.ID})
}

type lookupEngine struct {
	dummyEngine
	requests  chan context.Context
	responses chan engine.ExternalIPResult
	providers chan engine.IPProvider
}

func (e *lookupEngine) LookupExternalIP(ctx context.Context, provider engine.IPProvider) engine.ExternalIPResult {
	if e.providers != nil {
		e.providers <- provider
	}
	e.requests <- ctx
	select {
	case <-ctx.Done():
		return engine.ExternalIPResult{ExternalIP: model.ExternalIP{Address: "203.0.113.99"}}
	case info := <-e.responses:
		return info
	}
}

func TestExternalIPRetriesUntilSuccess(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	p := must(t, m, profileReq(1)).(model.Profile)
	e := &lookupEngine{
		dummyEngine: dummyEngine{snap: engine.Snapshot{State: "connected"}},
		requests:    make(chan context.Context, 10), responses: make(chan engine.ExternalIPResult, 1),
		providers: make(chan engine.IPProvider, 1),
	}
	m.open = func(context.Context, model.Profile) (runtime, error) { return e, nil }
	must(t, m, model.Request{Method: "start", ID: p.ID})
	a := m.sessions[p.ID]
	must(t, m, model.Request{Method: "state", PanelVisible: true})
	now := m.panelOpened
	if now.IsZero() {
		t.Fatal("visible panel not detected")
	}
	check := func(provider engine.IPProvider, reply engine.ExternalIPResult) {
		t.Helper()
		m.tick(now)
		select {
		case got := <-e.providers:
			if got != provider {
				t.Fatalf("provider %v, want %v", got, provider)
			}
		case <-time.After(time.Second):
			t.Fatal("missing lookup")
		}
		ctx := <-e.requests
		pending := a.lookup.result
		m.tick(now)
		if pending == nil || pending != a.lookup.result {
			t.Fatal("overlapping lookup")
		}
		e.responses <- reply
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("stalled lookup")
		}
		m.tick(now)
		if a.lookup.result != nil {
			t.Fatal("result not consumed")
		}
	}
	idle := func() {
		t.Helper()
		m.tick(now)
		if a.lookup.result != nil {
			t.Fatal("unexpected IP request")
		}
	}
	failure := engine.ExternalIPResult{Failure: "HTTP 503"}
	check(engine.FreeIPAPI, failure)
	failed := m.state(true)
	for i, delay := range []time.Duration{5 * time.Second, time.Minute, 5 * time.Minute, 5 * time.Minute} {
		for second := time.Second; second < delay; second += time.Second {
			now = now.Add(time.Second)
			m.notePanel(now)
			idle()
		}
		now = now.Add(time.Second)
		m.notePanel(now)
		check([]engine.IPProvider{engine.IPify, engine.FreeIPAPI}[i%2], failure)
	}
	if st := m.state(true); st.Revision != failed.Revision || len(st.Logs) != len(failed.Logs)+1 {
		t.Fatal("identical failures changed the revision or repeated warnings for a provider")
	}
	// No more panel polls. Tray polls alone must not trigger early retries.
	now = now.Add(time.Hour - time.Second)
	must(t, m, model.Request{Method: "state"})
	idle()
	now = now.Add(time.Second)
	check(engine.IPify, failure)
	now = now.Add(10 * time.Second)
	idle()
	m.notePanel(now)
	check(engine.FreeIPAPI, engine.ExternalIPResult{ExternalIP: model.ExternalIP{Address: "203.0.113.8"}})
	now = now.Add(2 * time.Hour)
	idle()
	m.notePanel(now)
	idle()
	if got := m.state(false); got.Revision == failed.Revision || got.Profiles[0].ExternalIP.Address != "203.0.113.8" || failed.Profiles[0].ExternalIP.Address != "" {
		t.Fatal("success not published or old snapshot mutated")
	}
}

func TestExternalIPImmediateOnConfirmationAndRecovery(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	p := must(t, m, profileReq(1)).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	a := m.sessions[p.ID]
	e := a.transport.(*dummyEngine)
	for i := range 2 {
		e.snap.State = "connected"
		m.tick(a.last.Add(time.Second))
		if a.lookup.result == nil {
			t.Fatalf("no lookup on confirmation %d", i)
		}
		e.snap.State = "ready"
		m.tick(a.last.Add(time.Second))
		if a.lookup.result != nil {
			t.Fatal("pending result after loss")
		}
	}
}

func TestExternalIPTimeoutFallbackAndLocation(t *testing.T) {
	const ip = "203.0.113.8"
	for _, tc := range []struct {
		name    string
		reply   engine.ExternalIPResult
		country string
	}{
		{"same exit", engine.ExternalIPResult{ExternalIP: model.ExternalIP{Address: ip, Country: "NL", City: "Amsterdam"}}, "NL"},
		{"different exit", engine.ExternalIPResult{ExternalIP: model.ExternalIP{Address: "203.0.113.9", Country: "DE"}}, ""},
		{"timeout", engine.ExternalIPResult{Failure: "timeout"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testManager(t, t.TempDir(), false)
			p := must(t, m, profileReq(1)).(model.Profile)
			e := &lookupEngine{
				dummyEngine: dummyEngine{snap: engine.Snapshot{State: "connected"}},
				requests:    make(chan context.Context, 4), responses: make(chan engine.ExternalIPResult, 1),
				providers: make(chan engine.IPProvider, 4),
			}
			m.open = func(context.Context, model.Profile) (runtime, error) { return e, nil }
			next := func(want engine.IPProvider) context.Context {
				t.Helper()
				select {
				case ctx := <-e.requests:
					if got := <-e.providers; got != want {
						t.Fatalf("got %v, want %v", got, want)
					}
					return ctx
				case <-time.After(time.Second):
					t.Fatalf("missing %v", want)
					return nil
				}
			}
			finish := func(ctx context.Context, reply engine.ExternalIPResult) {
				t.Helper()
				e.responses <- reply
				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
					t.Fatal("lookup stalled")
				}
			}
			must(t, m, model.Request{Method: "start", ID: p.ID})
			next(engine.FreeIPAPI)
			e.responses <- engine.ExternalIPResult{Failure: "timeout"}
			// No tick or visible panel is needed to start the fallback.
			ctx := next(engine.IPify)
			now := time.Now()
			m.tick(now)
			if m.state(false).Profiles[0].ExternalIP != nil {
				t.Fatal("reported unavailable during fallback")
			}
			finish(ctx, engine.ExternalIPResult{ExternalIP: model.ExternalIP{Address: ip}})
			m.tick(now)
			st := m.state(true)
			previous := st.Profiles[0].ExternalIP
			if previous == nil || previous.Address != ip {
				t.Fatal("missing ipify address")
			}
			logs := st.Logs
			if len(logs) < 2 || logs[len(logs)-2].Level != "warning" || !strings.HasPrefix(logs[len(logs)-2].Message, "FreeIPAPI lookup failed: timeout (") ||
				!strings.HasPrefix(logs[len(logs)-1].Message, "ipify lookup succeeded (") || !strings.HasSuffix(logs[len(logs)-1].Message, " ms)") {
				t.Fatal("missing provider, status or duration")
			}
			now = now.Add(5 * time.Minute)
			m.tick(now.Add(-time.Millisecond))
			if m.sessions[p.ID].lookup.result != nil {
				t.Fatal("early location request")
			}
			m.tick(now)
			finish(next(engine.FreeIPAPI), tc.reply)
			m.tick(now)
			m.tick(now.Add(2 * time.Hour))
			got := m.state(false).Profiles[0].ExternalIP
			if got == nil || got.Address != ip || got.Country != tc.country || previous.Country != "" || len(e.requests) != 0 || m.sessions[p.ID].lookup.result != nil {
				t.Fatal("wrong location, mutated snapshot or repeated location request")
			}
		})
	}
}

func TestExternalIPProviderCooldown(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	now := time.Now()
	a := &active{transport: &dummyEngine{}, state: engine.Snapshot{State: "connected"}}
	defer a.clearExternalIP()
	for _, provider := range []engine.IPProvider{engine.FreeIPAPI, engine.IPify} {
		result := make(chan ipAttempt, 1)
		result <- ipAttempt{ExternalIPResult: engine.ExternalIPResult{Failure: "HTTP 429", RetryAfter: time.Hour}}
		a.lookup.provider, a.lookup.result = provider, result
		m.updateExternalIP(a, now)
		now = now.Add(time.Minute)
	}
	m.notePanel(now)
	m.updateExternalIP(a, now)
	if a.lookup.result != nil {
		t.Fatal("reopening bypassed cooldown")
	}
	now = now.Add(58 * time.Minute)
	m.notePanel(now)
	m.updateExternalIP(a, now)
	if a.lookup.result == nil || a.lookup.provider != engine.FreeIPAPI {
		t.Fatal("available provider not used")
	}
}

func TestExternalIPFollowsLiveSessionAndPrivacy(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	p := must(t, m, profileReq(1)).(model.Profile)
	e := &lookupEngine{dummyEngine: dummyEngine{snap: engine.Snapshot{State: "ready"}}, requests: make(chan context.Context, 4), responses: make(chan engine.ExternalIPResult, 1)}
	m.open = func(context.Context, model.Profile) (runtime, error) { return e, nil }
	must(t, m, model.Request{Method: "start", ID: p.ID})
	now := time.Now()
	tick := func() { m.tick(now) }
	tick()
	a := m.sessions[p.ID]
	if a.lookup.result != nil {
		t.Fatal("lookup before first user traffic")
	}
	e.snap.State = "connected"
	hidden := func(v bool) {
		cfg := m.data.Settings
		cfg.HideExternalIP = v
		must(t, m, model.Request{Method: "settings", Settings: cfg})
	}
	hidden(true)
	tick()
	if a.lookup.result != nil {
		t.Fatal("hidden setting allowed lookup")
	}
	next := func() context.Context {
		select {
		case c := <-e.requests:
			return c
		case <-time.After(time.Second):
			t.Fatal("no lookup")
			return nil
		}
	}
	hidden(false)
	tick()
	first := next()
	abandoned := a.lookup.result
	hidden(true)
	select {
	case <-abandoned:
		if first.Err() == nil {
			t.Fatal("request was not canceled")
		}
	case <-time.After(time.Second):
		t.Fatal("lookup still running after hide")
	}
	hidden(false)
	tick()
	next()
	st := m.state(false)
	if st.Profiles[0].ExternalIP != nil {
		t.Fatal("late result after re-enabling lookup")
	}
	want := model.ExternalIP{Address: "203.0.113.42", Country: "NL", City: "Amsterdam"}
	e.responses <- engine.ExternalIPResult{ExternalIP: want}
	deadline := time.Now().Add(time.Second)
	for a.sum.ExternalIP == nil && time.Now().Before(deadline) {
		tick()
		time.Sleep(time.Millisecond)
	}
	got := m.state(false)
	if got.Revision == st.Revision || got.Profiles[0].ExternalIP == nil || *got.Profiles[0].ExternalIP != want || st.Profiles[0].ExternalIP != nil {
		t.Fatal("missing IP, stale revision, or mutated old snapshot")
	}
	for range 5 {
		tick()
	}
	if a.lookup.result != nil || len(e.requests) > 0 {
		t.Fatal("duplicate lookup")
	}
	hidden(true)
	if m.state(false).Profiles[0].ExternalIP != nil {
		t.Fatal("IP retained after hiding")
	}
	hidden(false)
	tick()
	next()
	e.responses <- engine.ExternalIPResult{Failure: "HTTP 429"}
	deadline = time.Now().Add(time.Second)
	for a.sum.ExternalIP == nil && time.Now().Before(deadline) {
		tick()
		time.Sleep(time.Millisecond)
	}
	tick()
	logs := m.state(true).Logs
	if a.sum.ExternalIP == nil || a.sum.ExternalIP.Address != "" || a.lookup.result != nil || len(logs) == 0 || logs[len(logs)-1].ProfileID != p.ID || logs[len(logs)-1].Level != "warning" || !strings.HasPrefix(logs[len(logs)-1].Message, "FreeIPAPI lookup failed: HTTP 429 (") {
		t.Fatal("lookup failure not exposed or repeated")
	}
	hidden(true)
	hidden(false)
	tick()
	pending := next()
	must(t, m, model.Request{Method: "stop", ID: p.ID})
	if pending.Err() == nil || m.state(false).Profiles[0].ExternalIP != nil {
		t.Fatal("lookup leaked after stop")
	}
}
