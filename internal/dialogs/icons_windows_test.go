package dialogs

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strings"
	"testing"

	"tungsten/internal/tray"
)

func TestSyntheticProcessIcon(t *testing.T) {
	h, err := tray.NewIcon(24)
	if err != nil {
		t.Fatal(err)
	}
	defer tray.DestroyIcon(h)
	for range 2 {
		raw, ok := strings.CutPrefix(iconImage(h), "data:image/png;base64,")
		if !ok {
			t.Fatal("missing process icon")
		}
		data, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds().Dx() != 24 || img.Bounds().Dy() != 24 {
			t.Fatal("invalid embedded PNG")
		}
	}
}
