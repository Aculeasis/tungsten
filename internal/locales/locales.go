// Package locales supplies the same embedded catalogs to native controls and WebView2.
package locales

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
	"tungsten/internal/model"
)

//go:embed *.json
var files embed.FS

type catalog map[string]string

var catalogs = sync.OnceValue(func() map[string]catalog {
	all := make(map[string]catalog)
	for _, lang := range model.Languages() {
		data, err := files.ReadFile(lang + ".json")
		if err != nil {
			panic(err)
		}
		var messages catalog
		if err := json.Unmarshal(data, &messages); err != nil {
			panic(err)
		}
		all[lang] = messages
	}
	return all
})

// Marshal again to escape HTML metacharacters before embedding in a script.
var WebJSON = sync.OnceValue(func() string {
	data, err := json.Marshal(catalogs())
	if err != nil {
		panic(err)
	}
	return string(data)
})

var System = sync.OnceValue(func() string {
	id, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage").Call()
	if id&0x3ff == 0x19 {
		return "ru"
	}
	return "en"
})

func Resolve(language string) string {
	if _, ok := catalogs()[language]; ok {
		return language
	}
	return System()
}

func Text(language, key string) string {
	if text, ok := catalogs()[Resolve(language)][key]; ok {
		return text
	}
	return key
}

func Format(language, key string, args ...any) string {
	return fmt.Sprintf(Text(language, key), args...)
}

// Keep error arguments as data until the client knows the display language.
func ErrorText(err error, language string) string {
	if err == nil {
		return ""
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var messages []string
		for _, cause := range joined.Unwrap() {
			messages = append(messages, ErrorText(cause, language))
		}
		return strings.Join(messages, "\n")
	}
	e, ok := err.(*model.UserError)
	if !ok {
		return err.Error()
	}
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return e.Text
	}
	message, ok := catalogs()[Resolve(language)]["error."+e.Code]
	if !ok {
		return e.Error()
	}
	if len(e.Args) == 0 && e.Cause == nil {
		return message
	}
	args := make([]any, 0, len(e.Args)+1)
	for _, arg := range e.Args {
		args = append(args, arg)
	}
	if e.Cause != nil {
		args = append(args, ErrorText(e.Cause, language))
	}
	return fmt.Sprintf(message, args...)
}
