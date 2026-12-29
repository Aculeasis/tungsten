package profile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
	"tungsten/internal/model"
)

var flowNote = regexp.MustCompile(`(?:!!(?:map|seq)[ \t]+)?[\[{][ \t]*#`)

// yaml.v3 discards the comment immediately after an opening [ or {.
// Index candidates by the decoder's one-based line and rune column.
func flowNotes(source string) map[[2]int]string {
	notes := make(map[[2]int]string)
	if !strings.Contains(source, "#") || !flowNote.MatchString(source) {
		return notes
	}
	breaks := strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")
	for i, line := range strings.Split(breaks.Replace(source), "\n") {
		column := 1
		for match := flowNote.FindStringIndex(line); match != nil; match = flowNote.FindStringIndex(line) {
			column += utf8.RuneCountInString(line[:match[0]])
			notes[[2]int{i + 1, column}] = line[match[1]-1:]
			column += match[1] - match[0] // the opener is ASCII
			line = line[match[1]:]
		}
	}
	return notes
}

func readDocument(source string) (*yaml.Node, error) {
	dec := yaml.NewDecoder(strings.NewReader(source))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, model.Problem("profileMapping")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, model.Problem("profileMultiDocument")
	}
	var notes map[[2]int]string
	var recovered []string
	count := 0
	var validate func(*yaml.Node, int) error
	validate = func(n *yaml.Node, depth int) error {
		count++
		if depth > 80 || count > 30000 {
			return model.Problem("profileComplex")
		}
		if n.Kind == yaml.AliasNode || n.Anchor != "" {
			return model.Problem("profileAnchors")
		}
		// Accept only actual collection openers, never text in a scalar.
		if n.Style&yaml.FlowStyle != 0 {
			if notes == nil {
				notes = flowNotes(source)
			}
			if note := notes[[2]int{n.Line, n.Column}]; note != "" {
				recovered = append(recovered, note)
			}
		}
		if n.Kind == yaml.MappingNode {
			seen := map[string]bool{}
			for i := 0; i < len(n.Content); i += 2 {
				k := n.Content[i]
				if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || seen[k.Value] {
					return model.Problem("profileMappingKeys")
				}
				seen[k.Value] = true
			}
		}
		for _, child := range n.Content {
			if err := validate(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := validate(doc.Content[0], 0); err != nil {
		return nil, err
	}
	// The encoder can drop comments on empty or nested collections.
	if len(recovered) != 0 {
		if doc.HeadComment != "" {
			recovered = append(recovered, doc.HeadComment)
		}
		doc.HeadComment = strings.Join(recovered, "\n")
	}
	return &doc, nil
}

func lookup(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func put(n *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			previous := n.Content[i+1]
			value.HeadComment, value.LineComment, value.FootComment = previous.HeadComment, previous.LineComment, previous.FootComment
			if previous.Kind == yaml.SequenceNode && value.Kind == yaml.SequenceNode {
				retainListNotes(n.Content[i], previous, value)
			}
			if value.Style&yaml.FlowStyle == 0 {
				blockStyle(value)
			}
			n.Content[i+1] = value
			return
		}
	}
	n.Content = append(n.Content, scalar(key), value)
}

func scalar(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }
func value(n *yaml.Node) string {
	if n != nil && n.Kind == yaml.ScalarNode && n.Tag != "!!null" {
		return n.Value
	}
	return ""
}
func get(n *yaml.Node, key string) string { return value(lookup(n, key)) }
func set(n *yaml.Node, key, val string)   { put(n, key, scalar(val)) }
func unset(n *yaml.Node, key string) {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			removePair(n, i)
			return
		}
	}
}

func appendNotes(notes []string, entries ...*yaml.Node) []string {
	for _, entry := range entries {
		for _, comment := range []string{entry.HeadComment, entry.LineComment, entry.FootComment} {
			if comment != "" {
				notes = append(notes, comment)
			}
		}
		notes = appendNotes(notes, entry.Content...)
	}
	return notes
}

// Keep notes on matching values after a reorder. Notes on deleted items
// remain next to the list key.
func retainListNotes(key, previous, next *yaml.Node) {
	next.Style |= previous.Style & yaml.FlowStyle
	positions := make(map[string][]int)
	for i, item := range next.Content {
		positions[item.Value] = append(positions[item.Value], i)
	}
	var notes []string
	for _, item := range previous.Content {
		indices := positions[item.Value]
		if len(indices) != 0 && item.Tag == "!!str" {
			next.Content[indices[0]] = item
			positions[item.Value] = indices[1:]
		} else {
			notes = appendNotes(notes, item)
		}
	}
	if len(notes) > 0 {
		if key.HeadComment != "" {
			key.HeadComment += "\n"
		}
		key.HeadComment += strings.Join(notes, "\n")
	}
}

// YAML attaches standalone notes to the following key and inline notes to
// its value. Leave both at the same position when clearing a form field.
func removePair(n *yaml.Node, i int) {
	notes := appendNotes(nil, n.Content[i:i+2]...)
	n.Content = append(n.Content[:i], n.Content[i+2:]...)
	if len(notes) == 0 {
		return
	}
	target := &n.FootComment
	if i < len(n.Content) {
		target = &n.Content[i].HeadComment
	}
	if *target != "" {
		notes = append(notes, *target)
	}
	*target = strings.Join(notes, "\n")
}

func listNode(s []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, v := range s {
		n.Content = append(n.Content, scalar(v))
	}
	return n
}
func list(n *yaml.Node) []string {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.ScalarNode {
		return splitList(value(n))
	}
	var out []string
	if n.Kind == yaml.SequenceNode {
		for _, item := range n.Content {
			if item.Kind == yaml.ScalarNode && item.Tag != "!!null" {
				out = append(out, value(item))
			}
		}
	}
	return out
}
func encodeDocument(doc *yaml.Node) (string, error) {
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", model.Problem("profileEncode")
	}
	if err := enc.Close(); err != nil {
		return "", model.Problem("profileEncode")
	}
	return out.String(), nil
}
func blockStyle(n *yaml.Node) {
	if n.Kind != yaml.MappingNode && n.Kind != yaml.SequenceNode {
		return
	}
	// The YAML encoder drops trailing comments on block collections.
	// A leading note on the first child can also replace the parent's.
	if n.LineComment != "" {
		head := &n.HeadComment
		if len(n.Content) != 0 && n.Content[0].HeadComment != "" {
			head = &n.Content[0].HeadComment
		}
		if *head != "" {
			*head += "\n"
		}
		*head += n.LineComment
		n.LineComment = ""
	}
	n.Style &^= yaml.FlowStyle
}

func clearFlow(n *yaml.Node) {
	blockStyle(n)
	for _, child := range n.Content {
		clearFlow(child)
	}
}

func expandOutboundSettings(root, outbounds *yaml.Node) bool {
	changed := false
	for _, outbound := range outbounds.Content {
		settings := lookup(outbound, "settings")
		if settings == nil || settings.Kind != yaml.MappingNode || settings.Style&yaml.FlowStyle == 0 || len(settings.Content) == 0 {
			continue
		}
		// A block mapping cannot be nested inside a flow collection.
		blockStyle(root)
		blockStyle(outbounds)
		blockStyle(outbound)
		clearFlow(settings)
		changed = true
	}
	return changed
}
func validXHTTPMode(mode string) bool {
	switch mode {
	case "auto", "packet-up", "stream-up", "stream-one":
		return true
	}
	return false
}

func parseYAML(name, source string, mode parseMode) (model.Profile, error) {
	doc, err := readDocument(source)
	if err != nil {
		return model.Profile{}, err
	}
	root := doc.Content[0]
	p := newProfile(name)
	outbounds := lookup(root, "outbounds")
	if outbounds == nil || outbounds.Kind != yaml.SequenceNode || len(outbounds.Content) == 0 {
		return model.Profile{}, model.Problem("profileOutboundsEmpty")
	}
	first := outbounds.Content[0]
	if first.Kind != yaml.MappingNode {
		return model.Profile{}, model.Problem("profileFirstOutbound")
	}
	protocol := get(first, "protocol")
	p.Kind = "xray"
	if len(outbounds.Content) == 1 && protocol == "socks" {
		p.Kind = "socks5"
	}
	// Serialize before takeDirectives removes Tungsten comments from the tree.
	p.Source = source
	isJSON := json.Valid([]byte(source))
	if isJSON {
		clearFlow(doc)
	}
	if isJSON || (mode == imported && expandOutboundSettings(root, outbounds)) {
		p.Source, err = encodeDocument(doc)
		if err != nil {
			return model.Profile{}, err
		}
	}
	readXFields(&p, first)
	directives, err := takeDirectives(doc)
	if err != nil {
		return model.Profile{}, err
	}
	p.Options.Rules.Nets = nil
	blocked, err := readDirectives(&p, directives)
	if err != nil {
		return model.Profile{}, err
	}
	// In 0.1.0 a missing or empty proxy list meant all destinations. Make
	// that choice explicit on read without appending defaults to a subnet.
	var defaults []directive
	if len(p.Options.Rules.Nets) == 0 {
		if mode == edited {
			return model.Profile{}, model.Problem("networksRequired")
		}
		p.Options.Rules.Nets = model.DefaultRules().Nets
		defaults = append(defaults, directive{"AllowedIPs", joinList(p.Options.Rules.Nets)})
	}
	if mode == imported && p.Fields["DNS"] == "" {
		p.Fields["DNS"] = DefaultProxyDNS
		defaults = append(defaults, directive{"DNS", DefaultProxyDNS})
	}
	if len(defaults) != 0 {
		updated, err := fillDirectives(p.Source, doc, directives, defaults)
		// Keep a full-size legacy document readable even when its explicit
		// header only fits after the next edit.
		if err != nil && mode != stored {
			return model.Profile{}, err
		}
		if err == nil && (mode != stored || len(updated) <= maxSource) {
			p.Source = updated
		}
	}
	if len(p.Source) > maxSource {
		return model.Profile{}, model.Problem("profileTooLarge")
	}
	if p.Kind == "socks5" && (len(outbounds.Content) != 1 || protocol != "socks") {
		return model.Profile{}, model.Problem("profileSocksOnly")
	}
	if len(outbounds.Content) > 1 {
		warning(&p, model.Problem("profileMultipleOutbounds"))
	}
	if _, ok := protocolSettings[protocol]; !ok {
		blocked = true
		warning(&p, model.Problem("profileFirstProtocol"))
	}
	if protocol == "socks" && p.Fields["Password"] != "" && p.Fields["Username"] == "" {
		blocked = true
		warning(&p, model.Problem("profileSocksUsername"))
	}
	if settings := lookup(first, "settings"); settings != nil {
		for _, key := range []string{"vnext", "servers"} {
			if lookup(settings, key) != nil {
				blocked = true
				warning(&p, model.Problem("profileLegacySettings", key))
			}
		}
		if id := get(settings, "alterId"); id != "" && id != "0" {
			blocked = true
			warning(&p, model.Problem("profileAlterIDUnsupported"))
		}
	}
	for i := 0; i < len(root.Content); i += 2 {
		key, val := root.Content[i].Value, root.Content[i+1]
		switch key {
		case "outbounds":
		case "inbounds":
			if !safeLocalInbounds(val) {
				blocked = true
				warning(&p, model.Problem("profileInbounds"))
			} else if len(val.Content) > 0 {
				warning(&p, model.Problem("profileLocalInbounds"))
			}
		case "routing", "dns", "policy", "observatory", "burstObservatory", "reverse", "api", "stats", "fakedns", "transport":
			blocked = true
			warning(&p, model.Problem("profileIgnoredSection", key))
		default:
			// Unknown top-level options can change engine behavior.
			blocked = true
			warning(&p, model.Problem("profileUnknownSection", strconv.Itoa(root.Content[i].Line)))
		}
	}
	if !blocked {
		var native any
		if err := outbounds.Decode(&native); err != nil {
			return model.Profile{}, model.Problem("profileOutboundData")
		}
		data, err := json.Marshal(map[string]any{"outbounds": native})
		if err != nil {
			return model.Profile{}, model.Problem("profileOutboundEncode")
		}
		p.Native = string(data)
	}
	return p, nil
}

// A block scalar can contain a literal copy of the directive. In that case
// label each candidate in a temporary copy and let the YAML parser identify
// the comment. Re-encoding the entire document could exceed the size limit.
var fallbackComment = regexp.MustCompile(wtPrefix + `[^#=\r\n]*=[^#=\r\n]*?fallback`)

func replaceProxyFallback(source string) (string, error) {
	matches := fallbackComment.FindAllStringIndex(source, -1)
	replace := func(end int) string { return source[:end-len("fallback")] + "block" + source[end:] }
	if len(matches) == 1 {
		return replace(matches[0][1]), nil
	}
	tagged := []byte(source)
	offsets := make(map[string]int, len(matches))
	for _, match := range matches {
		end := match[1]
		label := fmt.Sprintf("%08d", end)
		offsets[label] = end
		copy(tagged[end-len("fallback"):end], label)
	}
	doc, err := readDocument(string(tagged))
	if err != nil {
		return "", err
	}
	lines, err := takeDirectives(doc)
	if err != nil {
		return "", err
	}
	for _, d := range lines {
		if end, ok := offsets[d.val]; ok && strings.ToLower(d.key) == "onfailure" {
			return replace(end), nil
		}
	}
	return "", model.Problem("profileDirective")
}

// Preserve the original YAML and other directives, including explicit
// empty DNS and quoted application names, when migrating old networks.
func fillDirectives(source string, doc *yaml.Node, original, defaults []directive) (string, error) {
	newline := "\n"
	if strings.Contains(source, "\r\n") {
		newline = "\r\n"
	}
	for _, d := range defaults {
		i := slices.IndexFunc(original, func(old directive) bool { return strings.EqualFold(old.key, d.key) })
		if i < 0 {
			source = wtPrefix + d.key + " = " + d.val + newline + source
			continue
		}
		key := original[i].key
		if strings.Count(source, key) == 1 {
			at := strings.Index(source, key) + len(key)
			end := strings.IndexAny(source[at:], "\r\n\u0085\u2028\u2029")
			if end < 0 {
				end = len(source) - at
			}
			source = source[:at] + " = " + d.val + source[at+end:]
			continue
		}
		// The same text can occur inside a scalar. Rebuild the header
		// from actual comments rather than editing the wrong occurrence.
		body, err := encodeDocument(doc)
		if err != nil {
			return "", err
		}
		var out strings.Builder
		for _, old := range original {
			if !slices.ContainsFunc(defaults, func(v directive) bool { return strings.EqualFold(old.key, v.key) }) {
				fmt.Fprintf(&out, "%s%s = %s\n", wtPrefix, old.key, old.val)
			}
		}
		for _, v := range defaults {
			fmt.Fprintf(&out, "%s%s = %s\n", wtPrefix, v.key, v.val)
		}
		return out.String() + body, nil
	}
	return source, nil
}

func safeLocalInbounds(n *yaml.Node) bool {
	if n.Kind != yaml.SequenceNode {
		return false
	}
	for _, item := range n.Content {
		if item.Kind != yaml.MappingNode {
			return false
		}
		proto, host := get(item, "protocol"), get(item, "listen")
		if (proto != "socks" && proto != "http") || (host != "127.0.0.1" && host != "::1" && host != "localhost") {
			return false
		}
		if sniff := lookup(item, "sniffing"); sniff != nil && (sniff.Kind != yaml.MappingNode || get(sniff, "enabled") != "false") {
			return false
		}
	}
	return true
}

// Read actual YAML comments, never lines from a quoted or block scalar.
// Remove directives from the working tree so a form edit writes them only once.
func takeDirectives(doc *yaml.Node) ([]directive, error) {
	var out []directive
	seen := map[string]bool{}
	var walk func(*yaml.Node) error
	walk = func(n *yaml.Node) error {
		for _, comment := range []*string{&n.HeadComment, &n.LineComment, &n.FootComment} {
			if !strings.Contains(*comment, wtPrefix) {
				continue
			}
			var keep []string
			for _, line := range strings.Split(*comment, "\n") {
				text, ok := strings.CutPrefix(strings.TrimSpace(line), wtPrefix)
				if !ok {
					keep = append(keep, line)
					continue
				}
				key, val, ok := strings.Cut(text, "=")
				key = strings.TrimSpace(key)
				lower := strings.ToLower(key)
				if !ok || key == "" || strings.ContainsAny(key, " \t#") || seen[lower] {
					return model.Problem("profileDirective")
				}
				seen[lower] = true
				out = append(out, directive{key, strings.TrimSpace(val)})
			}
			*comment = strings.Join(keep, "\n")
		}
		for _, c := range n.Content {
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	err := walk(doc)
	return out, err
}

const proxyDirectives = "DNS " + scriptNames

var proxyFieldNames = strings.Fields(proxyDirectives)
var proxyFields = keySet(proxyDirectives)

func readDirectives(p *model.Profile, lines []directive) (bool, error) {
	blocked := false
	for i, d := range lines {
		key := strings.ToLower(d.key)
		switch {
		case key == "kind":
			if d.val != "socks5" && d.val != "xray" {
				return false, model.Problem("profileKind")
			}
			p.Kind = d.val
		case optionKeys[key] != "":
			if key == "onfailure" && d.val == "fallback" {
				source, err := replaceProxyFallback(p.Source)
				if err != nil {
					return false, err
				}
				p.Source = source
				d.val = "block"
				lines[i] = d
			}
			if err := readOption(&p.Options, optionKeys[key], d.val); err != nil {
				return false, err
			}
		case proxyFields[key] != "":
			if d.val != "" || key == "dns" {
				p.Fields[proxyFields[key]] = d.val
			}
		case key == "unhandled":
			var unknown map[string]string
			if json.Unmarshal([]byte(d.val), &unknown) != nil || len(unknown) == 0 {
				return false, model.Problem("profileUnhandled")
			}
			warning(p, model.Problem("profileLinkUnhandled"))
			network := p.Fields["Network"]
			if len(unknown) != 1 || unknown["headerType"] != "none" || (network != "" && network != "tcp" && network != "raw") {
				blocked = true
			}
		default:
			blocked = true
			warning(p, model.Problem("profileUnknownDirective", strconv.Itoa(i+1)))
		}
	}
	return blocked, nil
}

func encodeProxy(p model.Profile, doc *yaml.Node, original []directive) (string, error) {
	opts, err := optionDirectives(p.Options)
	if err != nil {
		return "", err
	}
	lines := append([]directive{{"Kind", p.Kind}}, opts...)
	for _, key := range proxyFieldNames {
		lines = append(lines, directive{key, p.Fields[key]})
	}
	var out strings.Builder
	for _, d := range lines {
		if d.val == "" {
			continue
		}
		if !safeLine(d.val) || strings.TrimSpace(d.val) != d.val || strings.ContainsAny(d.val, "\u0085\u2028\u2029") {
			return "", model.Problem("profileDirectiveValue", d.key)
		}
		fmt.Fprintf(&out, "%s%s = %s\n", wtPrefix, d.key, d.val)
	}
	// Keep unhandled link parameters and unknown directives across edits.
	for _, d := range original {
		key := strings.ToLower(d.key)
		if key != "kind" && optionKeys[key] == "" && proxyFields[key] == "" {
			fmt.Fprintf(&out, "%s%s = %s\n", wtPrefix, d.key, d.val)
		}
	}
	body, err := encodeDocument(doc)
	if err != nil {
		return "", err
	}
	return out.String() + body, nil
}

// Use the same keys to display, validate and edit protocol settings. A key
// belonging to another protocol stays in Source and never fills a control.
type outboundField struct{ field, key string }

var protocolSettings = map[string][]outboundField{
	"vless":       {{"UUID", "id"}, {"Flow", "flow"}, {"Encryption", "encryption"}},
	"vmess":       {{"UUID", "id"}, {"Encryption", "security"}, {"AlterID", "alterId"}},
	"trojan":      {{"Password", "password"}},
	"shadowsocks": {{"Password", "password"}, {"Method", "method"}},
	"socks":       {{"Username", "user"}, {"Password", "pass"}},
}

var xFields = []string{
	"Protocol", "Server", "Port", "Network", "Security", "Path", "Host", "ServiceName",
	"XHTTPMode", "GRPCAuthority", "GRPCMode",
}

// An empty mode applies to both TLS and REALITY. Only controls available
// in the form are needed when switching to an inactive section.
var securityFields = []struct {
	field, key, mode string
	control          bool
}{
	{"ServerName", "serverName", "", true},
	{"Fingerprint", "fingerprint", "", true},
	{"ALPN", "alpn", "tls", true},
	{"PinnedPeerCertSHA256", "pinnedPeerCertSha256", "tls", false},
	{"VerifyPeerCertByName", "verifyPeerCertByName", "tls", false},
	{"PublicKey", "publicKey", "reality", true},
	{"ShortID", "shortId", "reality", true},
	{"SpiderX", "spiderX", "reality", false},
	{"MLDSA65Verify", "mldsa65Verify", "reality", false},
}

func networkName(s string) string {
	switch name := strings.ToLower(s); name {
	case "websocket":
		return "ws"
	default:
		return name
	}
}

// Xray's StreamConfig.Build gives a non-null method precedence over
// network, and xhttpSettings precedence over splithttpSettings regardless
// of the selected spelling. Apply these rules on both reads and edits.
func networkKey(stream *yaml.Node) string {
	if method := lookup(stream, "method"); method != nil && method.Tag != "!!null" {
		return "method"
	}
	return "network"
}

func transportMode(network string) string {
	if network == "splithttp" {
		return "xhttp"
	}
	return network
}

func sectionKey(stream *yaml.Node, mode string) string {
	if mode == "xhttp" {
		x, split := lookup(stream, "xhttpSettings"), lookup(stream, "splithttpSettings")
		if (x == nil || x.Tag == "!!null") && split != nil && split.Tag != "!!null" {
			return "splithttpSettings"
		}
	}
	return mode + "Settings"
}

func readXFields(p *model.Profile, outbound *yaml.Node) {
	p.Fields["Protocol"] = get(outbound, "protocol")
	settings := lookup(outbound, "settings")
	p.Fields["Server"] = get(settings, "address")
	p.Fields["Port"] = get(settings, "port")
	for _, spec := range protocolSettings[p.Fields["Protocol"]] {
		if s := get(settings, spec.key); s != "" {
			p.Fields[spec.field] = s
		}
	}
	// Show the integer the YAML decoder actually sends to the engine,
	// including when a source document uses octal or hex notation.
	if port := lookup(settings, "port"); port != nil && port.Tag == "!!int" {
		var number int
		if err := port.Decode(&number); err == nil {
			p.Fields["Port"] = strconv.Itoa(number)
		}
	}
	stream := lookup(outbound, "streamSettings")
	network := networkName(get(stream, networkKey(stream)))
	if network != "" {
		p.Fields["Network"] = network
	}
	security := strings.ToLower(get(stream, "security"))
	if security != "" {
		p.Fields["Security"] = security
	}
	for _, mode := range []string{"ws", "xhttp", "httpupgrade", "grpc", "tls", "reality"} {
		settings := lookup(stream, sectionKey(stream, mode))
		if settings == nil || settings.Kind != yaml.MappingNode {
			continue
		}
		active := mode == transportMode(network)
		if mode == "tls" || mode == "reality" {
			active = mode == security
		}
		fields := p.Fields
		if !active {
			if p.Sections == nil {
				p.Sections = make(map[string]map[string]string)
			}
			// A configured empty section differs from an absent one. Only
			// the latter inherits shared controls from the previous mode.
			fields = make(map[string]string)
			p.Sections[mode] = fields
		}
		readSection(fields, mode, settings, active)
	}
}

func readSection(fields map[string]string, mode string, settings *yaml.Node, active bool) {
	add := func(field, val string) {
		if val != "" {
			fields[field] = val
		}
	}
	switch mode {
	case "tls", "reality":
		for _, spec := range securityFields {
			if spec.mode != "" && spec.mode != mode || !active && !spec.control {
				continue
			}
			if spec.field == "ALPN" {
				add(spec.field, joinList(list(lookup(settings, spec.key))))
			} else {
				add(spec.field, get(settings, spec.key))
			}
		}
		if mode == "reality" {
			// A nonempty password overrides publicKey in Xray.
			add("PublicKey", get(settings, "password"))
		}
	case "grpc":
		add("ServiceName", get(settings, "serviceName"))
		if active {
			add("GRPCAuthority", get(settings, "authority"))
			switch get(settings, "multiMode") {
			case "true":
				fields["GRPCMode"] = "multi"
			case "false":
				fields["GRPCMode"] = "gun"
			}
		}
	case "ws", "xhttp", "httpupgrade":
		add("Path", get(settings, "path"))
		add("Host", get(settings, "host"))
		if mode == "xhttp" && active {
			add("XHTTPMode", get(settings, "mode"))
		}
		if mode == "ws" && fields["Host"] == "" {
			if headers := lookup(settings, "headers"); headers != nil && headers.Kind == yaml.MappingNode {
				for i := 0; i < len(headers.Content); i += 2 {
					if strings.EqualFold(headers.Content[i].Value, "host") {
						add("Host", value(headers.Content[i+1]))
					}
				}
			}
		}
	}
}

// Empty YAML sections are null until populated. Never replace a scalar
// or sequence carrying actual data with an object from the form.
func setPath(n *yaml.Node, path []string, val *yaml.Node) error {
	for _, key := range path[:len(path)-1] {
		next := lookup(n, key)
		if next == nil || next.Tag == "!!null" {
			if val == nil {
				return nil
			}
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			put(n, key, next)
		} else if next.Kind != yaml.MappingNode {
			return model.Problem("profileFieldMapping", key)
		}
		n = next
	}
	key := path[len(path)-1]
	if val == nil {
		unset(n, key)
	} else {
		put(n, key, val)
	}
	return nil
}

// ValidateEndpoint checks a submitted SOCKS endpoint without making damaged
// documents unreadable in the store. Xray accepts zero as a SOCKS port.
func ValidateEndpoint(p model.Profile) error {
	if p.Kind != "socks5" && p.Fields["Protocol"] != "socks" {
		return nil
	}
	_, err := proxyEndpoint(p)
	return err
}

func proxyEndpoint(p model.Profile) (int, error) {
	if p.Fields["Server"] == "" {
		return 0, model.Problem("profileServerRequired")
	}
	port, err := strconv.Atoi(p.Fields["Port"])
	if err != nil || port < 1 || port > 65535 {
		return 0, model.Problem("profilePort")
	}
	return port, nil
}

func renderYAML(p, old model.Profile) (string, error) {
	source := p.Source
	if source == "" {
		source = "outbounds:\n  - protocol: socks\n"
	}
	doc, err := readDocument(source)
	if err != nil {
		return "", err
	}
	original, err := takeDirectives(doc)
	if err != nil {
		return "", err
	}
	root := doc.Content[0]
	outbounds := lookup(root, "outbounds")
	if outbounds == nil || outbounds.Kind != yaml.SequenceNode || len(outbounds.Content) == 0 || outbounds.Content[0].Kind != yaml.MappingNode {
		return "", model.Problem("profileOutbound")
	}
	first := outbounds.Content[0]
	if p.Kind == "socks5" {
		p.Fields = cloneFields(p.Fields)
		p.Fields["Protocol"] = "socks"
	}
	protocol := p.Fields["Protocol"]
	if _, ok := protocolSettings[protocol]; !ok {
		return "", model.Problem("profileProtocol")
	}
	if protocol == "socks" && p.Fields["Password"] != "" && p.Fields["Username"] == "" {
		return "", model.Problem("profileSocksUsername")
	}
	if p.Source != "" && protocol != old.Fields["Protocol"] {
		return "", model.Problem("profileProtocolChange")
	}
	port, err := proxyEndpoint(p)
	if err != nil {
		return "", err
	}
	if n := p.Fields["AlterID"]; n != "" {
		v, err := strconv.Atoi(n)
		if err != nil || v < 0 {
			return "", model.Problem("profileAlterID")
		}
		if v != 0 {
			return "", model.Problem("profileAlterIDUnsupported")
		}
	}
	known := map[string]bool{}
	for _, spec := range protocolSettings[protocol] {
		known[spec.field] = true
	}
	for _, field := range xFields {
		known[field] = true
	}
	for _, spec := range securityFields {
		known[spec.field] = true
	}
	for _, field := range proxyFieldNames {
		known[field] = true
	}
	for key, val := range p.Fields {
		if !known[key] {
			return "", model.Problem("profileProtocolField")
		}
		if len(val) > maxSource || strings.ContainsRune(val, '\x00') {
			return "", model.Problem("profileField", key)
		}
	}
	changed := func(key string) bool { return p.Source == "" || p.Fields[key] != old.Fields[key] }
	write := func(path []string, val *yaml.Node) error { return setPath(first, path, val) }
	if changed("Protocol") {
		set(first, "protocol", protocol)
	}
	if changed("Server") {
		if err := write([]string{"settings", "address"}, scalar(p.Fields["Server"])); err != nil {
			return "", err
		}
	}
	if changed("Port") {
		// Form and URI ports are decimal. A leading zero in an unquoted
		// YAML integer would select octal notation.
		number := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(port)}
		if err := write([]string{"settings", "port"}, number); err != nil {
			return "", err
		}
	}
	for _, spec := range protocolSettings[protocol] {
		if !changed(spec.field) {
			continue
		}
		val := optionalScalar(p.Fields[spec.field])
		if spec.field == "AlterID" && val != nil {
			val = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "0"}
		}
		if err := write([]string{"settings", spec.key}, val); err != nil {
			return "", err
		}
	}
	if protocol == "vless" && p.Source == "" && p.Fields["Encryption"] == "" {
		if err := write([]string{"settings", "encryption"}, scalar("none")); err != nil {
			return "", err
		}
	}
	if err := writeStream(first, p, old); err != nil {
		return "", err
	}
	return encodeProxy(p, doc, original)
}

func optionalScalar(s string) *yaml.Node {
	if s == "" {
		return nil
	}
	return scalar(s)
}

func writeStream(first *yaml.Node, p, old model.Profile) error {
	stream := lookup(first, "streamSettings")
	if network := p.Fields["Network"]; network != old.Fields["Network"] {
		key := networkKey(stream)
		if key == "method" && network == "" {
			// Removing only the override would reactivate the old network.
			unset(stream, "network")
		}
		if err := setPath(first, []string{"streamSettings", key}, optionalScalar(network)); err != nil {
			return err
		}
	}
	security := p.Fields["Security"]
	if security != old.Fields["Security"] {
		if err := setPath(first, []string{"streamSettings", "security"}, optionalScalar(security)); err != nil {
			return err
		}
	}

	// Compare a switch with the target section parsed from Source. An
	// omitted control preserves that section, an explicit empty one clears it.
	edited := func(field, mode, previous string) bool {
		val, supplied := p.Fields[field]
		if mode == previous {
			return val != old.Fields[field]
		}
		return supplied && val != old.Sections[mode][field]
	}
	write := func(section, key string, val *yaml.Node) error {
		return setPath(first, []string{"streamSettings", section, key}, val)
	}
	for _, spec := range securityFields {
		field, key := spec.field, spec.key
		s := p.Fields[field]
		if security != "tls" && security != "reality" || spec.mode != "" && spec.mode != security {
			if s != "" && s != old.Fields[field] {
				return model.Problem("profileSecurityField", field)
			}
			continue
		}
		if !edited(field, security, old.Fields["Security"]) {
			continue
		}
		settings := lookup(stream, security+"Settings")
		if field == "PublicKey" && lookup(settings, "password") != nil {
			key = "password"
			// Avoid falling back to a second key after a clear.
			unset(settings, "publicKey")
		}
		val := optionalScalar(s)
		if field == "ALPN" && s != "" {
			val = listNode(splitList(s))
		}
		if err := write(security+"Settings", key, val); err != nil {
			return err
		}
	}

	network := transportMode(p.Fields["Network"])
	previous := transportMode(old.Fields["Network"])
	transport := sectionKey(stream, network)
	if mode := p.Fields["XHTTPMode"]; mode != old.Fields["XHTTPMode"] && mode != "" && network != "xhttp" {
		return model.Problem("profileXHTTPNetwork")
	}
	if network != "grpc" {
		for _, field := range []string{"GRPCAuthority", "GRPCMode"} {
			if s := p.Fields[field]; s != "" && s != old.Fields[field] {
				return model.Problem("profileGRPCNetwork")
			}
		}
	}
	switch network {
	case "ws", "xhttp", "httpupgrade":
		if network == "xhttp" && edited("XHTTPMode", network, previous) {
			mode := p.Fields["XHTTPMode"]
			if mode != "" && !validXHTTPMode(mode) {
				return model.Problem("profileXHTTPMode")
			}
			if err := write(transport, "mode", optionalScalar(mode)); err != nil {
				return err
			}
		}
		if edited("Path", network, previous) {
			if err := write(transport, "path", optionalScalar(p.Fields["Path"])); err != nil {
				return err
			}
		}
		if edited("Host", network, previous) {
			if network == "ws" {
				// A cleared host must not reactivate an old Host header.
				headers := lookup(lookup(stream, transport), "headers")
				if headers != nil && headers.Kind == yaml.MappingNode {
					for i := len(headers.Content) - 2; i >= 0; i -= 2 {
						if strings.EqualFold(headers.Content[i].Value, "host") {
							removePair(headers, i)
						}
					}
				}
			}
			if err := write(transport, "host", optionalScalar(p.Fields["Host"])); err != nil {
				return err
			}
		}
	case "grpc":
		for _, spec := range []struct{ field, key string }{
			{"ServiceName", "serviceName"}, {"GRPCAuthority", "authority"}, {"GRPCMode", "multiMode"},
		} {
			if !edited(spec.field, network, previous) {
				continue
			}
			s := p.Fields[spec.field]
			val := optionalScalar(s)
			if spec.field == "GRPCMode" && s != "" {
				if s != "multi" && s != "gun" {
					return model.Problem("profileGRPCMode")
				}
				val = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(s == "multi")}
			}
			if err := write(transport, spec.key, val); err != nil {
				return err
			}
		}
	}
	return nil
}

func cloneFields(fields map[string]string) map[string]string {
	copy := make(map[string]string, len(fields))
	for key, val := range fields {
		copy[key] = val
	}
	return copy
}
