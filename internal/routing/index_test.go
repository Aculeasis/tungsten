package routing

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"testing"

	"tungsten/internal/model"
)

func TestCompiledRulesAgreeWithLinearScan(t *testing.T) {
	var linear ruleIndex
	appStrings := []string{`C:\`, `D:\Программы`, `D:\Программы\Проект`, `D:\Программы\Проект\Хост.exe`, `\\server\tools`, "chat.exe", "хост"}
	for i := range 80 {
		appStrings = append(appStrings, fmt.Sprintf("helper%d.exe", i))
	}
	names, err := apps(appStrings)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(123, 456))
	address := func(v4 bool) netip.Addr {
		ip := [16]byte{}
		for i := range ip {
			ip[i] = byte(rng.Uint32())
		}
		if v4 {
			return netip.AddrFrom4([4]byte(ip[:4]))
		}
		return netip.AddrFrom16(ip)
	}
	prefixes := []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0"),
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.0.2.3/32")}
	for i := range 500 {
		ip := address(i%2 == 0)
		p, err := ip.Prefix(rng.IntN(ip.BitLen() + 1))
		if err != nil {
			t.Fatal(err)
		}
		prefixes = append(prefixes, p)
	}
	idx := makeIndex(names, prefixes)
	if idx.prefixes == nil || idx.apps == nil {
		t.Fatal("expected long-list indexes")
	}
	for _, input := range []string{"", `C:\Other\chat.exe`, `D:\ПРОГРАММЫ\проект\Хост.Exe`,
		`D:\Программы\Проект2\host.exe`, `d:\программы\проект\relative.exe`, `d:\Программы2\no.exe`,
		`\\SERVER\tools\app.exe`, "chat", "хост", "HELPER79", `E:\temp\helper56.exe`} {
		exe := identify(input)
		if want, got := linear.application(names, exe), idx.application(names, exe); got != want {
			t.Fatalf("%q: got %d wants %d", input, got, want)
		}
	}
	p := Policy{excludedNets: prefixes, excluded: idx}
	small := Policy{excludedNets: prefixes}
	for i := range 2200 {
		ip := address(i%2 == 0)
		if i < len(prefixes) {
			ip = prefixes[i].Addr()
		}
		if i == len(prefixes) {
			ip = netip.MustParseAddr("fe80::1%12")
		}
		want, got := linear.network(prefixes, ip), idx.network(prefixes, ip)
		if got != want {
			t.Fatalf("%s: got %d, want %d", ip, got, want)
		}
		claimed, _ := ip.Prefix(rng.IntN(ip.BitLen() + 1))
		if p.excludes(claimed) != small.excludes(claimed) {
			t.Fatalf("exclusion mismatch for %s", claimed)
		}
	}
}

func TestLargeExclusionsDoNotHideConflicts(t *testing.T) {
	var excluded []string
	for i := range 32 {
		excluded = append(excluded, fmt.Sprintf("192.0.2.%d/32", i))
	}
	a := testPolicy(t, "A", model.Rules{Nets: []string{"192.0.2.0/24"}, ExcludeNets: excluded})
	b := testPolicy(t, "B", model.Rules{Nets: []string{"192.0.2.0/24"}})
	if Check([]*Policy{a, b}) == nil {
		t.Fatal("a narrower exception hid a conflict")
	}
	excluded = append(excluded, "192.0.2.0/24")
	a = testPolicy(t, "A", model.Rules{Nets: []string{"192.0.2.0/24"}, ExcludeNets: excluded})
	if Check([]*Policy{a, b}) != nil {
		t.Fatal("an excluded claim was treated as active")
	}
}
