package routing

import (
	"fmt"
	"net/netip"
	"testing"
	"tungsten/internal/model"
)

func BenchmarkFiveProfiles(b *testing.B) {
	var cs []Candidate
	for i, r := range []model.Rules{
		{Apps: []string{"Chrome"}, Nets: model.DefaultRules().Nets},
		{Apps: []string{"demo.exe", "firefox"}, Nets: model.DefaultRules().Nets},
		{Nets: []string{"192.0.2.0/24", "2001:db8::/32"}},
		{Apps: []string{"Chrome"}, Nets: []string{"10.0.0.0/8"}},
		model.DefaultRules(),
	} {
		p := model.Profile{ID: string(rune('a' + i)), Options: model.DefaultOptions()}
		p.Options.Rules = r
		policy, err := Compile(p, model.DefaultSettings())
		if err != nil {
			b.Fatal(err)
		}
		cs = append(cs, Candidate{Policy: policy})
	}
	addr := netip.MustParseAddr("10.2.3.4")
	b.ReportAllocs()
	for b.Loop() {
		if Select(cs, "C:\\Program Files\\Example\\Chrome.exe", addr).ID != "d" {
			b.Fatal("wrong winner")
		}
	}
}

func BenchmarkAppRules(b *testing.B) {
	addr := netip.MustParseAddr("192.0.2.1")
	for _, size := range []int{indexThreshold - 1, indexThreshold} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			p := model.Profile{ID: "test", Options: model.DefaultOptions()}
			for i := 1; i < size; i++ {
				p.Options.Rules.Apps = append(p.Options.Rules.Apps, fmt.Sprintf("helper%d.exe", i))
			}
			p.Options.Rules.Apps = append(p.Options.Rules.Apps, "chrome.exe")
			q, err := Compile(p, model.DefaultSettings())
			if err != nil {
				b.Fatal(err)
			}
			cs := []Candidate{{Policy: q}}
			b.ReportAllocs()
			for b.Loop() {
				if Select(cs, `c:\program files\example\chrome.exe`, addr).ID != p.ID {
					b.Fatal("missed rule")
				}
			}
		})
	}
}

func BenchmarkLargeRules(b *testing.B) {
	tests := []struct {
		name      string
		rules     model.Rules
		app, addr string
	}{
		{name: "nets", app: "example", addr: "10.15.255.1"},
		{name: "apps", rules: model.DefaultRules(), app: `c:\program files\tool511\test.exe`, addr: "203.0.113.1"},
	}
	for i := range 4096 {
		tests[0].rules.Nets = append(tests[0].rules.Nets, fmt.Sprintf("10.%d.%d.0/24", i/256, i%256))
	}
	for i := range 512 {
		tests[1].rules.Apps = append(tests[1].rules.Apps, fmt.Sprintf(`c:\program files\tool%d`, i))
	}
	for _, tt := range tests {
		b.Run(tt.name, func(b *testing.B) {
			p := model.Profile{ID: "solo", Options: model.DefaultOptions()}
			p.Options.Rules = tt.rules
			q, err := Compile(p, model.DefaultSettings())
			if err != nil {
				b.Fatal(err)
			}
			cs := []Candidate{{Policy: q}}
			ip := netip.MustParseAddr(tt.addr)
			b.ReportAllocs()
			for b.Loop() {
				if Select(cs, tt.app, ip).ID != "solo" {
					b.Fatal("missed rule")
				}
			}
		})
	}
}
