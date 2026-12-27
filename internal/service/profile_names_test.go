package service

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/profile"
	"tungsten/internal/storage"
)

func TestInvalidSOCKSPortCannotBeImportedSavedOrStarted(t *testing.T) {
	for _, kind := range []string{"socks5", "xray"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			m := testManager(t, dir, false)
			req := profileReq(1)
			src := strings.Replace(req.Profile.Source, "Kind = socks5", "Kind = "+kind, 1)
			req.Profile.Source = strings.Replace(src, "port: 1080", "port: 0", 1)
			for _, method := range []string{"preview", "save"} {
				req.Method = method
				if _, err := m.Call(req, false); err == nil {
					t.Fatalf("%s accepted a zero SOCKS port", method)
				}
			}
			file := model.ImportFile{Name: "Bad.yaml", Data: []byte(req.Profile.Source)}
			got := must(t, m, model.Request{Method: "import", Files: []model.ImportFile{file}}).(model.ImportResult)
			stored, err := storage.Load(dir)
			if err != nil || len(stored.Profiles) != 0 || len(m.data.Profiles) != 0 || len(got.IDs) != 0 || len(got.Messages) != 1 {
				t.Fatal("invalid import changed the store or hid its failure", err)
			}

			// A damaged document must remain accessible for repair.
			p, err := profile.Parse(req.Profile.Name, req.Profile.Source)
			if err != nil {
				t.Fatal(err)
			}
			p.ID = storage.NewID()
			stored.Profiles = []model.Profile{p}
			if err := storage.Save(dir, stored); err != nil {
				t.Fatal(err)
			}
			reopened := testManager(t, dir, false)
			must(t, reopened, model.Request{Method: "read", ID: p.ID})
			if _, err := reopened.Call(model.Request{Method: "start", ID: p.ID}, false); err == nil || reopened.capture != nil {
				t.Fatal("invalid stored port reached capture")
			}
		})
	}
}

func TestProfileNamesByKind(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	req := profileReq(1)
	req.Profile.Name = "Дом"
	socks := must(t, m, req).(model.Profile)
	req.Profile.Name = "дом"
	if _, err := m.Call(req, false); err == nil {
		t.Fatal("case-only collision within SOCKS5 accepted")
	}
	req.Profile.Source = strings.Replace(req.Profile.Source, "Kind = socks5", "Kind = xray", 1)
	xray := must(t, m, req).(model.Profile)
	must(t, m, model.Request{Method: "rename", ID: xray.ID, Name: "Дом"})
	req.Profile = must(t, m, model.Request{Method: "read", ID: xray.ID}).(model.Profile)
	req.Profile.Source = socks.Source
	if _, err := m.Call(req, false); err == nil || model.UserMessage(err).Code != "profileNameTaken" {
		t.Fatal("editing the kind introduced a name collision")
	}
	for _, id := range []string{socks.ID, xray.ID} {
		dup := must(t, m, model.Request{Method: "duplicate", ID: id}).(model.Profile)
		if dup.Name != "Дом(1)" {
			t.Fatal("copy suffix depends on other kinds")
		}
		if _, err := m.Call(model.Request{Method: "rename", ID: dup.ID, Name: "ДОМ"}, false); err == nil {
			t.Fatal("duplicate rename accepted")
		}
	}
	must(t, m, model.Request{Method: "select", ID: xray.ID})
	cfg := m.data.Settings
	cfg.Encryption = true
	cfg.AutoProfiles = []string{xray.ID, socks.ID}
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	loaded, err := storage.Load(dir)
	if err != nil || !loaded.Settings.Encryption || loaded.Selected != xray.ID || !slices.Equal(loaded.Settings.AutoProfiles, cfg.AutoProfiles) {
		t.Fatal("selection lost on reload", err)
	}
	archive := must(t, m, model.Request{Method: "exportAll"}).(model.ImportFile)
	other := testManager(t, t.TempDir(), true)
	must(t, other, model.Request{Method: "save", Mode: "text", Profile: model.Profile{Name: "Дом", Source: socks.Source}})
	restore := model.Request{Method: "import", Files: []model.ImportFile{archive}, Restore: true}
	conflicts := must(t, other, restore).(model.Conflict)
	if !slices.Equal(conflicts.Names, []string{"Дом · SOCKS5"}) {
		t.Fatal("wrong conflict scope")
	}
	restore.Conflict = "keep"
	result := must(t, other, restore).(model.ImportResult)
	if len(result.IDs) != 4 || !slices.Equal(other.data.Settings.AutoProfiles, []string{result.IDs[1], result.IDs[0]}) ||
		other.find(result.IDs[1]).Kind != "xray" || other.find(result.IDs[1]).Name != "Дом" ||
		other.find(result.IDs[0]).Kind != "socks5" || other.find(result.IDs[0]).Name != "Дом(1)" {
		t.Fatal("backup selection did not follow renamed imports")
	}
	restore.Conflict = "skip"
	again := must(t, m, restore).(model.ImportResult)
	if len(again.IDs) != 0 || !slices.Equal(m.data.Settings.AutoProfiles, cfg.AutoProfiles) {
		t.Fatal("skipping existing profiles lost startup selections")
	}
}

func TestRestoreRejectsUnreadableAutomaticProfileBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	current := must(t, m, profileReq(1)).(model.Profile)
	settings := m.data.Settings
	settings.AutoProfiles = []string{current.ID}
	must(t, m, model.Request{Method: "settings", Settings: settings})

	const damaged = "profiles/socks5/Damaged.yaml"
	backup := model.DefaultSettings()
	backup.Theme = "light"
	backup.AutoProfiles = []string{damaged}
	body, err := json.Marshal(map[string]any{"version": 1, "settings": backup})
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	for name, src := range map[string]string{
		"tungsten-settings.json":     string(body),
		"profiles/socks5/Valid.yaml": profileReq(2).Profile.Source,
		damaged:                      "not a profile",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(src)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	req := model.Request{Method: "import", Files: []model.ImportFile{{Name: "backup.zip", Data: data.Bytes()}}, Restore: true, Conflict: "keep"}
	if _, err := m.Call(req, false); err == nil || model.UserMessage(err).Code != "invalidArchiveProfiles" {
		t.Fatalf("incomplete restore accepted or misreported: %v", err)
	}
	stored, err := storage.Load(dir)
	if err != nil || len(stored.Profiles) != 1 || stored.Settings.Theme != settings.Theme ||
		!slices.Equal(stored.Settings.AutoProfiles, settings.AutoProfiles) || len(m.data.Profiles) != 1 {
		t.Fatal("invalid restore changed the working set")
	}
}

func TestImportReplaceOnlyMatchingKind(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	socks := profileReq(1).Profile.Source
	xray := strings.Replace(socks, "Kind = socks5", "Kind = xray", 1)
	req := model.Request{Method: "import", Files: []model.ImportFile{
		{Name: "Test.yaml", Data: []byte(socks)}, {Name: "Test.yaml", Data: []byte(xray)},
	}}
	ids := must(t, m, req).(model.ImportResult).IDs
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatal("cross-kind imports collided")
	}
	req.Conflict = "replace"
	req.Files = []model.ImportFile{{Name: "test.yaml", Data: []byte(strings.Replace(xray, "1080", "1081", 1))}}
	got := must(t, m, req).(model.ImportResult)
	if !slices.Equal(got.IDs, ids[1:]) || m.find(ids[0]).Fields["Port"] != "1080" || m.find(ids[1]).Fields["Port"] != "1081" {
		t.Fatal("replacement matched the wrong profile")
	}
}

func TestCopyNamesRespectWindowsLimit(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	req := profileReq(1)
	req.Profile.Name = strings.Repeat("🌐", 60)
	p := must(t, m, req).(model.Profile)
	copy := must(t, m, model.Request{Method: "duplicate", ID: p.ID}).(model.Profile)
	prefix := strings.Repeat("🌐", 58)
	if copy.Name != prefix+"(1)" {
		t.Fatal("duplicate split a character or lost the copy number")
	}
	file := model.ImportFile{Name: p.Name + ".yaml", Data: []byte(p.Source)}
	imports := []model.ImportFile{file, {Name: prefix + "(3).yaml", Data: file.Data}, file}
	got := must(t, m, model.Request{Method: "import", Files: imports, Conflict: "keep"}).(model.ImportResult)
	if len(got.IDs) != 3 || m.find(got.IDs[0]).Name != prefix+"(2)" || m.find(got.IDs[2]).Name != prefix+"(4)" {
		t.Fatal("keep both failed to skip occupied names in this import")
	}
}

func TestProfileProblemFollowsDocument(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	p := must(t, m, profileReq(1)).(model.Profile)
	m.failure(p.ID, model.Problem("captureStopped"))
	must(t, m, model.Request{Method: "duplicate", ID: p.ID})
	if m.state(false).Profiles[0].Problem == nil {
		t.Error("duplicating a profile cleared the original error")
	}
	m.failure(p.ID, model.Problem("captureStopped"))
	replacement := strings.Replace(p.Source, "1080", "1081", 1)
	file := model.ImportFile{Name: p.Name + ".yaml", Data: []byte(replacement)}
	must(t, m, model.Request{Method: "import", Conflict: "replace", Files: []model.ImportFile{file}})
	if m.find(p.ID).Fields["Port"] != "1081" || m.state(false).Profiles[0].Problem != nil {
		t.Error("the replacement retained the previous profile error")
	}
}

func TestImportedLinksThroughSaveAndExport(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	const base = "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?security=tls&"
	req := model.Request{Method: "import", Files: []model.ImportFile{
		{Data: []byte(base + "type=tcp&headerType=none#TCP")},
		{Data: []byte(base + "type=xhttp&path=%2Fa&mode=auto#XHTTP")},
	}}
	result := must(t, m, req).(model.ImportResult)
	if len(result.IDs) != 2 || len(result.Messages) != 0 {
		t.Fatal("link import failed or produced warnings")
	}
	for _, id := range result.IDs {
		p := must(t, m, model.Request{Method: "read", ID: id}).(model.Profile)
		p.Fields["Port"] = "8443"
		must(t, m, model.Request{Method: "save", Mode: "form", Profile: p})
	}
	loaded, err := storage.Load(dir)
	if err != nil || len(loaded.Profiles) != 2 {
		t.Fatal("links did not reload", err)
	}
	for i, p := range loaded.Profiles {
		file := must(t, m, model.Request{Method: "export", ID: p.ID}).(model.ImportFile)
		if p.Native == "" || p.Fields["Port"] != "8443" || len(p.Warnings) != 0 || p.Source != string(file.Data) ||
			strings.Contains(p.Source, "settings: {") || strings.Contains(p.Source, "#@wt:Unhandled") {
			t.Fatal("profile or export changed after save")
		}
		if i == 1 && (p.Fields["XHTTPMode"] != "auto" || p.Fields["Path"] != "/a" || !strings.Contains(p.Native, `"mode":"auto"`)) {
			t.Fatal("XHTTP settings lost")
		}
	}
}
