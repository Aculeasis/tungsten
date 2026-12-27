package model

import (
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	boundary := strings.Repeat("x", MaxNameUnits-2) + "🔵"
	if ValidProfileName(boundary) != nil || ValidProfileName(boundary+"x") == nil {
		t.Fatal("name length must count UTF-16 code units")
	}
	for _, pair := range [][2]string{{"Дом", "дом"}, {"ſ", "s"}, {"Σ", "ς"}, {"İ", "i"}} {
		if (FoldName(pair[0]) == FoldName(pair[1])) != strings.EqualFold(pair[0], pair[1]) {
			t.Fatal("name keys must match strings.EqualFold")
		}
	}
	for _, name := range []string{"", "~hidden", "a/b", "a\\b", "x:", "bad.", "bad ", "CON.txt", "LPT¹", "a\x00b", "a\u200bb"} {
		if ValidProfileName(name) == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{"Дом", "Work (1)", "COM10", "東京"} {
		if err := ValidProfileName(name); err != nil {
			t.Errorf("rejected %q", name)
		}
	}
}
