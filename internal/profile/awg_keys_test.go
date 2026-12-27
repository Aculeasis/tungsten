package profile

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"tungsten/internal/wgconf"
)

func TestHeaderProtectionKeyRepresentations(t *testing.T) {
	raw := []byte(strings.Repeat("a", 32))
	hexKey := strings.ToUpper(hex.EncodeToString(raw))
	base64Key := base64.StdEncoding.EncodeToString(raw)
	for _, key := range []string{hexKey, base64Key} {
		source := strings.Replace(wgFixture(), "# keep this comment", "HeaderProtectionKey = "+key+"\n# keep this comment", 1)
		p, err := Parse("Example", source)
		if err != nil || p.Fields["HeaderProtectionKey"] != key ||
			!strings.Contains(p.Native, "HeaderProtectionKey = "+base64Key) || p.Source != source {
			t.Fatal("header protection key import", err)
		}
		p.Fields["Endpoint"] = "192.0.2.1:51820"
		q, err := Render(p)
		if err != nil || q.Fields["HeaderProtectionKey"] != key ||
			!strings.Contains(q.Source, "HeaderProtectionKey = "+key) {
			t.Fatal("unrelated edit changed key representation", err)
		}
		q.Fields["HeaderProtectionKey"] = strings.Repeat("B", 64)
		q, err = Render(q)
		if err != nil || q.Fields["HeaderProtectionKey"] != strings.Repeat("B", 64) ||
			!strings.Contains(q.Native, "HeaderProtectionKey = "+base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\xbb", 32)))) {
			t.Fatal("hex form edit", err)
		}
	}
}

func TestAWGBooleanOptionsToUAPI(t *testing.T) {
	for _, tc := range []struct{ value, wire string }{
		{"true", "1"}, {"TRUE", "1"}, {"on", "1"}, {"yes", "1"}, {"1", "1"}, {"t", "1"},
		{"false", "0"}, {"off", "0"}, {"no", "0"}, {"0", "0"}, {"f", "0"},
	} {
		source := strings.Replace(wgFixture(), "Endpoint = vpn.example:51820\n", "", 1)
		source = strings.Replace(source, "# keep this comment",
			"RandomTrailers = "+tc.value+"\nDisableCookies = "+tc.value+"\n# keep this comment", 1)
		p, err := Parse("Example", source)
		if err != nil || p.Fields["RandomTrailers"] != tc.value || p.Fields["DisableCookies"] != tc.value {
			t.Fatal("boolean import", err)
		}
		conf, err := wgconf.Parse(p.Native)
		if err != nil {
			t.Fatal(err)
		}
		uapi, err := conf.ToUAPI()
		if err != nil || !strings.Contains(uapi, "random_trailers="+tc.wire+"\n") ||
			!strings.Contains(uapi, "disable_cookies="+tc.wire+"\n") {
			t.Fatal("boolean conversion", err)
		}
	}
	for _, key := range []string{"RandomTrailers", "DisableCookies"} {
		source := strings.Replace(wgFixture(), "# keep this comment", key+" = invalid\n# keep this comment", 1)
		if _, err := Parse("Example", source); err == nil {
			t.Fatal("invalid boolean silently accepted")
		}
	}
}
