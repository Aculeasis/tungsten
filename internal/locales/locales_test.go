package locales

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"tungsten/internal/model"
)

func TestCatalogs(t *testing.T) {
	all := catalogs()
	base := all["en"]
	if len(base) == 0 {
		t.Fatal("empty English catalog")
	}
	formats := regexp.MustCompile(`%[a-zA-Z%]`)
	for lang, messages := range all {
		// Unmarshal silently overwrites duplicate keys. Count the original
		// object members as well so a duplicate cannot mask a translation.
		data, err := files.ReadFile(lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		if _, err := dec.Token(); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for dec.More() {
			token, err := dec.Token()
			if err != nil {
				t.Fatal(err)
			}
			key := token.(string)
			if seen[key] || key == "" || key == "__proto__" {
				t.Errorf("%s: duplicate or invalid key %q", lang, key)
			}
			seen[key] = true
			var value string
			if err := dec.Decode(&value); err != nil {
				t.Fatal(err)
			}
			if _, ok := base[key]; !ok {
				t.Errorf("en: missing %q", key)
			}
		}
		for key, ref := range base {
			value := messages[key]
			if strings.TrimSpace(value) == "" {
				t.Errorf("%s: missing or empty %q", lang, key)
			}
			if !slices.Equal(formats.FindAllString(ref, -1), formats.FindAllString(value, -1)) {
				t.Errorf("%s: incompatible placeholders in %q", lang, key)
			}
		}
		if messages["language."+lang] == "" {
			t.Errorf("%s is missing from the language selector", lang)
		}
	}
}

func TestLanguageAndWebCatalog(t *testing.T) {
	var web map[string]catalog
	if strings.Contains(WebJSON(), "<") || json.Unmarshal([]byte(WebJSON()), &web) != nil {
		t.Fatal("invalid inline catalog")
	}
	if Resolve("auto") != System() || !slices.Contains(model.Languages(), System()) {
		t.Fatal("automatic language must follow Windows")
	}
	for _, language := range model.Languages() {
		if Resolve(language) != language || web[language]["settings"] != Text(language, "settings") {
			t.Fatalf("native and WebView language mismatch for %s", language)
		}
	}
}

func TestTranslatedErrorAfterIPC(t *testing.T) {
	inner := model.Problem("profileActive", "Example 100% %s")
	outer := model.WrapProblem("changesSaved", inner)
	if !errors.Is(outer, inner) {
		t.Fatal("lost cause")
	}
	data, err := json.Marshal(outer)
	var received model.UserError
	if err != nil || json.Unmarshal(data, &received) != nil {
		t.Fatal("error round trip")
	}
	for lang, want := range map[string]string{
		"en": "Changes saved. “Example 100% %s” is already connected.",
		"ru": "Изменения записаны. Профиль «Example 100% %s» уже запущен",
	} {
		if got := ErrorText(&received, lang); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
