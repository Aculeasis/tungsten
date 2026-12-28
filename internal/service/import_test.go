package service

import (
	"fmt"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/storage"
)

func TestImportReportsInvalidClipboardNameWithoutEchoingTheLink(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	req := model.Request{Method: "import", Files: []model.ImportFile{{Data: []byte("trojan://synthetic@192.0.2.1:443#Group%2FLab")}}}
	result := must(t, m, req).(model.ImportResult)
	if len(result.IDs) != 1 || len(result.Messages) != 1 || result.Messages[0].Code != "importRenamed" {
		t.Fatal("invalid clipboard name was silently replaced")
	}
	p := m.find(result.IDs[0])
	if p.Name != "Xray" || result.Messages[0].Label != model.ProfileLabel(p.Name, p.Kind) || result.Messages[0].Text != "" {
		t.Fatal("report should contain only the new profile label and a localized reason")
	}
}

func TestImportReplacementReportsOnlyFinalDocuments(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	first := "#@wt:Unknown = ignored\n" + profileReq(1).Profile.Source
	file := func(name, src string) model.ImportFile {
		return model.ImportFile{Name: name + ".yaml", Data: []byte(src)}
	}
	req := model.Request{Method: "import", Files: []model.ImportFile{
		file("Дом", first), file("Work", profileReq(2).Profile.Source), file("ДОМ", profileReq(3).Profile.Source),
	}}
	if c := must(t, m, req).(model.Conflict); len(c.Names) != 1 || len(m.data.Profiles) != 0 {
		t.Fatal("duplicate inside batch was missed or committed without confirmation")
	}
	req.Conflict = "replace"
	got := must(t, m, req).(model.ImportResult)
	stored, err := storage.Load(dir)
	if err != nil || len(stored.Profiles) != 2 || len(got.IDs) != 2 || got.IDs[0] != stored.Profiles[0].ID || got.IDs[1] != stored.Profiles[1].ID ||
		!strings.Contains(stored.Profiles[0].Source, "app3.exe") || len(got.Messages) != 1 || got.Messages[0].Code != "importReplaced" {
		t.Fatal("duplicate IDs or stale warnings in replacement report", err)
	}
}

func TestEditorDetectsReplacementWithSameID(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	created := must(t, m, profileReq(1)).(model.Profile)
	initial := must(t, m, model.Request{Method: "read", ID: created.ID}).(model.Profile)
	if initial.Revision == "" || initial.Revision != created.Revision || m.find(created.ID).Revision != "" {
		t.Fatal("document revision must only be attached to editor responses")
	}
	edited := initial
	edited.Source = strings.Replace(edited.Source, "app1.exe", "edited.exe", 1)
	preview := must(t, m, model.Request{Method: "preview", Mode: "text", Profile: edited}).(model.Profile)
	if preview.Revision != initial.Revision {
		t.Fatal("mode switch lost the original document revision")
	}
	replacement := profileReq(2).Profile.Source
	file := model.ImportFile{Name: initial.Name + ".yaml", Data: []byte(replacement)}
	loaded := must(t, m, model.Request{Method: "import", Files: []model.ImportFile{file}, Conflict: "replace"}).(model.ImportResult)
	if len(loaded.IDs) != 1 || loaded.IDs[0] != initial.ID {
		t.Fatal("import did not replace the target")
	}
	imported := m.find(initial.ID).Source
	if !strings.Contains(imported, "app2.exe") {
		t.Fatal("missing replacement rule")
	}
	save := model.Request{Method: "save", Mode: "form", Profile: preview}
	for _, revision := range []string{initial.Revision, ""} {
		save.Profile.Revision = revision
		if _, err := m.Call(save, false); err == nil || model.UserMessage(err).Code != "profileChanged" {
			t.Fatal("a stale editor could replace the imported document", err)
		}
	}
	stored, err := storage.Load(dir)
	if err != nil || len(stored.Profiles) != 1 || stored.Profiles[0].Source != imported {
		t.Fatal("replacement changed after rejected edit", err)
	}
	save.Profile = must(t, m, model.Request{Method: "read", ID: initial.ID}).(model.Profile)
	must(t, m, profileReq(3))
	save.Profile.Name = "Edited name"
	updated := must(t, m, save).(model.Profile)
	if updated.Revision == save.Profile.Revision || updated.Name != save.Profile.Name {
		t.Fatal("unrelated changes blocked a save or a rename reused the old revision")
	}
}

func TestRestoreCannotReplaceActiveStartupProfile(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	p := must(t, m, profileReq(1)).(model.Profile)
	backup := m.data
	backup.Settings.AutoProfiles = []string{p.ID}
	backup.Settings.Theme = "light"
	data, err := storage.Export(backup)
	if err != nil {
		t.Fatal(err)
	}
	m.sessions[p.ID] = &active{}
	defer delete(m.sessions, p.ID)
	req := model.Request{Method: "import", Files: []model.ImportFile{{Name: "backup.zip", Data: data}},
		Conflict: "replace", Restore: true}
	if _, err := m.importProfiles(req); err == nil || model.UserMessage(err).Code != "profileActive" {
		t.Fatalf("expected a running profile conflict for a valid backup, got %v", err)
	}
	stored, err := storage.Load(dir)
	if err != nil || len(stored.Settings.AutoProfiles) != 0 || stored.Settings.Theme == "light" {
		t.Fatal("commit after a blocked restore", err)
	}
}

func TestSettingsWriteBasedOnPreRestoreState(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	before := m.data.Settings
	before.Startup, before.ConnectOnLaunch = "restore", true
	must(t, m, model.Request{Method: "settings", Settings: before})
	backup := must(t, m, model.Request{Method: "exportAll"}).(model.ImportFile)
	must(t, m, model.Request{Method: "import", Files: []model.ImportFile{backup}, Conflict: "keep", Restore: true})

	// A stale poll may have finished while the import was still committing.
	edited := before
	edited.Notifications = false
	req := model.Request{Method: "settings", Settings: edited, SettingsBase: &before}
	if _, err := m.Call(req, false); err == nil || model.UserMessage(err).Code != "settingsChanged" {
		t.Fatal("stale preferences could overwrite a later restore", err)
	}
	stored, err := storage.Load(dir)
	if err != nil || stored.Settings.Startup != "off" || stored.Settings.ConnectOnLaunch || !stored.Settings.Notifications {
		t.Fatal("a rejected write changed the restored settings", err)
	}
	current := m.state(false).Settings
	req.Settings, req.SettingsBase = current, &current
	req.Settings.Notifications = false
	must(t, m, req)
	if m.data.Settings.Notifications || m.data.Settings.ConnectOnLaunch {
		t.Fatal("retry did not apply only the requested change")
	}
}

func TestImportReportBoundsAndPriority(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	var src strings.Builder
	for i := range 240 {
		fmt.Fprintf(&src, "#@wt:Unknown%d = ignored\n", i)
	}
	src.WriteString(profileReq(1).Profile.Source)
	got := must(t, m, model.Request{Method: "import", Files: []model.ImportFile{
		{Name: "Warnings.yaml", Data: []byte(src.String())},
		{Name: "Invalid.yaml", Data: []byte("not a profile")},
	}}).(model.ImportResult)
	if len(got.IDs) != 1 || len(got.Messages) != 200 || got.Omitted != 41 || got.Messages[0].Label != "№2" {
		t.Fatalf("report lost the import outcome (%d profiles, %d messages, %d omitted)", len(got.IDs), len(got.Messages), got.Omitted)
	}
	if msg := got.Messages[1]; msg.Code != "profileUnknownDirective" || len(msg.Args) != 1 || msg.Text != "" {
		t.Fatal("import warning lost its translation key or position")
	}
	var report importReport
	report.add(model.ImportMessage{Label: "a", Text: strings.Repeat("x", 256<<10)})
	report.add(model.ImportMessage{Label: "b", Code: "importSkipped"})
	if report.Omitted != 1 || len(report.Messages) != 1 || report.Messages[0].Label != "b" {
		t.Fatal("one oversized message should not hide subsequent outcomes")
	}
}

func TestImportLimitsBeforeParsing(t *testing.T) {
	for _, tc := range []struct {
		files []model.ImportFile
		code  string
	}{
		{make([]model.ImportFile, model.MaxProfilesPerImport+1), "importLimit"},
		{[]model.ImportFile{{Name: "too-big.yaml", Data: make([]byte, model.MaxProfileBytes+1)}}, "importLimit"},
		{[]model.ImportFile{{Name: "encoding.yaml", Data: []byte{0xff}}}, "importEncoding"},
	} {
		if _, _, err := expandFiles(tc.files); err == nil || model.UserMessage(err).Code != tc.code {
			t.Fatalf("expected %s, got %v", tc.code, err)
		}
	}
}

func TestCopyNumbersSharedStem(t *testing.T) {
	// Different full names can share a stem, including across case variants.
	names := indexNames(nil)
	for i := 1; i <= 110; i++ {
		base := strings.Repeat("Я", 117)
		if i%2 == 0 {
			base = strings.ToLower(base)
		}
		p := model.Profile{Name: fmt.Sprintf("%s%03d", base, i), Kind: "socks5"}
		q := p
		q.Name = names.copyName(p)
		suffix := fmt.Sprintf("(%d)", i)
		if want := string([]rune(base)[:model.MaxNameUnits-len(suffix)]) + suffix; q.Name != want {
			t.Fatalf("wrong suffix or stem at copy %d", i)
		}
		names.index[q.NameKey()] = i
	}
	short := model.Profile{Name: strings.Repeat("Я", 116), Kind: "socks5"}
	if names.copyName(short) != short.Name+"(1)" {
		t.Fatal("two-digit suffixes hid a free single-digit copy")
	}
}

func TestExportSuggestionPreservesStoredName(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	for name, want := range map[string]string{" Test": "Test.yaml", " CON": "Tungsten.yaml"} {
		req := profileReq(1)
		req.Profile.Name = name
		p := must(t, m, req).(model.Profile)
		file := must(t, m, model.Request{Method: "export", ID: p.ID}).(model.ImportFile)
		if file.Name != want || m.find(p.ID).Name != name || string(file.Data) != p.Source {
			t.Fatal("unsafe export suggestion or document changed")
		}
	}
}
