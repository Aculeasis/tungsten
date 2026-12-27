package routing

import (
	"net/netip"
	"strings"
)

// Short lists fit in a few cache lines. For large ones, build read-only
// indexes once at policy compilation. Lookups then scale with the number
// of distinct masks or the depth of a path, not the length of the list.
const indexThreshold = 16

type ruleIndex struct {
	apps     map[string]int
	prefixes map[netip.Prefix]struct{}
	v4, v6   []uint8
}

func makeIndex(apps []string, nets []netip.Prefix) ruleIndex {
	var idx ruleIndex
	if len(apps) >= indexThreshold {
		idx.apps = make(map[string]int, len(apps))
		for _, pat := range apps {
			if strings.Contains(pat, `\`) {
				idx.apps[strings.TrimSuffix(pat, `\`)] = 2 + len(pat)
			} else {
				idx.apps[pat] = 1
			}
		}
	}
	if len(nets) >= indexThreshold {
		idx.prefixes = make(map[netip.Prefix]struct{}, len(nets))
		var v4 [33]bool
		var v6 [129]bool
		for _, p := range nets {
			idx.prefixes[p] = struct{}{}
			if p.Addr().Is4() {
				v4[p.Bits()] = true
			} else {
				v6[p.Bits()] = true
			}
		}
		for n := len(v4) - 1; n >= 0; n-- {
			if v4[n] {
				idx.v4 = append(idx.v4, uint8(n))
			}
		}
		for n := len(v6) - 1; n >= 0; n-- {
			if v6[n] {
				idx.v6 = append(idx.v6, uint8(n))
			}
		}
	}
	return idx
}

func (idx *ruleIndex) filter(addr netip.Addr, limit int) int {
	if !addr.IsValid() || addr.Zone() != "" {
		return -1
	}
	lengths := idx.v6
	if addr.Is4() {
		lengths = idx.v4
	}
	for _, n := range lengths {
		if int(n) > limit {
			continue
		}
		p, err := addr.Prefix(int(n))
		if err == nil {
			if _, ok := idx.prefixes[p]; ok {
				return int(n)
			}
		}
	}
	return -1
}

func (idx *ruleIndex) matchPath(app executable) int {
	// The Windows owner resolver already returns lowercase paths. ToLower
	// reuses normal input, while the API also permits mixed-case names.
	path := strings.ToLower(app.path)
	if idx.apps[strings.TrimSuffix(path, `\`)] > 1 {
		return 1 << 20
	}
	for {
		prev := strings.LastIndexByte(path, '\\')
		if prev < 0 {
			break
		}
		path = path[:prev]
		if score := idx.apps[path]; score > 1 {
			return score
		}
	}
	if idx.apps[strings.ToLower(app.base)] == 1 {
		return 1
	}
	return 0
}
