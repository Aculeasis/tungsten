package storage

import (
	"encoding/json"
	"reflect"
	"testing"

	"tungsten/internal/model"
)

func TestFallbackIndexRoundTrip(t *testing.T) {
	dir, d := metadataFixture(t, 3)
	before, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Profiles[0].FallbackID = d.Profiles[1].ID
	d.Profiles[1].FallbackID = d.Profiles[0].ID
	d.Profiles[2].FallbackID = d.Profiles[0].ID
	if err := SaveMetadata(dir, d); err != nil {
		t.Fatal(err)
	}
	after, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range after.Profiles {
		if r.File != before.Profiles[i].File || r.FallbackID != d.Profiles[i].FallbackID {
			t.Fatal("index-only save changed a payload or lost a link")
		}
	}
	d.Profiles[0], d.Profiles[2] = d.Profiles[2], d.Profiles[0]
	if err := SaveProfileOrder(dir, d); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if got, err := Load(dir); err != nil || !reflect.DeepEqual(got, d) {
			t.Fatal("links no longer match their documents", err)
		}
	}
	check()
	d.Settings.Encryption = true
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestRejectInvalidFallbackIndex(t *testing.T) {
	dir, d := metadataFixture(t, 2)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{d.Profiles[0].ID, NewID()} {
		d.Profiles[0].FallbackID = invalid
		if Save(dir, d) == nil || SaveMetadata(dir, d) == nil {
			t.Fatal("invalid fallback saved")
		}
		if _, err := Export(d); err == nil {
			t.Fatal("invalid fallback exported")
		}
		m.Profiles[0].FallbackID = invalid
		if m.validate() == nil {
			t.Fatal("invalid fallback accepted in index")
		}
	}
	if got, err := Load(dir); err != nil || got.Profiles[0].FallbackID != "" {
		t.Fatal("invalid write changed the store", err)
	}
}

func TestBackupFallbackPaths(t *testing.T) {
	_, d := metadataFixture(t, 2)
	d.Profiles[0].FallbackID = d.Profiles[1].ID
	data, err := Export(d)
	if err != nil {
		t.Fatal(err)
	}
	files, backup, err := Unpack(data)
	if err != nil || len(files) != 2 || backup == nil || len(backup.Fallbacks) != 1 ||
		backup.Fallbacks[files[0].Name] != files[1].Name {
		t.Fatal("fallback must reference exact archive filenames", err)
	}
	from, to := files[0].Name, files[1].Name
	for _, bad := range []map[string]string{
		{from: from}, {from: ""}, {from: d.Profiles[1].ID}, {settingsFile: to},
		{from: "profiles/socks5/Unknown.yaml"}, {"profiles/socks5/Absent.yaml": to},
	} {
		backup.Fallbacks = bad
		body, err := json.Marshal(backup)
		if err != nil {
			t.Fatal(err)
		}
		raw := makeZip(t, map[string]string{
			settingsFile: string(body), from: string(files[0].Data), to: string(files[1].Data),
		})
		if _, _, err := Unpack(raw); err == nil || model.UserMessage(err).Code != "archiveFallback" {
			t.Fatal("bad fallback paths accepted or misreported", err)
		}
	}
}
