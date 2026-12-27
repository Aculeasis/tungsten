// Package routing compiles profile-local policy without modifying Windows routes.
package routing

import (
	"errors"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"tungsten/internal/model"
)

type Policy struct {
	ID, Name, Failure  string
	Resolvers          []netip.Addr
	apps, excludedApps []string
	nets, excludedNets []netip.Prefix
	included, excluded ruleIndex
	bypass             bool
	listenPort         uint16
}
type Candidate struct {
	Policy *Policy
	Failed bool
}
type Result struct {
	ID    string
	Block bool
}

func Effective(p model.Profile, s model.Settings) model.Rules {
	if p.Options.Local {
		return p.Options.Rules
	}
	if s.Global {
		return s.Rules
	}
	return model.Rules{}
}

func normalize(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "/", "\\"))
	if s == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(s))
}
func apps(list []string) ([]string, error) {
	var out []string
	for _, s := range list {
		v := normalize(s)
		if v == "" || v == "." || strings.ContainsAny(v, "\x00*?<>\r\n\"|") {
			return nil, errors.New("Укажите имя приложения, путь к программе или папку")
		}
		if !strings.Contains(v, "\\") {
			v = strings.TrimSuffix(v, ".exe")
		}
		if v == "" {
			return nil, errors.New("Пустое имя приложения")
		}
		out = append(out, v)
	}
	return out, nil
}
func nets(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range list {
		s = strings.TrimSpace(s)
		if ip, e := netip.ParseAddr(s); e == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil || p.Addr().Is4In6() {
			return nil, errors.New("Ожидается IPv4, IPv6 или сеть CIDR")
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func ValidateRules(r model.Rules) error {
	for _, l := range [][]string{r.Apps, r.ExcludeApps} {
		if _, e := apps(l); e != nil {
			return e
		}
	}
	for _, l := range [][]string{r.Nets, r.ExcludeNets} {
		if _, e := nets(l); e != nil {
			return e
		}
	}
	return nil
}

func Compile(p model.Profile, s model.Settings) (*Policy, error) {
	r := Effective(p, s)
	q := &Policy{ID: p.ID, Name: model.ProfileLabel(p.Name, p.Kind), Failure: p.Options.OnFailure, bypass: s.BypassLAN}
	if port := strings.TrimSpace(p.Fields["ListenPort"]); port != "" && (p.Kind == "awg" || p.Kind == "wg") {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return nil, errors.New("ListenPort должен быть целым числом от 0 до 65535")
		}
		q.listenPort = uint16(n)
	}
	if q.Failure == "" || q.Failure == "inherit" {
		q.Failure = s.OnFailure
	}
	if !model.ValidFailure(q.Failure) {
		return nil, errors.New("Недопустимый режим при обрыве")
	}
	switch p.Options.BypassLAN {
	case "on":
		q.bypass = true
	case "off":
		q.bypass = false
	case "", "inherit":
	default:
		return nil, errors.New("Недопустимый режим LAN")
	}
	var err error
	if q.apps, err = apps(r.Apps); err != nil {
		return nil, err
	}
	if q.excludedApps, err = apps(r.ExcludeApps); err != nil {
		return nil, err
	}
	if q.nets, err = nets(r.Nets); err != nil {
		return nil, err
	}
	if q.excludedNets, err = nets(r.ExcludeNets); err != nil {
		return nil, err
	}
	q.included = makeIndex(q.apps, q.nets)
	q.excluded = makeIndex(q.excludedApps, q.excludedNets)
	for _, str := range strings.Split(p.Fields["DNS"], ",") {
		if strings.TrimSpace(str) == "" {
			continue
		}
		ip, e := netip.ParseAddr(strings.TrimSpace(str))
		if e != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			return nil, errors.New("DNS должен быть IP-адресом")
		}
		q.Resolvers = append(q.Resolvers, ip.Unmap())
	}
	return q, nil
}

func (q *Policy) Restricted() bool {
	if len(q.apps)+len(q.excludedApps)+len(q.excludedNets) > 0 {
		return true
	}
	return !q.unrestrictedNets()
}

// Restricted only classifies the summary of a saved profile. There is no
// need to construct process and network indexes for every inactive entry.
func Restricted(r model.Rules) bool {
	if len(r.Apps)+len(r.ExcludeApps)+len(r.ExcludeNets) > 0 {
		return true
	}
	if len(r.Nets) == 0 {
		return false
	}
	var v4, v6 bool
	for _, s := range r.Nets {
		if p, e := netip.ParsePrefix(strings.TrimSpace(s)); e == nil && p.Bits() == 0 {
			if p.Addr().Is4() {
				v4 = true
			} else {
				v6 = true
			}
			if v4 && v6 {
				return false
			}
		}
	}
	return true
}

func (q *Policy) unrestrictedNets() bool {
	if len(q.nets) == 0 {
		return true
	}
	var v4, v6 bool
	for _, p := range q.nets {
		if p.Bits() == 0 {
			if p.Addr().Is4() {
				v4 = true
			} else {
				v6 = true
			}
		}
	}
	return v4 && v6
}

// Check compares equal positive claims, even in otherwise different lists.
// An empty allow-list represents a wildcard. An excluded claim never matches.
func Check(list []*Policy) error {
	if len(list) > model.MaxActive {
		return model.Problem("profileLimit")
	}
	for i, x := range list {
		for _, y := range list[:i] {
			if x.ID == y.ID {
				return model.Problem("profileActive", x.Name)
			}
			if err := conflict(x, y); err != nil {
				return err
			}
		}
	}
	return nil
}

var any4 = netip.MustParsePrefix("0.0.0.0/0")
var any6 = netip.MustParsePrefix("::/0")
var shared = netip.MustParsePrefix("100.64.0.0/10")

func conflict(a, b *Policy) error {
	// All WG devices use independent network stacks but bind their
	// transport on the same host. Zero asks Windows for a free port.
	if a.listenPort != 0 && a.listenPort == b.listenPort {
		return model.Problem("conflictPort", b.Name, a.Name, strconv.Itoa(int(a.listenPort)))
	}
	var app string
	if len(a.apps) == 0 && len(b.apps) == 0 {
		app = "*"
	} else {
		seen := map[string]bool{}
		for _, v := range a.apps {
			seen[v] = true
		}
		for _, v := range b.apps {
			if seen[v] && a.excluded.application(a.excludedApps, identify(v)) == 0 && b.excluded.application(b.excludedApps, identify(v)) == 0 {
				app = v
				break
			}
		}
	}
	if app == "" {
		return nil
	}
	claims := func(q *Policy) []netip.Prefix {
		if len(q.nets) == 0 {
			return []netip.Prefix{any4, any6}
		}
		return q.nets
	}
	seen := map[netip.Prefix]bool{}
	for _, p := range claims(a) {
		seen[p] = true
	}
	for _, p := range claims(b) {
		if !seen[p] || a.excludes(p) || b.excludes(p) {
			continue
		}
		if p.Bits() == 0 && app == "*" {
			return model.Problem("conflictDefault", b.Name, a.Name)
		}
		if p.Bits() == 0 {
			return model.Problem("conflictApp", b.Name, a.Name, app)
		}
		if app == "*" {
			return model.Problem("conflictNetwork", b.Name, a.Name, p.String())
		}
		return model.Problem("conflictAppNetwork", b.Name, a.Name, app, p.String())
	}
	return nil
}
func (q *Policy) excludes(p netip.Prefix) bool {
	if q.excluded.prefixes != nil {
		return q.excluded.filter(p.Addr(), p.Bits()) >= 0
	}
	for _, ex := range q.excludedNets {
		if ex.Bits() <= p.Bits() && ex.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

type executable struct{ path, base string }

func identify(s string) executable {
	if s == "" {
		return executable{}
	}
	// Windows already supplies an absolute image path. Clean only user-style
	// paths, then compare in-place instead of allocating a lowercase copy.
	if strings.Contains(s, "/") || strings.Contains(s, "\\.") {
		s = filepath.Clean(s)
	}
	base := filepath.Base(s)
	if len(base) > 4 && strings.EqualFold(base[len(base)-4:], ".exe") {
		base = base[:len(base)-4]
	}
	return executable{s, base}
}

func (idx *ruleIndex) application(list []string, app executable) int {
	if app.path == "" || len(list) == 0 {
		return 0
	}
	if idx.apps != nil {
		return idx.matchPath(app)
	}
	best := 0
	for _, pat := range list {
		score := 0
		dir := strings.TrimSuffix(pat, "\\")
		switch {
		case !strings.Contains(pat, "\\"):
			if strings.EqualFold(app.base, pat) {
				score = 1
			}
		case strings.EqualFold(app.path, pat):
			score = 1 << 20
		case len(app.path) > len(dir) && app.path[len(dir)] == '\\' && strings.EqualFold(app.path[:len(dir)], dir):
			score = 2 + len(pat)
		}
		if score > best {
			best = score
		}
	}
	return best
}
func (idx *ruleIndex) network(list []netip.Prefix, addr netip.Addr) int {
	if idx.prefixes != nil {
		return idx.filter(addr, 128)
	}
	best := -1
	for _, v := range list {
		if v.Bits() > best && v.Contains(addr) {
			best = v.Bits()
		}
	}
	return best
}

type rank struct{ class, subnet, app int }

func (a rank) higher(b rank) bool {
	if a.class != b.class {
		return a.class > b.class
	}
	if a.subnet != b.subnet {
		return a.subnet > b.subnet
	}
	return a.app > b.app
}

func localAddress(addr netip.Addr) bool {
	return addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || shared.Contains(addr)
}

func (q *Policy) rank(app executable, addr netip.Addr, localDNS bool) (rank, bool) {
	if len(q.excludedApps) != 0 && q.excluded.application(q.excludedApps, app) > 0 {
		return rank{}, false
	}
	// A redirected query never contacts the original LAN resolver. Keep
	// application and positive network rules, even for a query to the router.
	if !localDNS || len(q.Resolvers) == 0 {
		if q.bypass && localAddress(addr) || len(q.excludedNets) != 0 && q.excluded.network(q.excludedNets, addr) >= 0 {
			return rank{}, false
		}
	}
	as, ns := 0, 0
	if len(q.apps) > 0 {
		as = q.included.application(q.apps, app)
		if as == 0 {
			return rank{}, false
		}
	}
	if len(q.nets) > 0 {
		ns = q.included.network(q.nets, addr)
		if ns < 0 {
			return rank{}, false
		}
	}
	class := 0
	if as > 0 {
		class++
	}
	if ns > 0 {
		class += 2
	}
	return rank{class, ns, as}, true
}

func result(c Candidate) Result {
	if c.Failed {
		if c.Policy.Failure == "direct" {
			return Result{}
		}
		return Result{ID: c.Policy.ID, Block: true}
	}
	return Result{ID: c.Policy.ID}
}

// Select uses the specific route before considering its loss policy. Direct
// must not select a second profile. Fallback must re-evaluate the remainder.
func Select(cs []Candidate, app string, addr netip.Addr) Result {
	return selectRoute(cs, identify(app), addr.Unmap(), false)
}

func selectRoute(cs []Candidate, exe executable, addr netip.Addr, localDNS bool) Result {
	var winner Candidate
	var best rank
	for _, c := range cs {
		q := c.Policy
		if c.Failed && q.Failure == "fallback" {
			continue
		}
		k, ok := q.rank(exe, addr, localDNS)
		if ok && (winner.Policy == nil || k.higher(best) || (k == best && q.ID < winner.Policy.ID)) {
			winner = c
			best = k
		}
	}
	if winner.Policy == nil {
		return Result{}
	}
	return result(winner)
}

// DNS uses the socket owner's split rules. The Windows DNS Client hides
// the caller, so shared and unattributed queries use the first configured
// resolver list in saved profile order. Only fallback skips a failed owner.
func DNS(cs []Candidate, app string, addr netip.Addr) Result {
	exe := identify(app)
	addr = addr.Unmap()
	if app == "" || strings.EqualFold(exe.base, "svchost") {
		for _, c := range cs {
			if len(c.Policy.Resolvers) != 0 && !(c.Failed && c.Policy.Failure == "fallback") {
				return result(c)
			}
		}
	}
	return selectRoute(cs, exe, addr, localAddress(addr))
}
