package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedPreparationCleansOnlyItsOwnDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sibling = "observer-42"
	if err := os.Mkdir(filepath.Join(root, sibling), 0700); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "fixture"), []byte("incomplete module"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(root, source); err == nil {
		t.Fatal("incomplete module unexpectedly passed")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != sibling {
		t.Fatal("failed build left scratch files or changed a sibling", err)
	}
}

func TestStableObserverBuild(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(name string) string {
		t.Helper()
		dir := filepath.Join(root, "observer-"+name, "amneziawg")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fixture"), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	stable, err := pinTree(root, prepare("one"))
	if err != nil {
		t.Fatal(err)
	}
	reused, err := pinTree(root, prepare("two"))
	if err != nil || reused != stable {
		t.Fatalf("did not reuse verified tree: %q, %v", reused, err)
	}
	if err := os.WriteFile(filepath.Join(stable, "extra"), []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := pinTree(root, prepare("three")); err == nil {
		t.Fatal("unverified cached source was accepted")
	}
	if _, err := pinTree(root, stable); err == nil {
		t.Fatal("accepted a non-staging directory")
	}
	if _, err := os.Stat(filepath.Join(stable, "extra")); err != nil {
		t.Fatal("cached tree was modified after failed check")
	}
}

func TestInsertRequiresPinnedContentsAndUniqueAnchor(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "device"), 0700); err != nil {
		t.Fatal(err)
	}
	const name = "device/fixture.go"
	file := filepath.Join(root, name)
	for _, tc := range []struct {
		source, pin, want string
		ok                bool
	}{
		{"a b", "a b", "a c!", true},
		{"a b", "x b", "a b", false},
		{"b b", "b b", "b b", false},
		{"a a", "a a", "a a", false},
	} {
		if err := os.WriteFile(file, []byte(tc.source), 0600); err != nil {
			t.Fatal(err)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(tc.pin)))
		err := insert(root, name, sum, "b", "c", "!")
		data, readErr := os.ReadFile(file)
		if (err == nil) != tc.ok || readErr != nil || string(data) != tc.want {
			t.Fatalf("got %q, %v, %v", data, err, readErr)
		}
	}
}

func TestAppendRequiresPinnedContents(t *testing.T) {
	root := t.TempDir()
	const name = "fixture.go"
	file := filepath.Join(root, name)
	source := []byte("a")
	if err := os.WriteFile(file, source, 0600); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(source))
	if err := insert(root, name, sum, "", "", "b"); err != nil {
		t.Fatal(err)
	}
	if err := insert(root, name, sum, "", "", "b"); err == nil {
		t.Fatal("appended to unverified input")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "ab" {
		t.Fatalf("got %q, %v", data, err)
	}
}
