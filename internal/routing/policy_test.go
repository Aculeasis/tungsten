package routing

import (
	"net/netip"
	"strings"
	"testing"
	"tungsten/internal/model"
)

func testPolicy(t *testing.T, id string, r model.Rules) *Policy {
	t.Helper()
	p := model.Profile{ID: id, Name: id, Options: model.DefaultOptions()}
	if r.Nets == nil {
		r.Nets = model.DefaultRules().Nets
	}
	p.Options.Rules = r
	q, e := Compile(p, model.DefaultSettings())
	if e != nil {
		t.Fatal(e)
	}
	return q
}
func TestRequiredNetworks(t *testing.T) {
	p := model.Profile{ID: "test", Options: model.DefaultOptions()}
	s := model.DefaultSettings()
	for _, local := range []bool{false, true} {
		p.Options.Local, s.Global = local, !local
		for _, missing := range [][]string{nil, {}} {
			p.Options.Rules.Nets, s.Rules.Nets = missing, missing
			if ValidateRules(s.Rules) == nil {
				t.Fatal("empty settings accepted")
			}
			if _, err := Compile(p, s); err == nil || model.UserMessage(err).Code != "networksRequired" {
				t.Fatal("an empty list became a wildcard", err)
			}
		}
	}
	p.Options.Local, s.Global = false, false
	q, err := Compile(p, s)
	if err != nil || q.Restricted() {
		t.Fatal("both rule sets disabled should leave the profile unrestricted", err)
	}
	for _, ip := range []string{"192.0.2.1", "2001:db8::1"} {
		if got := Select([]Candidate{{Policy: q}}, "demo", netip.MustParseAddr(ip)); got.ID != p.ID {
			t.Fatalf("no route for %s with rules disabled", ip)
		}
	}
}
func TestSelectionOrder(t *testing.T) {
	any := testPolicy(t, "all", model.Rules{})
	app := testPolicy(t, "xray", model.Rules{Apps: []string{"chrome.exe"}})
	network := testPolicy(t, "awg", model.Rules{Nets: []string{"10.0.0.0/8"}})
	narrow := testPolicy(t, "wg", model.Rules{Nets: []string{"10.1.0.0/16"}})
	joined := testPolicy(t, "both", model.Rules{Apps: []string{"chrome"}, Nets: []string{"10.0.0.0/8"}})
	check := func(cs []Candidate, name, addr, want string) {
		t.Helper()
		if got := Select(cs, name, netip.MustParseAddr(addr)); got.ID != want || got.Block {
			t.Errorf("%s %s got %+v want %s", name, addr, got, want)
		}
	}
	check([]Candidate{{Policy: app}, {Policy: network}}, "chrome", "10.0.0.1", "awg")
	mixed := []*Policy{any, network, app, narrow, joined}
	if e := Check(mixed); e != nil {
		t.Fatal(e)
	}
	var run func([]Candidate, []*Policy)
	run = func(cs []Candidate, left []*Policy) {
		if len(left) == 0 {
			check(cs, "C:\\Tools\\chrome.exe", "10.1.2.3", "both")
			check(cs, "C:\\Tools\\CHROME.EXE", "10.1.2.3", "wg")
			check(cs, "firefox", "10.1.2.3", "wg")
			check(cs, "firefox", "10.3.2.1", "awg")
			check(cs, "chrome.exe", "2001:db8::1", "xray")
			check(cs, "other", "192.0.2.5", "all")
			return
		}
		for i, q := range left {
			other := append([]*Policy{}, left[:i]...)
			other = append(other, left[i+1:]...)
			run(append(cs, Candidate{Policy: q}), other)
		}
	}
	run(nil, mixed)
}

func TestExclusionAndOutage(t *testing.T) {
	all := testPolicy(t, "awg", model.Rules{})
	q := testPolicy(t, "xray", model.Rules{Apps: []string{"chrome"}, ExcludeNets: []string{"10.0.0.0/8"}})
	cs := []Candidate{{Policy: q, Failed: true}, {Policy: all}}
	addr := netip.MustParseAddr("203.0.113.1")
	if g := Select(cs, "chrome", netip.MustParseAddr("10.0.0.1")); g.ID != "awg" || g.Block {
		t.Fatal(g)
	}
	if g := Select(cs, "chrome", addr); g.Block || g.ID != "" {
		t.Fatal("unspecified outage policy must be direct", g)
	}
	q.Failure = "block"
	if g := Select(cs, "chrome", addr); !g.Block || g.ID != "xray" {
		t.Fatal(g)
	}
	q.Failure = "fallback"
	if g := Select(cs, "chrome", addr); g.Block || g.ID != "awg" {
		t.Fatal(g)
	}
	q.Failure = "direct"
	if g := Select(cs, "chrome", addr); g.Block || g.ID != "" {
		t.Fatal(g)
	}
	if g := Select(cs[1:], "chrome", addr); g.Block || g.ID != "awg" {
		t.Fatal(g)
	}
}
func TestConflicts(t *testing.T) {
	a := testPolicy(t, "A", model.Rules{Apps: []string{"one", "two"}})
	b := testPolicy(t, "B", model.Rules{Apps: []string{"two.exe"}})
	c := testPolicy(t, "C", model.Rules{})
	d := testPolicy(t, "D", model.Rules{Nets: []string{"::/0", "0.0.0.0/0"}})
	for _, list := range [][]*Policy{{a, b}, {c, d}, {a, b, c, d, a, b}} {
		if err := Check(list); err == nil {
			t.Fatal("missing conflict")
		}
	}
	if e := Check([]*Policy{a, b}); e == nil || !strings.Contains(e.Error(), "two") {
		t.Fatal(e)
	}
	if e := Check([]*Policy{a, d}); e != nil {
		t.Fatal(e)
	}
	if e := ValidateRules(model.Rules{Nets: []string{"example.com"}}); e == nil {
		t.Fatal("domain rule accepted")
	}
}

func TestDistinctAppCaseAcrossProfiles(t *testing.T) {
	for _, names := range [][2]string{{"Chrome.exe", "chrome.exe"}, {`C:\Apps\Demo.exe`, `C:\apps\Demo.exe`}} {
		a := testPolicy(t, "A", model.Rules{Apps: []string{names[0]}})
		b := testPolicy(t, "B", model.Rules{Apps: []string{names[1]}})
		if err := Check([]*Policy{a, b}); err != nil {
			t.Fatalf("different rules %q and %q conflict: %v", names[0], names[1], err)
		}
		cs := []Candidate{{Policy: a}, {Policy: b}}
		for i, name := range names {
			if got := Select(cs, name, netip.MustParseAddr("192.0.2.1")); got.ID != cs[i].Policy.ID {
				t.Errorf("wrong profile for %q: %+v", name, got)
			}
		}
	}
}

func TestAppConflictExclusions(t *testing.T) {
	for _, tc := range []struct {
		claim, exclude string
		conflict       bool
	}{
		{`C:\Programs\Browser`, `C:\Programs`, false},
		{`C:\Programs\browser.exe`, "browser", false},
		{`C:\Programs\helper.com`, "helper.com", false},
		{"browser.exe", "browser", false},
		{"Browser.exe", "browser", true},
		{`C:\Apps\Browser.exe`, "browser", true},
		{"browser.exe.exe", "browser.exe", true},
		{"browser.exe.exe", "browser.exe.exe", false},
	} {
		for _, size := range []int{1, indexThreshold} {
			exclusions := []string{tc.exclude}
			for len(exclusions) < size {
				exclusions = append(exclusions, "other")
			}
			a := testPolicy(t, "A", model.Rules{Apps: []string{tc.claim}, ExcludeApps: exclusions})
			b := testPolicy(t, "B", model.Rules{Apps: []string{tc.claim}})
			if err := Check([]*Policy{a, b}); (err != nil) != tc.conflict {
				t.Errorf("claim %q, exclude %q (%d rules): want conflict %t, got %v", tc.claim, tc.exclude, size, tc.conflict, err)
			}
		}
	}
}

func TestInheritanceAndDNS(t *testing.T) {
	p := model.Profile{ID: "local", Name: "local", Fields: map[string]string{"DNS": "192.0.2.53, 2001:db8::53"}, Options: model.DefaultOptions()}
	s := model.DefaultSettings()
	s.Rules.Apps = []string{"C:\\Tools"}
	s.Global = true
	q, e := Compile(p, s)
	if e != nil || q.Restricted() {
		t.Fatal("default local rules overruled")
	}
	p.Options.Local = false
	q, e = Compile(p, s)
	if e != nil || !q.Restricted() {
		t.Fatal("global rules not selected")
	}
	cs := []Candidate{{Policy: q}}
	addr := netip.MustParseAddr("2001:db8::1")
	if g := DNS(cs, `C:\Tools\Bin\Demo.exe`, addr); g.ID != "local" || len(q.Resolvers) != 2 || q.Resolvers[1].String() != "2001:db8::53" {
		t.Fatal(g, q.Resolvers)
	}
	if g := DNS(cs, `C:\ToolsOther\app.exe`, addr); g != (Result{}) {
		t.Fatal("an unrelated directory matched", g)
	}
	other := testPolicy(t, "net", model.Rules{Nets: []string{"10.0.0.0/8"}})
	if g := DNS([]Candidate{{Policy: other}, {Policy: q}}, "svchost.exe", addr); g.ID != "local" {
		t.Fatal(g)
	}
	s.Global = false
	if q, e = Compile(p, s); e != nil || q.Restricted() {
		t.Fatal("disabled sources applied")
	}
}

func TestDNSFailurePolicy(t *testing.T) {
	first := testPolicy(t, "first", model.Rules{Apps: []string{"first.exe"}})
	other := testPolicy(t, "other", model.Rules{Apps: []string{"other.exe"}})
	candidates := []Candidate{{Policy: first}, {Policy: other}}
	addr := netip.MustParseAddr("192.0.2.1")
	if r := DNS(candidates, "svchost.exe", addr); r != (Result{}) {
		t.Fatal("empty DNS should leave split rules in control")
	}
	first.Resolvers = []netip.Addr{netip.MustParseAddr("192.0.2.53")}
	other.Resolvers = []netip.Addr{netip.MustParseAddr("192.0.2.54")}
	candidates[0].Failed = true
	for _, tt := range []struct {
		mode        string
		shared, app Result
	}{
		{"direct", Result{}, Result{}},
		{"block", Result{ID: "first", Block: true}, Result{ID: "first", Block: true}},
		{"fallback", Result{ID: "other"}, Result{}},
	} {
		first.Failure = tt.mode
		for app, want := range map[string]Result{
			"": tt.shared, `C:\Windows\System32\Svchost.EXE`: tt.shared,
			"first.exe": tt.app, "other.exe": {ID: "other"}, "outside.exe": {},
		} {
			if got := DNS(candidates, app, addr); got != want {
				t.Errorf("%s %q: got %+v, want %+v", tt.mode, app, got, want)
			}
		}
	}
}

func TestDNSAppPriorityAndExclusions(t *testing.T) {
	base := testPolicy(t, "default", model.Rules{ExcludeApps: []string{"direct.exe"}})
	byName := testPolicy(t, "name", model.Rules{Apps: []string{"demo.exe"}})
	byPath := testPolicy(t, "path", model.Rules{Apps: []string{`C:\Apps\demo.exe`}})
	for _, q := range []*Policy{base, byName, byPath} {
		q.Resolvers = []netip.Addr{netip.MustParseAddr("192.0.2.53")}
		q.bypass = true
	}
	cs := []Candidate{{Policy: base}, {Policy: byName}, {Policy: byPath}}
	router := netip.MustParseAddr("192.168.10.1")
	for app, want := range map[string]string{
		"direct.exe": "", "other.exe": "default", "demo.exe": "name",
		`C:\Apps\demo.exe`: "path", `C:\Other\demo.exe`: "name",
		`C:\Apps\DEMO.exe`: "default", `C:\apps\demo.exe`: "name",
	} {
		if got := DNS(cs, app, router); got.ID != want || got.Block {
			t.Errorf("%q: got %+v, want %q", app, got, want)
		}
	}
	cs[2].Failed = true
	byPath.Failure = "fallback"
	if got := DNS(cs, `C:\Apps\demo.exe`, router); got.ID != "name" {
		t.Fatal("DNS fallback did not select the next matching app rule", got)
	}
	byName.Resolvers = nil
	if got := DNS(cs[1:2], "demo.exe", router); got != (Result{}) {
		t.Fatal("bypass must work normally without a DNS override", got)
	}
}

func TestDNSNetworkRulesUseOriginalResolver(t *testing.T) {
	q := testPolicy(t, "network", model.Rules{
		Apps: []string{"demo"}, Nets: []string{"198.51.100.0/24"}, ExcludeNets: []string{"198.51.100.10"},
	})
	q.Resolvers = []netip.Addr{netip.MustParseAddr("192.0.2.53")}
	cs := []Candidate{{Policy: q}}
	for _, tc := range []struct{ app, addr, want string }{
		{"demo", "198.51.100.9", "network"},
		{"other", "198.51.100.9", ""},
		{"demo", "198.51.100.10", ""},
		{"demo", "192.0.2.53", ""},
		{"svchost.exe", "192.0.2.53", "network"},
	} {
		if got := DNS(cs, tc.app, netip.MustParseAddr(tc.addr)); got.ID != tc.want {
			t.Errorf("%s %s: got %+v, want %q", tc.app, tc.addr, got, tc.want)
		}
	}
}
