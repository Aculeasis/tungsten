package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/profile"
)

func metadataFixture(tb testing.TB, count int) (string, Data) {
	tb.Helper()
	p, err := profile.Parse("Example", "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080, user: example, pass: synthetic}\n")
	if err != nil {
		tb.Fatal(err)
	}
	d := Data{Settings: model.DefaultSettings(), Approvals: map[string]string{}}
	for i := 0; i < count; i++ {
		q := p
		q.ID, q.Name = NewID(), fmt.Sprintf("Example %03d", i)
		d.Profiles = append(d.Profiles, q)
	}
	dir := tb.TempDir()
	if err := Save(dir, d); err != nil {
		tb.Fatal(err)
	}
	return dir, d
}

func TestSaveMetadataOnly(t *testing.T) {
	dir, d := metadataFixture(t, 3)
	before, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Deliberately break a payload to prove this path does not read or parse
	// documents. Restore it before testing a full Load.
	file := filepath.Join(dir, before.Profiles[0].File)
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("invalid document"), 0600); err != nil {
		t.Fatal(err)
	}
	d.Selected = d.Profiles[1].ID
	d.Restore = []string{d.Profiles[2].ID}
	d.Approvals = map[string]string{d.Profiles[0].ID: strings.Repeat("a", 64)}
	d.Settings.Theme = "light"
	d.Profiles[0].Source = "must never be saved"
	d.Profiles[0].Kind = "ignored"
	if err := SaveMetadata(dir, d); err != nil {
		t.Fatal(err)
	}
	after, err := readManifest(dir)
	if err != nil || !reflect.DeepEqual(before.Profiles, after.Profiles) || after.Pending {
		t.Fatal("profile records changed", err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("corrupt payload was unexpectedly accepted")
	}
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || loaded.Selected != d.Selected || !reflect.DeepEqual(loaded.Restore, d.Restore) ||
		!reflect.DeepEqual(loaded.Approvals, d.Approvals) || loaded.Settings.Theme != "light" ||
		loaded.Profiles[0].Source == d.Profiles[0].Source {
		t.Fatal("metadata round trip", err)
	}
}

func TestSaveProfileOrderOnlyPermutesExistingRecords(t *testing.T) {
	dir, d := metadataFixture(t, 2)
	before, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Profiles[0], d.Profiles[1] = d.Profiles[1], d.Profiles[0]
	d.Profiles[0].Source = "ignored"
	if err := SaveProfileOrder(dir, d); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Data){
		func(d *Data) { d.Profiles[0].Name = "Renamed" },
		func(d *Data) { d.Profiles[0].ID = NewID() },
		func(d *Data) { d.Profiles[0] = d.Profiles[1] },
		func(d *Data) { d.Profiles = d.Profiles[:1] },
	} {
		invalid := d
		invalid.Profiles = append([]model.Profile(nil), d.Profiles...)
		change(&invalid)
		if err := SaveProfileOrder(dir, invalid); err == nil {
			t.Fatal("invalid permutation accepted")
		}
	}
	after, err := readManifest(dir)
	before.Profiles[0], before.Profiles[1] = before.Profiles[1], before.Profiles[0]
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("reorder changed stored records", err)
	}
}

func TestSaveMetadataRejectsChangesAndInvalidReferences(t *testing.T) {
	dir, original := metadataFixture(t, 2)
	index, err := os.ReadFile(filepath.Join(dir, indexName))
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Data){
		func(d *Data) { d.Settings.Encryption = true },
		func(d *Data) { d.Profiles = d.Profiles[:1] },
		func(d *Data) { d.Profiles[0], d.Profiles[1] = d.Profiles[1], d.Profiles[0] },
		func(d *Data) { d.Profiles[0].Name = "Renamed" },
		func(d *Data) { d.Profiles[0].ID = NewID() },
		func(d *Data) { d.Selected = NewID() },
		func(d *Data) { d.Restore = []string{d.Profiles[0].ID, d.Profiles[0].ID} },
		func(d *Data) { d.Restore = []string{NewID()} },
		func(d *Data) { d.Settings.AutoProfiles = []string{NewID()} },
		func(d *Data) { d.Settings.Theme = "invalid" },
		func(d *Data) { d.Settings.PanelCheckSeconds = 0 },
		func(d *Data) { d.Settings.StatsCheckSeconds = 3601 },
		func(d *Data) { d.Settings.Rules.Nets = []string{"not-an-address"} },
		func(d *Data) { d.Approvals = map[string]string{d.Profiles[0].ID: "invalid"} },
	} {
		d := original
		d.Profiles = append([]model.Profile(nil), original.Profiles...)
		change(&d)
		if err := SaveMetadata(dir, d); err == nil {
			t.Fatal("invalid metadata accepted")
		}
		got, err := os.ReadFile(filepath.Join(dir, indexName))
		if err != nil || string(got) != string(index) {
			t.Fatal("failed metadata save modified index", err)
		}
	}
}

func TestFullSaveRejectsInvalidMetadata(t *testing.T) {
	dir, original := metadataFixture(t, 1)
	for _, change := range []func(*Data){
		func(d *Data) { d.Settings.OnFailure = "invalid" },
		func(d *Data) { d.Settings.Rules.Nets = []string{"invalid"} },
		func(d *Data) { d.Selected = NewID() },
		func(d *Data) { d.Restore = []string{NewID()} },
		func(d *Data) { d.Settings.AutoProfiles = []string{d.Profiles[0].ID, d.Profiles[0].ID} },
	} {
		d := original
		d.Profiles = append([]model.Profile(nil), original.Profiles...)
		d.Profiles[0].Source += "# updated\n"
		change(&d)
		if Save(dir, d) == nil {
			t.Fatal("invalid metadata accepted with a document edit")
		}
	}
	got, err := Load(dir)
	if err != nil || !reflect.DeepEqual(got, original) {
		t.Fatal("invalid update changed the committed store", err)
	}
}

func TestPendingRecoveryRequiresValidMetadata(t *testing.T) {
	dir, d := metadataFixture(t, 1)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "p-"+NewID()+".yaml")
	if err := os.WriteFile(old, []byte(d.Profiles[0].Source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*manifest){
		func(m *manifest) { m.Profiles = nil },
		func(m *manifest) { m.Settings = model.Settings{} },
		func(m *manifest) { m.Selected = NewID() },
		func(m *manifest) { m.Profiles = append(m.Profiles, m.Profiles[0]) },
	} {
		pending := m
		pending.Pending = true
		change(&pending)
		if err := commitManifest(dir, pending); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); !errors.Is(err, ErrRecoveryRequired) {
			t.Fatal("invalid pending index failed to require recovery", err)
		}
		if err := Save(dir, d); !errors.Is(err, ErrRecoveryRequired) {
			t.Fatal("save bypassed recovery", err)
		}
		if _, err := os.Stat(old); err != nil {
			t.Fatal("previous payload was removed", err)
		}
	}
}

func TestIncompleteIndexCannotAuthorizeCleanup(t *testing.T) {
	dir, d := metadataFixture(t, 1)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, m.Profiles[0].File)
	index := filepath.Join(dir, indexName)
	settings := d.Settings
	settings.Encryption = true
	for _, incomplete := range []map[string]any{
		{"version": formatVersion, "cleanupPending": true},
		{"version": formatVersion, "cleanupPending": true, "profiles": []record{}},
		{"version": formatVersion, "cleanupPending": true, "profiles": []record{}, "settings": nil},
		{"version": formatVersion, "settings": settings},
		{"version": formatVersion, "settings": settings, "profiles": nil},
	} {
		b, err := json.Marshal(incomplete)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(index, b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil || Save(dir, d) == nil || SaveMetadata(dir, d) == nil {
			t.Fatal("incomplete index was treated as a valid empty store")
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != d.Profiles[0].Source {
			t.Fatal("incomplete index caused payload loss", err)
		}
		if got, err := os.ReadFile(index); err != nil || string(got) != string(b) {
			t.Fatal("incomplete index was overwritten", err)
		}
	}
}

func TestSaveMetadataMissingAndPendingIndex(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "empty")
	d := Data{Settings: model.DefaultSettings()}
	if err := SaveMetadata(dir, d); err != nil {
		t.Fatal("initial empty store", err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.Pending = true
	if err := commitManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	if err := SaveMetadata(dir, d); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatal("pending recovery must not be bypassed", err)
	}
	missing := t.TempDir()
	d.Profiles = []model.Profile{{ID: NewID(), Name: "Example", Source: "invalid"}}
	if err := SaveMetadata(missing, d); err == nil {
		t.Fatal("missing index accepted with profiles")
	}
	if err := os.WriteFile(filepath.Join(missing, "p-"+NewID()+".yaml"), []byte("orphan"), 0600); err != nil {
		t.Fatal(err)
	}
	d.Profiles = nil
	if err := SaveMetadata(missing, d); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatal("orphan payload must prevent initialization", err)
	}
}

func BenchmarkMetadataSave(b *testing.B) {
	for _, count := range []int{50, 100} {
		b.Run(fmt.Sprintf("%d", count), func(b *testing.B) {
			dir, d := metadataFixture(b, count)
			for _, operation := range []struct {
				name string
				save func(string, Data) error
			}{{"full", Save}, {"metadata", SaveMetadata}} {
				b.Run(operation.name, func(b *testing.B) {
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						d.Selected = d.Profiles[i%count].ID
						if err := operation.save(dir, d); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
