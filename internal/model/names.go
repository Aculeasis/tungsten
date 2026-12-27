package model

import (
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// UnsafeDisplayRune reports characters that can split or obscure a line
// of text in a Windows confirmation or file dialog.
func UnsafeDisplayRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
}

// MaxNameUnits is the profile name limit in Windows UTF-16 code units.
const MaxNameUnits = 120

// FoldName maps each rune to the smallest rune in its simple-fold cycle.
// Map keys then match the case-insensitive comparison in strings.EqualFold.
func FoldName(name string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, name)
}

// NameKey scopes profile names to their type in the store and in imports.
func (p Profile) NameKey() string {
	return p.Kind + "/" + FoldName(p.Name)
}

// ValidProfileName checks Windows filename restrictions and the profile naming rules.
func ValidProfileName(name string) error {
	if name == "" || !utf8.ValidString(name) || strings.HasPrefix(name, "~") || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") ||
		strings.ContainsAny(name, `\/:*?"<>|,;`) {
		return Problem("invalidProfileName")
	}
	units := 0
	for _, r := range name {
		units += utf16.RuneLen(r)
		if units > MaxNameUnits || UnsafeDisplayRune(r) {
			return Problem("invalidProfileName")
		}
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return Problem("reservedProfileName")
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		tail := []rune(base[3:])
		if len(tail) == 1 && strings.ContainsRune("123456789¹²³", tail[0]) {
			return Problem("reservedProfileName")
		}
	}
	return nil
}
