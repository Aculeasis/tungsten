// Package profile reads and edits Tungsten's local profile documents.
// Parsing is side-effect free. It never starts processes, resolves hosts or opens sockets.
package profile

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"tungsten/internal/model"
)

const maxSource = model.MaxProfileBytes

const DefaultProxyDNS = "1.1.1.1, 1.0.0.1"

type parseMode uint8

const (
	stored parseMode = iota
	imported
	edited
)

// ParseNew expands inline outbound settings and applies proxy DNS defaults
// only on creation. Reading or restoring a saved profile preserves both.
func ParseNew(name, source string) (model.Profile, error) {
	return parse(name, source, imported)
}

// ParseEdit never interprets removal of AllowedIPs as a request to tunnel
// all destinations, even when editing a draft before its first save.
func ParseEdit(name, source string) (model.Profile, error) {
	return parse(name, source, edited)
}

// Parse imports a document or a single share link. Source is the editor's
// canonical format, while Native contains only data intended for an engine.
// A nonempty Warnings list may include blocking problems. Native is empty if
// a document cannot safely be used in Tungsten's client mode.
func Parse(name, source string) (model.Profile, error) {
	return parse(name, source, stored)
}

func parse(name, source string, mode parseMode) (model.Profile, error) {
	if len(source) > maxSource {
		return model.Profile{}, errors.New("profile exceeds the size limit")
	}
	if !utf8.ValidString(source) || strings.ContainsRune(source, '\x00') {
		return model.Profile{}, errors.New("profile must contain valid UTF-8 text")
	}
	source = strings.TrimPrefix(source, "\ufeff")
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return model.Profile{}, errors.New("empty profile")
	}
	// Both formats can start with directives. Only a section header in the
	// first non-comment line identifies a .conf file.
	for line := range strings.SplitSeq(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if iniHeader(line) == "Interface" {
			return parseWG(name, source, mode)
		}
		break
	}
	for _, prefix := range []string{"vless://", "vmess://", "trojan://", "ss://"} {
		if len(trimmed) >= len(prefix) && strings.EqualFold(trimmed[:len(prefix)], prefix) {
			if mode == edited {
				return model.Profile{}, model.Problem("importLinkSeparately")
			}
			return parseLink(name, trimmed)
		}
	}
	return parseYAML(name, source, mode)
}

// Render updates only changed form fields in an existing document. Unknown
// fields and comments are retained. The ID is supplied by the store.
func Render(p model.Profile) (model.Profile, error) {
	if len(p.Options.Rules.Nets) == 0 {
		return model.Profile{}, model.Problem("networksRequired")
	}
	id := p.ID
	if _, set := p.Fields["DNS"]; !set && id == "" && p.Source == "" && (p.Kind == "socks5" || p.Kind == "xray") {
		p.Fields = cloneFields(p.Fields)
		p.Fields["DNS"] = DefaultProxyDNS
	}
	var old model.Profile
	var err error
	if p.Source != "" {
		old, err = Parse(p.Name, p.Source)
		if err != nil {
			return model.Profile{}, err
		}
		if old.Kind != p.Kind {
			return model.Profile{}, errors.New("changing profile type in the form requires a new profile")
		}
		if reflect.DeepEqual(old.Fields, p.Fields) && reflect.DeepEqual(old.Options, p.Options) {
			old.ID = id
			return old, nil
		}
	}
	switch p.Kind {
	case "wg", "awg":
		p.Source, err = renderWG(p, old)
	case "xray", "socks5":
		p.Source, err = renderYAML(p, old)
	default:
		return model.Profile{}, errors.New("unknown profile type")
	}
	if err != nil {
		return model.Profile{}, err
	}
	result, err := ParseEdit(p.Name, p.Source)
	if err != nil {
		return model.Profile{}, err
	}
	result.ID = id
	return result, nil
}

func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func joinList(v []string) string { return strings.Join(v, ", ") }

func safeLine(s string) bool { return !strings.ContainsAny(s, "\r\n\x00") }

func warning(p *model.Profile, format string, args ...any) {
	p.Warnings = append(p.Warnings, fmt.Sprintf(format, args...))
}

func newProfile(name string) model.Profile {
	return model.Profile{Name: name, Fields: make(map[string]string), Options: model.DefaultOptions()}
}
