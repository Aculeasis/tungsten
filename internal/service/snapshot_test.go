package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"tungsten/internal/model"
)

func TestJournalUsesEnglishWithRussianSettings(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	cfg := m.data.Settings
	cfg.Language = "ru"
	cfg.HideExternalIP = true
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	p := must(t, m, profileReq(1)).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	a := m.sessions[p.ID]
	dummy := a.transport.(*dummyEngine)
	dummy.snap.State = "connected"
	m.tick(a.last.Add(time.Second))
	dummy.snap.State = "error"
	dummy.snap.Problem = model.Problem("serverUnreachable")
	m.tick(a.last.Add(time.Second))
	if got := m.state(false).Profiles[0]; got.Problem == nil || got.Problem.Code != "serverUnreachable" || got.Error != "" {
		t.Fatal("live profile error must reach the client as a code")
	}
	revision := m.state(false).Revision
	dummy.snap.Problem = model.Problem("serverUnreachable")
	m.tick(a.last.Add(time.Second))
	if m.state(false).Revision != revision {
		t.Fatal("repeated error forced a full snapshot")
	}
	m.tick(a.next.Add(time.Second))
	must(t, m, model.Request{Method: "stop", ID: p.ID})
	var got []string
	for _, entry := range m.state(true).Logs {
		if entry.ProfileID != p.ID {
			t.Fatal("missing profile reference")
		}
		got = append(got, entry.Message)
	}
	want := []string{"Profile enabled", "Connection confirmed", "Profile server unreachable",
		"Reconnecting", "Profile disabled"}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected journal: %q", got)
	}
}

func TestWarningThreshold(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	cfg := m.data.Settings
	cfg.LogLevel = "warning"
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	for _, level := range []string{"debug", "info", "warning", "error"} {
		m.log(level, "synthetic")
	}
	logs := m.state(true).Logs
	if len(logs) != 2 || logs[0].Level != "warning" || logs[1].Level != "error" {
		t.Fatal("incorrect warning threshold")
	}
}

func TestStateUpdatesAndRevision(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	p1 := must(t, m, profileReq(1)).(model.Profile)
	p2 := must(t, m, profileReq(2)).(model.Profile)
	original := m.state(false)
	if original.Revision == "" {
		t.Fatal("missing snapshot revision")
	}
	before := must(t, m, model.Request{Method: "state", Revision: original.Revision}).(model.Updates)
	if before.Updates == nil || len(before.Updates) != 0 {
		t.Fatal("no active profiles should return an empty array")
	}
	must(t, m, model.Request{Method: "start", ID: p2.ID})
	full := must(t, m, model.Request{Method: "state", Revision: original.Revision}).(model.State)
	if full.Revision == original.Revision || len(full.Profiles) != 2 {
		t.Fatal("opening did not invalidate the base")
	}
	a := m.sessions[p2.ID]
	dummy := a.transport.(*dummyEngine)
	dummy.snap.Tx = 25
	now := a.last.Add(time.Second)
	m.tick(now)
	req := model.Request{Method: "state", Revision: full.Revision}
	delta := must(t, m, req).(model.Updates)
	if len(delta.Updates) != 1 || delta.Updates[0].ID != p2.ID || delta.Updates[0].TxRate != 25 || len(delta.Logs) > 0 {
		t.Fatal("incorrect delta", delta)
	}
	dummy.snap.Tx = 30
	m.tick(now.Add(time.Second))
	latest := m.state(false)
	if delta.Updates[0].Tx != 25 || full.Profiles[1].Tx != 0 || latest.Profiles[1].Tx != 30 || latest.Profiles[0].ID != p1.ID || latest.Profiles[0].Tx != 0 {
		t.Fatal("old state was modified or active index was lost")
	}
	dummy.snap.State = "connected"
	m.tick(now.Add(2 * time.Second))
	connected := must(t, m, req).(model.State)
	if connected.Profiles[1].State != "connected" || connected.Revision == req.Revision {
		t.Fatal("status changed without a full refresh")
	}
	req.Revision = connected.Revision
	m.log("info", "synthetic")
	req.Logs = true
	logs := must(t, m, req).(model.Updates)
	if len(logs.Logs) == 0 || logs.Logs[len(logs.Logs)-1].Message != "synthetic" {
		t.Fatal("logs missing from compact reply")
	}
	req.LogRevision = logs.LogRevision
	if next := must(t, m, req).(model.Updates); next.LogRevision == 0 || next.LogRevision != logs.LogRevision || next.Logs != nil {
		t.Fatal("an unchanged journal must not be sent twice")
	}
	must(t, m, model.Request{Method: "clearLogs"})
	if next := must(t, m, req).(model.Updates); next.LogRevision == logs.LogRevision || len(next.Logs) != 0 {
		t.Fatal("clearing must invalidate the journal even when no entries remain")
	}
	req.Logs = false
	target := p2.ID
	if target == connected.Selected {
		target = p1.ID
	}
	must(t, m, model.Request{Method: "select", ID: target})
	selected := must(t, m, req).(model.State)
	if selected.Selected != target || selected.Revision == req.Revision || selected.Profiles[1].Tx != 30 {
		t.Fatal("selection lost telemetry")
	}
	req.Revision = selected.Revision
	must(t, m, model.Request{Method: "stop", ID: p2.ID})
	if s := must(t, m, req).(model.State); s.Profiles[1].Active || s.Profiles[1].Link.RTT != nil {
		t.Fatal("stale live state")
	}
}

func TestJournalRevisionWithRingBuffer(t *testing.T) {
	var journal logBuffer
	for i := range 5001 {
		journal.append("", "info", fmt.Sprint(i))
	}
	tail, rev := journal.snapshot(2, 0)
	if len(tail) != 2 || tail[0].Message != "4999" || tail[1].Message != "5000" {
		t.Fatal("incorrect order after wrapping")
	}
	if n := testing.AllocsPerRun(1000, func() {
		if entries, current := journal.snapshot(2, rev); entries != nil || current != rev {
			t.Fatal("copied an unchanged journal")
		}
	}); n != 0 {
		t.Fatalf("idle log updates allocated %v", n)
	}
	journal.append("", "info", "latest")
	next, current := journal.snapshot(2, rev)
	if rev == current || len(next) != 2 || next[1].Message != "latest" || tail[1].Message != "5000" {
		t.Fatal("failed to publish the next journal revision")
	}
}

func BenchmarkJournalReply(b *testing.B) {
	m := new(Manager)
	st := model.State{Revision: "example", Settings: model.DefaultSettings()}
	st.Settings.LogLimit = 5000
	m.view.Store(&published{base: st, live: []model.Summary{}})
	for range st.Settings.LogLimit {
		m.journal.append("", "info", "synthetic log entry")
	}
	_, current := m.journal.snapshot(st.Settings.LogLimit, 0)
	for _, c := range []struct {
		name     string
		revision uint64
	}{{"full", 0}, {"unchanged", current}} {
		b.Run(c.name, func(b *testing.B) {
			var data []byte
			var err error
			b.ReportAllocs()
			for b.Loop() {
				data, err = json.Marshal(m.snapshot(st.Revision, true, c.revision))
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(data)), "bytes/reply")
		})
	}
}

// Include marshaling to quantify the cost of forwarding the server reply
// to the UI. No disk, sockets, real profiles or system routes are involved.
func BenchmarkSnapshotReply(b *testing.B) {
	st := model.State{Revision: "example", Selected: "demo", Settings: model.DefaultSettings(), Online: true}
	for i := range 4096 {
		st.Settings.Rules.Nets = append(st.Settings.Rules.Nets, fmt.Sprintf("10.%d.%d.0/24", i/256, i%256))
	}
	for i := range 100 {
		st.Profiles = append(st.Profiles, model.Summary{ID: fmt.Sprint(i), Name: fmt.Sprintf("Profile %d", i), Kind: "socks5", State: "off"})
	}
	for i := range 5 {
		st.Profiles[i].Active = true
		st.Profiles[i].State = "connected"
	}
	m := new(Manager)
	m.view.Store(&published{base: st, live: st.Profiles[:5], positions: []int{0, 1, 2, 3, 4}})
	for _, c := range []struct{ name, revision string }{{"full", ""}, {"updates", "example"}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			var data []byte
			var err error
			for b.Loop() {
				data, err = json.Marshal(m.snapshot(c.revision, false, 0))
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(data)), "bytes/reply")
		})
	}
}
