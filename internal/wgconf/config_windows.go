// Package wgconf centralizes access to the Windows profile parser.
package wgconf

import (
	"strings"

	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	"github.com/amnezia-vpn/amneziawg-windows/v3/l18n"
)

// The pinned wrapper's locale printer uses an unsynchronized read before
// its initialization lock. Initialize it before accepting concurrent profile
// edits and handshakes. The parser formats diagnostics even on valid input.
func init() { _ = l18n.Sprintf("%s", "Tungsten") }

func Parse(src string) (*conf.Config, error) {
	cfg, err := conf.FromWgQuick(src, "Tungsten")
	if err != nil {
		return nil, err
	}
	// The Windows parser supplies 1420 even when MTU is absent. Preserve the
	// distinction between automatic sizing and an explicit MTU = 1420.
	for line := range strings.SplitSeq(src, "\n") {
		key, _, found := strings.Cut(line, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), "MTU") {
			return cfg, nil
		}
	}
	cfg.Interface.MTU = 0
	return cfg, nil
}
