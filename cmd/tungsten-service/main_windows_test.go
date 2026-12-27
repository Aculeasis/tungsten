package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnerMarker(t *testing.T) {
	const declared = "S-1-5-21-1-2-3-1001"
	const valid = `{"schema":1,"owner":"S-1-5-21-1-2-3-1001"}`
	h := handler{dir: t.TempDir(), owner: declared}
	file := filepath.Join(h.dir, "install-owner.json")
	if h.ownsStore() {
		t.Fatal("missing ownership proof accepted")
	}
	for _, tc := range []struct {
		name, content string
		ok            bool
	}{
		{"first install", valid, true},
		{"owner changed", strings.Replace(valid, "1001", "1002", 1), false},
		{"unknown schema", strings.Replace(valid, ":1", ":2", 1), false},
		{"partial", valid[:len(valid)-1], false},
		{"oversize", valid + strings.Repeat(" ", 1025-len(valid)), false},
		{"size limit", valid + strings.Repeat(" ", 1024-len(valid)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(file, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if got := h.ownsStore(); got != tc.ok {
				t.Fatalf("owner matched: got %v, want %v", got, tc.ok)
			}
		})
	}
	if (handler{dir: h.dir}).ownsStore() {
		t.Fatal("empty SID accepted")
	}
	h.dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(h.dir, "install-owner.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if h.ownsStore() {
		t.Fatal("directory accepted as owner marker")
	}
}
