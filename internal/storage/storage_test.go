package storage

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/profile"
)

func sample(t *testing.T, name string) model.Profile {
	t.Helper()
	p, err := profile.Parse(name, "outbounds:\n  - protocol: socks\n    settings:\n      address: proxy.example\n      port: 1080\n      user: example\n      pass: synthetic-secret\n#@wt:PreUp = echo synthetic-command\n")
	if err != nil {
		t.Fatal(err)
	}
	p.ID = NewID()
	return p
}

func payload(t *testing.T, dir string) string {
	t.Helper()
	m, err := readManifest(dir)
	if err != nil || len(m.Profiles) != 1 {
		t.Fatalf("manifest: %v", err)
	}
	return m.Profiles[0].File
}

func TestStoreRoundTripAndReuse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	empty, err := Load(dir)
	if err != nil || !reflect.DeepEqual(empty.Settings, model.DefaultSettings()) {
		t.Fatal("default store", err)
	}
	p := sample(t, "Дом")
	d := Data{Settings: model.DefaultSettings(), Profiles: []model.Profile{p}, Selected: p.ID,
		Restore: []string{p.ID}, Approvals: map[string]string{p.ID: strings.Repeat("a", 64)}}
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	original := payload(t, dir)
	if !strings.HasSuffix(original, ".yaml") {
		t.Fatal("wrong extension")
	}
	index, err := os.ReadFile(filepath.Join(dir, indexName))
	if err != nil || bytes.Contains(index, []byte("synthetic-secret")) || bytes.Contains(index, []byte("synthetic-command")) {
		t.Fatal("source leaked into index", err)
	}
	d.Settings.Theme = "light"
	d.Selected = ""
	d.Restore = nil
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	if payload(t, dir) != original {
		t.Fatal("unchanged profile was rewritten")
	}
	d.Profiles[0].Name = "Переименован"
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	if payload(t, dir) != original {
		t.Fatal("renaming rewrote source")
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Profiles) != 1 || loaded.Profiles[0].ID != p.ID || loaded.Profiles[0].Name != "Переименован" ||
		loaded.Profiles[0].Source != p.Source || loaded.Profiles[0].Native != p.Native ||
		loaded.Approvals[p.ID] != strings.Repeat("a", 64) || loaded.Settings.Theme != "light" {
		t.Fatal("round trip mismatch")
	}
	d.Profiles[0].Source += "# changed\n"
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	if payload(t, dir) == original {
		t.Fatal("changed source reused")
	}
	if _, err := os.Stat(filepath.Join(dir, original)); !os.IsNotExist(err) {
		t.Fatal("obsolete payload remains")
	}
}

func TestInvalidSavePreservesCommittedState(t *testing.T) {
	dir := t.TempDir()
	p := sample(t, "Example")
	d := Data{Settings: model.DefaultSettings(), Profiles: []model.Profile{p}}
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	old := payload(t, dir)
	d.Profiles[0].Source = "not a profile"
	if err := Save(dir, d); err == nil {
		t.Fatal("invalid source accepted")
	}
	if payload(t, dir) != old {
		t.Fatal("failed save changed index")
	}
	d.Profiles[0] = p
	d.Approvals = map[string]string{p.ID: "command text"}
	if err := Save(dir, d); err == nil {
		t.Fatal("invalid approval accepted")
	}
	if payload(t, dir) != old {
		t.Fatal("failed approval changed index")
	}
}

func TestMissingIndexDoesNotDiscardPayloads(t *testing.T) {
	dir := t.TempDir()
	p := sample(t, "Example")
	d := Data{Settings: model.DefaultSettings(), Profiles: []model.Profile{p}}
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	old := payload(t, dir)
	if err := os.Remove(filepath.Join(dir, indexName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatal("missing index was treated as an empty store", err)
	}
	if err := Save(dir, d); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatal("save overwrote orphan profiles", err)
	}
	if _, err := os.Stat(filepath.Join(dir, old)); err != nil {
		t.Fatal("orphan was removed", err)
	}
}

func plainStoreForEncryption(t *testing.T) (string, Data, string) {
	t.Helper()
	if _, err := protect([]byte("test")); err != nil {
		t.Skip("DPAPI unavailable on this platform")
	}
	dir := t.TempDir()
	p := sample(t, "Example")
	d := Data{Settings: model.DefaultSettings(), Profiles: []model.Profile{p}}
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	return dir, d, payload(t, dir)
}

func TestDPAPITransition(t *testing.T) {
	dir, d, plain := plainStoreForEncryption(t)
	p := d.Profiles[0]
	d.Settings.Encryption = true
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	encrypted := payload(t, dir)
	if !strings.HasSuffix(encrypted, ".dapi") {
		t.Fatal("expected DPAPI file")
	}
	raw, err := os.ReadFile(filepath.Join(dir, encrypted))
	if err != nil || bytes.Contains(raw, []byte("synthetic-secret")) {
		t.Fatal("plaintext in protected file")
	}
	if _, err := os.Stat(filepath.Join(dir, plain)); !os.IsNotExist(err) {
		t.Fatal("plaintext file remains")
	}
	loaded, err := Load(dir)
	if err != nil || loaded.Profiles[0].Source != p.Source {
		t.Fatal("DPAPI round trip", err)
	}
	// Simulate a crash after the protected index was committed but before cleanup.
	orphan := "p-" + NewID() + ".yaml"
	if err := os.WriteFile(filepath.Join(dir, orphan), []byte(p.Source), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, orphan)); !os.IsNotExist(err) {
		t.Fatal("orphan plaintext remains")
	}
	d.Settings.Encryption = false
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(payload(t, dir), ".yaml") {
		t.Fatal("expected plaintext YAML")
	}
	if _, err := os.Stat(filepath.Join(dir, encrypted)); !os.IsNotExist(err) {
		t.Fatal("old encrypted file remains")
	}
}

func TestEncryptionCleanupFailureRequiresRecovery(t *testing.T) {
	dir, d, plain := plainStoreForEncryption(t)
	// A managed-looking directory cannot be removed as an obsolete payload.
	obstacle := filepath.Join(dir, "p-"+NewID()+".yaml")
	if err := os.Mkdir(obstacle, 0700); err != nil {
		t.Fatal(err)
	}
	d.Settings.Encryption = true
	if err := Save(dir, d); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatal("expected recovery error", err)
	}
	if _, err := Load(dir); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatal("partial state exposed", err)
	}
	if err := os.Remove(obstacle); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || !loaded.Settings.Encryption || loaded.Profiles[0].Source != d.Profiles[0].Source {
		t.Fatal("recovery failed", err)
	}
	if _, err := os.Stat(filepath.Join(dir, plain)); !os.IsNotExist(err) {
		t.Fatal("old plaintext remains")
	}
	m, err := readManifest(dir)
	if err != nil || m.Pending {
		t.Fatal("recovery marker remains", err)
	}
}

func TestFailedDecryptionRollbackRequiresRecovery(t *testing.T) {
	dir, d, _ := plainStoreForEncryption(t)
	d.Settings.Encryption = true
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	encrypted := payload(t, dir)
	d.Settings.Encryption = false

	// Windows cannot replace the open index. A complete rollback
	// should still report an ordinary save error.
	index, err := os.Open(filepath.Join(dir, indexName))
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	if err := Save(dir, d); err == nil || errors.Is(err, ErrRecoveryRequired) {
		t.Fatal("expected a failed commit with a complete rollback", err)
	}

	// Simulate a staged plaintext file that rollback could not delete.
	orphan := filepath.Join(dir, "p-"+NewID()+".yaml")
	if err := os.WriteFile(orphan, []byte(d.Profiles[0].Source), 0600); err != nil {
		t.Fatal(err)
	}
	func() {
		locked, err := os.Open(orphan)
		if err != nil {
			t.Fatal(err)
		}
		defer locked.Close()
		if err := Save(dir, d); !errors.Is(err, ErrRecoveryRequired) {
			t.Fatal("failed rollback left plaintext without signalling recovery", err)
		}
		if _, err := Load(dir); !errors.Is(err, ErrRecoveryRequired) {
			t.Fatal("recovery succeeded while plaintext was locked", err)
		}
	}()
	got, err := Load(dir)
	if err != nil || !got.Settings.Encryption || len(got.Profiles) != 1 || got.Profiles[0].Source != d.Profiles[0].Source ||
		payload(t, dir) != encrypted {
		t.Fatal("recovery lost the committed encrypted profile", err)
	}
	if stale, err := needsCleanup(dir, []record{{File: encrypted}}); err != nil || stale {
		t.Fatal("recovery left uncommitted plaintext", err)
	}
}

func TestRejectDuplicateNameWithinKind(t *testing.T) {
	dir, d := metadataFixture(t, 2)
	d.Profiles[1].Name = strings.ToUpper(d.Profiles[0].Name)
	if Save(dir, d) == nil {
		t.Fatal("stored duplicate name")
	}
	if _, err := Export(d); err == nil {
		t.Fatal("exported duplicate name")
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.Profiles[1].Name = d.Profiles[1].Name
	for _, pending := range []bool{false, true} {
		m.Pending = pending
		if err := commitManifest(dir, m); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil || pending != errors.Is(err, ErrRecoveryRequired) {
			t.Fatal("did not reject duplicate before recovery", err)
		}
	}
}

func TestRejectReparseAndCorruptIndex(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err == nil {
		if _, err := Load(link); err == nil {
			t.Fatal("directory symlink accepted")
		}
		if err := Save(link, Data{Settings: model.DefaultSettings()}); err == nil {
			t.Fatal("wrote through symlink")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, indexName), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("corrupt index accepted")
	}
	if err := Save(dir, Data{Settings: model.DefaultSettings()}); err == nil {
		t.Fatal("corrupt index overwritten")
	}
}

func makeZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for n, s := range entries {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPortableArchive(t *testing.T) {
	p := sample(t, "Example")
	settings := model.DefaultSettings()
	settings.Encryption, settings.Launch, settings.ConnectOnLaunch = true, true, true
	settings.Startup = "selected"
	settings.AutoProfiles = []string{p.ID}
	d := Data{Settings: settings, Profiles: []model.Profile{p}, Approvals: map[string]string{p.ID: strings.Repeat("b", 64)}}
	b, err := Export(d)
	if err != nil {
		t.Fatal(err)
	}
	files, restored, err := Unpack(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "profiles/socks5/Example.yaml" || string(files[0].Data) != p.Source {
		t.Fatal("profile mismatch")
	}
	if restored == nil || restored.Encryption || restored.Launch || restored.ConnectOnLaunch || restored.Startup != "off" ||
		!reflect.DeepEqual(restored.AutoProfiles, []string{files[0].Name}) {
		t.Fatal("unsafe restored settings")
	}
	z, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	for _, f := range z.File {
		if f.Name == settingsFile {
			r, _ := f.Open()
			var raw map[string]any
			err := json.NewDecoder(r).Decode(&raw)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := raw["approvals"]; ok {
				t.Fatal("approvals exported")
			}
		}
	}
}

func TestUnpackNestedProfileAndRejectUnsafeArchives(t *testing.T) {
	files, settings, err := Unpack(makeZip(t, map[string]string{"folder/Example.conf": "[Interface]"}))
	if err != nil || settings != nil || len(files) != 1 {
		t.Fatal("expected one nested profile without settings", err)
	}
	for _, name := range []string{"../bad.conf", "/bad.conf", `C:\\bad.conf`, "a/../bad.conf", "a//bad.conf", "CON.conf", "secret.dapi"} {
		if _, _, err := Unpack(makeZip(t, map[string]string{name: "x"})); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	if _, _, err := Unpack(makeZip(t, map[string]string{"big.conf": strings.Repeat("x", model.MaxProfileBytes+1)})); err == nil {
		t.Fatal("oversized entry accepted")
	}
	if _, _, err := Unpack(makeZip(t, map[string]string{settingsFile: "{broken"})); err == nil {
		t.Fatal("invalid settings accepted")
	}
}

func TestArchiveAutoProfilesMustReferToDistinctDocuments(t *testing.T) {
	const file = "profiles/wg/Sample.conf"
	for _, body := range []string{`{"version":1}`, `{"version":1,"settings":null}`} {
		if _, _, err := Unpack(makeZip(t, map[string]string{settingsFile: body})); err == nil {
			t.Fatal("absent backup settings silently reset preferences")
		}
	}
	for _, list := range [][]string{{file, file}, {"profiles/wg/Absent.conf"}, {settingsFile}, {""}} {
		s := model.DefaultSettings()
		s.AutoProfiles = list
		data, err := json.Marshal(BackupSettings{Version: formatVersion, Settings: &s})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = Unpack(makeZip(t, map[string]string{settingsFile: string(data), file: "[Interface]"})); err == nil {
			t.Errorf("accepted inconsistent startup list %q", list)
		}
	}
}
