package service

import (
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/profile"
	"tungsten/internal/storage"
)

func TestFallbackEditorAndDeletion(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	a := must(t, m, profileReq(1)).(model.Profile)
	if a.FallbackID != "" {
		t.Fatal("new profile has an implicit fallback")
	}
	create := profileReq(2)
	create.Profile.FallbackID = a.ID
	b := must(t, m, create).(model.Profile)
	for _, mode := range []string{"form", "text"} {
		b = must(t, m, model.Request{Method: "preview", Mode: mode, Profile: b}).(model.Profile)
		if b.FallbackID != a.ID || strings.Contains(b.Source, a.ID) {
			t.Fatal("preview dropped the link or wrote a local ID to the source")
		}
	}
	b.Fields["Port"] = "1081"
	b = must(t, m, model.Request{Method: "save", Mode: "form", Profile: b}).(model.Profile)
	file := must(t, m, model.Request{Method: "export", ID: b.ID}).(model.ImportFile)
	if b.FallbackID != a.ID || string(file.Data) != b.Source || strings.Contains(b.Source, a.ID) {
		t.Fatal("form save lost the link or exported a local ID")
	}
	stale := a
	a.FallbackID = b.ID
	a = must(t, m, model.Request{Method: "save", Mode: "text", Profile: a}).(model.Profile)
	if a.Revision == stale.Revision || a.Source != stale.Source {
		t.Fatal("metadata edit must change the revision without changing source")
	}
	if _, err := m.Call(model.Request{Method: "save", Mode: "text", Profile: stale}, false); err == nil ||
		model.UserMessage(err).Code != "profileChanged" {
		t.Fatal("stale edit could undo a fallback assignment")
	}
	must(t, m, model.Request{Method: "rename", ID: a.ID, Name: "Renamed"})
	dup := must(t, m, model.Request{Method: "duplicate", ID: b.ID}).(model.Profile)
	stored, err := storage.Load(dir)
	if err != nil || len(stored.Profiles) != 3 || stored.Profiles[0].FallbackID != b.ID ||
		stored.Profiles[1].FallbackID != a.ID || stored.Profiles[2].FallbackID != a.ID || dup.FallbackID != a.ID {
		t.Fatal("rename or duplication broke fallback links", err)
	}
	must(t, m, model.Request{Method: "delete", ID: a.ID})
	stored, err = storage.Load(dir)
	if err != nil || len(stored.Profiles) != 2 || stored.Profiles[0].FallbackID != "" || stored.Profiles[1].FallbackID != "" {
		t.Fatal("deletion left an invalid fallback reference", err)
	}
	if _, err := m.Call(model.Request{Method: "save", Mode: "form", Profile: b}, false); err == nil ||
		model.UserMessage(err).Code != "profileChanged" {
		t.Fatal("deleting a fallback did not invalidate its referencing editor")
	}
}

func TestFallbackOnlyPreservesLegacySourceAndSession(t *testing.T) {
	dir := t.TempDir()
	src := profileReq(1).Profile.Source
	src += "#" + strings.Repeat("x", model.MaxProfileBytes-len(src)-2) + "\n"
	p, err := profile.Parse("Legacy", src)
	if err != nil {
		t.Fatal(err)
	}
	p.ID = storage.NewID()
	if err = storage.Save(dir, storage.Data{Profiles: []model.Profile{p}, Settings: model.DefaultSettings()}); err != nil {
		t.Fatal(err)
	}
	m := testManager(t, dir, false)
	target := must(t, m, profileReq(2)).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	live := m.sessions[p.ID].transport
	linkProfiles(t, m, p.ID, target.ID)
	saved, err := storage.Load(dir)
	if err != nil || saved.Profiles[0].Source != src || saved.Profiles[0].FallbackID != target.ID ||
		m.sessions[p.ID].transport != live || m.state(false).Profiles[0].Changed {
		t.Fatal("index edit altered the original document or reopened the transport", err)
	}
}

func TestFallbackEditorRejectsInvalidTargets(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	p := must(t, m, profileReq(1)).(model.Profile)
	for _, id := range []string{p.ID, storage.NewID()} {
		p.FallbackID = id
		if _, err := m.Call(model.Request{Method: "save", Mode: "form", Profile: p}, false); err == nil ||
			model.UserMessage(err).Code != "invalidFallback" || m.find(p.ID).FallbackID != "" {
			t.Fatal("invalid fallback saved or misreported", err)
		}
	}
}

func TestFallbackBackupRemapsByKindAndConflictMode(t *testing.T) {
	src := testManager(t, t.TempDir(), true)
	a := must(t, src, profileReq(1)).(model.Profile)
	xray := profileReq(1)
	xray.Profile.Source = strings.Replace(xray.Profile.Source, "Kind = socks5", "Kind = xray", 1)
	xray.Profile.FallbackID = a.ID
	b := must(t, src, xray).(model.Profile)
	a.FallbackID = b.ID
	must(t, src, model.Request{Method: "save", Mode: "text", Profile: a})
	zip := must(t, src, model.Request{Method: "exportAll"}).(model.ImportFile)
	for _, mode := range []string{"keep", "replace", "skip"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			m := testManager(t, dir, true)
			other := must(t, m, profileReq(3)).(model.Profile)
			local := xray
			local.Profile.FallbackID = other.ID
			existing := must(t, m, local).(model.Profile)
			req := model.Request{Method: "import", Files: []model.ImportFile{zip}, Conflict: mode, Restore: mode == "replace"}
			result := must(t, m, req).(model.ImportResult)
			stored, err := storage.Load(dir)
			if err != nil || len(result.IDs) == 0 || result.Restored != req.Restore {
				t.Fatal("backup import failed", err)
			}
			from, to := result.IDs[0], existing.ID
			if mode == "keep" {
				if len(result.IDs) != 2 || result.IDs[1] == existing.ID {
					t.Fatal("missing copy of the backup target")
				}
				to = result.IDs[1]
			}
			i, j := indexOf(stored, from), indexOf(stored, to)
			if i < 0 || j < 0 || from == a.ID || to == b.ID || stored.Profiles[i].FallbackID != to {
				t.Fatal("import used an old ID or linked to the wrong profile kind")
			}
			if mode != "skip" && stored.Profiles[j].FallbackID != from {
				t.Fatal("reverse link lost")
			}
			if mode != "replace" && m.find(existing.ID).FallbackID != other.ID {
				t.Fatal("import rewrote a profile that was not replaced")
			}
		})
	}
}

func TestBackupDoesNotLinkToStandaloneReplacement(t *testing.T) {
	src := testManager(t, t.TempDir(), true)
	to := must(t, src, profileReq(1)).(model.Profile)
	create := profileReq(2)
	create.Profile.FallbackID = to.ID
	must(t, src, create)
	zip := must(t, src, model.Request{Method: "exportAll"}).(model.ImportFile)
	file := model.ImportFile{Name: to.Name + ".yaml", Data: []byte(profileReq(3).Profile.Source)}
	m := testManager(t, t.TempDir(), true)
	skip := model.Request{Method: "import", Files: []model.ImportFile{file, zip}, Conflict: "skip"}
	if _, err := m.Call(skip, false); err == nil || model.UserMessage(err).Code != "archiveFallback" || len(m.data.Profiles) != 0 {
		t.Fatal("import linked to a standalone file earlier in the batch", err)
	}
	req := model.Request{Method: "import", Files: []model.ImportFile{zip, file}, Conflict: "replace"}
	if _, err := m.Call(req, false); err == nil || model.UserMessage(err).Code != "archiveFallback" || len(m.data.Profiles) != 0 {
		t.Fatal("import linked to a different document under the same name", err)
	}
	req.Files[1].Name = create.Profile.Name + ".yaml"
	result := must(t, m, req).(model.ImportResult)
	if len(result.IDs) != 2 || m.find(result.IDs[1]).FallbackID != "" {
		t.Fatal("standalone replacement inherited the backup's fallback")
	}
}
