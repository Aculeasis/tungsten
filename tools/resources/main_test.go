package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionParts(t *testing.T) {
	for _, s := range []string{"0.1.0", "1.2.3.4", "2.0.0-rc.1+build.2"} {
		if _, err := versionParts(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	for _, s := range []string{"1", "1.2", "1.2.65536", "1.2.3\"", "1.2.3\n"} {
		if _, err := versionParts(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestICO(t *testing.T) {
	data, err := makeICO()
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(data[2:]) != 1 {
		t.Fatal("not an icon")
	}
	count := int(binary.LittleEndian.Uint16(data[4:]))
	if count != 10 {
		t.Fatalf("frame count = %d", count)
	}
	for i := 0; i < count; i++ {
		entry := data[6+16*i : 6+16*(i+1)]
		size := int(entry[0])
		if size == 0 {
			size = 256
		}
		length := int(binary.LittleEndian.Uint32(entry[8:]))
		offset := int(binary.LittleEndian.Uint32(entry[12:]))
		if offset+length > len(data) {
			t.Fatal("invalid icon entry")
		}
		img, err := png.DecodeConfig(bytes.NewReader(data[offset : offset+length]))
		if err != nil || img.Width != size || img.Height != size {
			t.Fatalf("frame %d: %+v %v", i, img, err)
		}
	}
}

func TestManifests(t *testing.T) {
	dir := t.TempDir()
	if err := generate(dir, "app.manifest", "2.3.4-rc.1"); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"client", "service"} {
		b, err := os.ReadFile(filepath.Join(dir, target+".manifest"))
		if err != nil {
			t.Fatal(err)
		}
		decoder := xml.NewDecoder(bytes.NewReader(b))
		for {
			if _, err = decoder.Token(); err != nil {
				break
			}
		}
		if !strings.Contains(string(b), "2.3.4.0") || !strings.Contains(string(b), "PerMonitorV2") ||
			!strings.Contains(string(b), "asInvoker") || !strings.Contains(string(b), "Common-Controls") {
			t.Fatalf("invalid %s manifest", target)
		}
		if err != io.EOF {
			t.Fatalf("invalid XML: %v", err)
		}
	}
}
