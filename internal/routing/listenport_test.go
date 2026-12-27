package routing

import (
	"strings"
	"testing"

	"tungsten/internal/model"
)

func TestExplicitWGPortRequiresExclusiveOwnership(t *testing.T) {
	build := func(id, kind, port string) *Policy {
		t.Helper()
		p := model.Profile{ID: id, Name: id, Kind: kind, Options: model.DefaultOptions(), Fields: map[string]string{"ListenPort": port}}
		p.Options.Rules.Apps = []string{id + ".exe"}
		q, err := Compile(p, model.DefaultSettings())
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	a := build("a", "wg", "51820")
	b := build("b", "awg", "51820")
	if e := Check([]*Policy{a, b}); e == nil || !strings.Contains(e.Error(), "51820") {
		t.Fatal("two independent stacks cannot share a fixed local port", e)
	}
	if err := Check([]*Policy{a, build("b", "awg", "51821"), build("c", "wg", "0"), build("d", "awg", "0"), build("e", "socks5", "51820")}); err != nil {
		t.Fatal(err)
	}
}
