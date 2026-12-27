package dialogs

import (
	"strings"
	"testing"
)

func TestSafeName(t *testing.T) {
	for _, name := range []string{"Example.conf", "Profile 1.yaml", "Tungsten.zip", "Настройки.json",
		strings.Repeat("🔵", 60) + ".yaml", strings.Repeat("東", 120) + ".conf"} {
		if err := safeName(name); err != nil {
			t.Errorf("safeName(%q): %v", name, err)
		}
	}
	for _, name := range []string{
		"", ".", "..", ".conf", "../test.conf", `C:\test.conf`, `dir\test.conf`,
		"test.conf:stream", "CON.conf", "con .conf", "LPT1.yaml", "COM¹.conf",
		"file.exe", " test.conf", "test.conf ", "bad\nname.conf", "bad\u202ename.conf",
		"bad\u2028name.yaml", "bad\u2029name.yaml", "LPT³.txt", "CONOUT$.zip",
	} {
		if err := safeName(name); err == nil {
			t.Errorf("safeName(%q) unexpectedly accepted", name)
		}
	}
}
