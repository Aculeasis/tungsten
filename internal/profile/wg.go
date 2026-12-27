package profile

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"tungsten/internal/model"
	"tungsten/internal/wgconf"
)

// Only native interface and peer fields can reach the AWG parser.
const (
	awgNames = "Jc Jmin Jmax S1 S2 S3 S4 H1 H2 H3 H4 I1 I2 I3 I4 I5 HeaderProtectionKey " +
		"ContentPaddingAddition RekeyAfterTime RekeyTimeout RejectAfterTime KeepaliveTimeout " +
		"MaxHandshakeAttempts RandomTrailers DisableCookies"
	interfaceNames  = "PrivateKey Address DNS MTU ListenPort Table " + awgNames
	peerNames       = "PublicKey PresharedKey Endpoint PersistentKeepalive"
	interfaceExtras = "VirtualAdapterMode Jd Id Ip Ib"
	peerExtras      = "Socks5Proxy Socks5ProxyUsername Socks5ProxyPassword Socks5ProxyAllTraffic"
)

var (
	wgInterface   = keySet(interfaceNames)
	wgPeer        = keySet(peerNames + " AllowedIPs")
	wgBareOptions = keySet("BypassLanTraffic AllowedApps DisallowedApps DisallowedIPs")
	wgExtras      = keySet(interfaceExtras + " " + peerExtras)
	awgKeys       = keySet(awgNames)
	scripts       = keySet(scriptNames)
)

type iniEntry struct {
	section, key, value, prefix string
	line, sectionIndex          int
}

// Parsing and editing must agree on which lines belong to a form field.
// In particular, a bare Kind or OnFailure is not a Tungsten directive.
func (e iniEntry) formKey(key string) string {
	switch {
	case key == "kind" && e.prefix == wtPrefix:
		return "Kind"
	case e.section == "Interface" && scripts[key] != "":
		return scripts[key]
	case wgExtras[key] != "":
		return wgExtras[key]
	case key != "allowedips" && optionKeys[key] != "" && (e.prefix != "" || wgBareOptions[key] != ""):
		return optionKeys[key]
	case e.prefix == wtPrefix:
		return ""
	case e.section == "Peer":
		return wgPeer[key]
	default:
		return wgInterface[key]
	}
}

type iniDocument struct {
	lines           []string
	entries         []iniEntry
	peers           int
	peerAt          int // Line of the first [Peer], or len(lines) if absent.
	duplicateScript string
}

// Section comments are part of the source, never the section name.
func iniHeader(line string) string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "[") {
		return ""
	}
	name, _, _ := strings.Cut(line, "#")
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "[interface]":
		return "Interface"
	case "[peer]":
		return "Peer"
	}
	return ""
}

func readINI(source string) (*iniDocument, error) {
	lines := strings.Split(source, "\n")
	doc := &iniDocument{lines: lines, peerAt: len(lines)}
	section := ""
	seenScripts := make(map[string]bool)
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		switch iniHeader(line) {
		case "Interface":
			if section != "" {
				return nil, errors.New("duplicate or misplaced [Interface]")
			}
			section = "Interface"
			continue
		case "Peer":
			if section == "" {
				return nil, errors.New("[Peer] must follow [Interface]")
			}
			section = "Peer"
			if doc.peers == 0 {
				doc.peerAt = i
			}
			doc.peers++
			continue
		}
		prefix := ""
		for _, candidate := range []string{wtPrefix, "#@ws:"} {
			if strings.HasPrefix(line, candidate) {
				prefix, line = candidate, strings.TrimSpace(line[len(candidate):])
				break
			}
		}
		if prefix == "" && strings.HasPrefix(line, "#") {
			continue
		}
		if section == "" || strings.HasPrefix(line, "[") {
			return nil, errors.New("invalid or unsupported section in .conf")
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("invalid .conf syntax at line %d", i+1)
		}
		key = strings.TrimSpace(key)
		if key == "" || !safeLine(key) || strings.ContainsAny(key, " #[]\t") {
			return nil, fmt.Errorf("invalid .conf key at line %d", i+1)
		}
		// Script text may contain shell comments or quoted '#'. Preserve it
		// exactly for the local approval mechanism.
		if script := scripts[strings.ToLower(key)]; script == "" {
			value, _, _ = strings.Cut(value, "#")
		} else if section == "Interface" {
			if seenScripts[script] && doc.duplicateScript == "" {
				doc.duplicateScript = script
			}
			seenScripts[script] = true
		}
		doc.entries = append(doc.entries, iniEntry{section, key, strings.TrimSpace(value), prefix, i, doc.peers})
	}
	return doc, nil
}

func parseWG(name, source string, mode parseMode) (model.Profile, error) {
	p := newProfile(name)
	p.Kind, p.Source = "wg", source
	// Peer routes are authoritative, including for multi-peer documents.
	p.Options.Rules.Nets = nil
	doc, err := readINI(source)
	if err != nil {
		return model.Profile{}, err
	}
	var native strings.Builder
	lastSection := -1
	peers := doc.peers
	// One form control cannot represent multiple commands at the same
	// event. Keep the document readable and leave the entire script group
	// out of approval and execution until the user resolves it in text.
	blocked := doc.duplicateScript != ""
	if blocked {
		warning(&p, "Repeated %s in [Interface]. Keep one value in text mode before connecting", doc.duplicateScript)
	}
	declaredKind := ""
	seen := map[string]bool{}
	repeated := map[string][]string{}
	peerNetworks := map[int]bool{}
	for _, e := range doc.entries {
		key := strings.ToLower(e.key)
		if _, ok := awgKeys[key]; ok && e.section == "Interface" {
			p.Kind = "awg"
		}
		canon := e.formKey(key)
		if canon == "" {
			warning(&p, "Unsupported field %s in [%s] at line %d", e.key, e.section, e.line+1)
			blocked = true
			continue
		}
		if scripts[key] != "" {
			if doc.duplicateScript == "" {
				p.Fields[canon] = e.value
			}
			continue
		}
		if canon == "Kind" {
			if e.section != "Interface" || (e.value != "wg" && e.value != "awg") || declaredKind != "" {
				return model.Profile{}, errors.New("invalid profile kind")
			}
			declaredKind = e.value
			continue
		}
		if optionKeys[key] != "" && key != "allowedips" {
			section := optionSection(canon)
			if e.section != section {
				return model.Profile{}, fmt.Errorf("%s must be in [%s]", canon, section)
			}
			if section == "Interface" && seen[key] {
				return model.Profile{}, fmt.Errorf("duplicate %s", canon)
			}
			seen[key] = true
			if err := readOption(&p.Options, canon, e.value); err != nil {
				return model.Profile{}, err
			}
			continue
		}
		if wgExtras[key] != "" {
			// Dropping an enabled transport option can change the packet path.
			// Only neutral settings are safe to ignore.
			neutral := e.value == "" ||
				key == "jd" && e.value == "0" ||
				key == "virtualadaptermode" && strings.EqualFold(e.value, "false")
			if key == "ip" || key == "ib" || key == "socks5proxyalltraffic" || key == "socks5proxyusername" || key == "socks5proxypassword" {
				neutral = true // only the primary setting activates these
			}
			if e.section == "Interface" || peers <= 1 {
				p.Fields[canon] = e.value
			}
			warning(&p, "%s is not applied in transparent mode", canon)
			if !neutral {
				blocked = true
			}
			continue
		}
		if key == "allowedips" {
			nets := splitList(e.value)
			p.Options.Rules.Nets = append(p.Options.Rules.Nets, nets...)
			if len(nets) > 0 {
				peerNetworks[e.sectionIndex] = true
			}
		} else if key == "address" || key == "dns" {
			if e.value != "" {
				repeated[canon] = append(repeated[canon], e.value)
			}
		} else {
			identity := fmt.Sprintf("%d:%s", e.sectionIndex, key)
			if seen[identity] {
				return model.Profile{}, fmt.Errorf("duplicate %s in [%s]", canon, e.section)
			}
			seen[identity] = true
			if e.section == "Interface" || peers <= 1 {
				p.Fields[canon] = e.value
			}
		}
		// Only recognized native fields reach this point. Scripts and
		// client directives stay in the document, outside the engine.
		if e.value == "" {
			continue
		}
		nativeValue := e.value
		if canon == "HeaderProtectionKey" && len(nativeValue) == 64 {
			// The Windows wrapper requires standard Base64. Preserve the
			// imported hexadecimal representation in Source and Fields.
			key, err := hex.DecodeString(nativeValue)
			if err != nil {
				return model.Profile{}, errors.New("invalid header protection key")
			}
			nativeValue = base64.StdEncoding.EncodeToString(key)
		}
		if canon == "RandomTrailers" || canon == "DisableCookies" {
			switch strings.ToLower(nativeValue) {
			case "true", "false", "1", "0", "t", "f", "on", "off", "yes", "no":
			default:
				// The wrapper otherwise silently converts unknown values to off.
				return model.Profile{}, fmt.Errorf("invalid %s", canon)
			}
		}
		if lastSection != e.sectionIndex {
			fmt.Fprintf(&native, "[%s]\n", e.section)
			lastSection = e.sectionIndex
		}
		fmt.Fprintf(&native, "%s = %s\n", canon, nativeValue)
	}
	for field, values := range repeated {
		p.Fields[field] = joinList(values)
	}
	if declaredKind == "wg" && p.Kind == "awg" {
		return model.Profile{}, errors.New("WireGuard kind conflicts with AmneziaWG fields")
	}
	if declaredKind == "awg" {
		p.Kind = "awg"
	}
	if peers > 1 {
		warning(&p, "Multiple peers: the form cannot safely edit this profile")
		for _, e := range doc.entries {
			switch strings.ToLower(e.key) {
			case "allowedapps", "disallowedapps", "disallowedips":
				blocked = true
				warning(&p, "Peer-specific routing rules cannot be combined safely")
			}
		}
	}
	if peers == 0 || len(peerNetworks) != peers {
		if mode != stored {
			return model.Profile{}, model.Problem("networksRequired")
		}
		blocked = true
		warning(&p, "Every peer must have AllowedIPs configured")
	}
	if _, err := wgconf.Parse(native.String()); err != nil {
		return model.Profile{}, errors.New("invalid WireGuard or AmneziaWG configuration")
	}
	if !blocked {
		p.Native = native.String()
	}
	return p, nil
}

type iniEdit struct{ section, key, prefix, value string }

// Keep a stable order for new fields. Existing lines stay in place.
// AllowedIPs belongs to the routing rules and is written separately.
var wgFormFields = func() []iniEdit {
	var fields []iniEdit
	add := func(section, names, prefix string) {
		for _, key := range slices.Sorted(strings.FieldsSeq(names)) {
			fields = append(fields, iniEdit{section: section, key: key, prefix: prefix})
		}
	}
	add("Interface", interfaceNames, "")
	add("Peer", peerNames, "")
	add("Interface", scriptNames, wtPrefix)
	add("Interface", interfaceExtras, wtPrefix)
	add("Peer", peerExtras, wtPrefix)
	return fields
}()

func (e iniEdit) text() string { return e.prefix + e.key + " = " + e.value }

// Apply the form's edits in one pass over the document. Repeated values are
// consolidated on the first line while retaining the other lines' comments.
func editINI(source string, edits []iniEdit) (string, error) {
	newline := "\n"
	if strings.Contains(source, "\r\n") {
		newline = "\r\n"
		source = strings.ReplaceAll(source, "\r\n", "\n")
	}
	doc, err := readINI(strings.TrimSuffix(source, "\n"))
	if err != nil {
		return "", err
	}
	if doc.peers > 1 {
		return "", errors.New("multiple peers require text editing")
	}
	lines := doc.lines
	byKey := make(map[string]*iniEdit, len(edits))
	for i := range edits {
		if doc.duplicateScript != "" && scripts[strings.ToLower(edits[i].key)] != "" {
			return "", fmt.Errorf("resolve repeated %s in text mode before changing scripts", doc.duplicateScript)
		}
		byKey[edits[i].key] = &edits[i]
	}
	remove := map[int]bool{}
	for _, e := range doc.entries {
		key := strings.ToLower(e.key)
		edit := byKey[e.formKey(key)]
		if edit == nil {
			continue
		}
		comment := ""
		if scripts[key] == "" {
			comment = iniComment(lines[e.line])
		}
		if edit.value != "" {
			lines[e.line] = edit.text()
			if comment != "" {
				lines[e.line] += " " + comment
			}
			edit.value = ""
		} else if comment != "" {
			// A note after a value must not become an active directive.
			if strings.HasPrefix(comment, wtPrefix) || strings.HasPrefix(comment, "#@ws:") {
				comment = "# " + comment
			}
			lines[e.line] = comment
		} else {
			remove[e.line] = true
		}
	}
	// Append previously absent keys to their own section in form order.
	add := map[string][]string{}
	for _, edit := range edits {
		if edit.value == "" {
			continue
		}
		if edit.section == "Peer" && doc.peers == 0 {
			return "", errors.New("missing [Peer] section")
		}
		add[edit.section] = append(add[edit.section], edit.text())
	}
	out := make([]string, 0, len(lines)+len(edits)+1)
	for i := 0; i <= len(lines); i++ {
		if i == doc.peerAt {
			out = append(out, add["Interface"]...)
		}
		if i < len(lines) && !remove[i] {
			out = append(out, lines[i])
		}
	}
	out = append(out, add["Peer"]...)
	if strings.HasSuffix(source, "\n") {
		out = append(out, "")
	}
	return strings.Join(out, newline), nil
}

func iniComment(line string) string {
	line = strings.TrimSpace(line)
	for _, prefix := range []string{wtPrefix, "#@ws:"} {
		if strings.HasPrefix(line, prefix) {
			line = line[len(prefix):]
			break
		}
	}
	_, after, ok := strings.Cut(line, "#")
	if !ok {
		return ""
	}
	return "#" + strings.TrimSuffix(after, "\r")
}

func optionSection(key string) string {
	switch key {
	case "AllowedApps", "DisallowedApps", "AllowedIPs", "DisallowedIPs":
		return "Peer"
	}
	return "Interface"
}

func renderWG(p, old model.Profile) (string, error) {
	source := p.Source
	if source == "" {
		source = "[Interface]\n\n[Peer]\n"
	}
	var updates []iniEdit
	known := 0
	for _, field := range wgFormFields {
		value, exists := p.Fields[field.key]
		if exists {
			known++
		}
		if value == old.Fields[field.key] {
			continue
		}
		if !safeLine(value) || strings.Contains(value, "#") && scripts[strings.ToLower(field.key)] == "" {
			return "", fmt.Errorf("%s cannot be represented in .conf", field.key)
		}
		field.value = value
		updates = append(updates, field)
	}
	if known != len(p.Fields) {
		return "", errors.New("unknown form field")
	}
	if p.Kind == "awg" {
		// An explicit marker preserves the selected engine type even when
		// the form has no optional AmneziaWG parameters yet.
		updates = append(updates, iniEdit{"Interface", "Kind", wtPrefix, "awg"})
	}
	current, saved := p.Options.Rules, old.Options.Rules
	for _, list := range []struct {
		current, saved []string
		paths          bool
	}{
		{current.Apps, saved.Apps, true}, {current.ExcludeApps, saved.ExcludeApps, true},
		{current.Nets, saved.Nets, false}, {current.ExcludeNets, saved.ExcludeNets, false},
	} {
		if slices.Equal(list.current, list.saved) {
			continue
		}
		for _, item := range list.current {
			if item == "" || strings.TrimSpace(item) != item || !safeLine(item) || !list.paths && strings.ContainsAny(item, ",#") {
				return "", errors.New("rule cannot be represented in .conf")
			}
		}
	}
	opts, err := optionDirectives(p.Options)
	if err != nil {
		return "", err
	}
	var previous []directive
	if p.Source != "" {
		previous, err = optionDirectives(old.Options)
		if err != nil {
			return "", err
		}
	}
	for i, d := range opts {
		if p.Source != "" && d == previous[i] {
			continue
		}
		prefix := wtPrefix
		if d.key == "AllowedIPs" {
			prefix = ""
		}
		updates = append(updates, iniEdit{optionSection(d.key), d.key, prefix, d.val})
	}
	return editINI(source, updates)
}
