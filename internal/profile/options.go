package profile

import (
	"encoding/json"
	"strconv"
	"strings"

	"tungsten/internal/model"
)

const wtPrefix = "#@wt:"
const scriptNames = "PreUp PostUp PreDown PostDown ScriptExecTimeout"

func keySet(s string) map[string]string {
	m := map[string]string{}
	for _, k := range strings.Fields(s) {
		m[strings.ToLower(k)] = k
	}
	return m
}

var optionKeys = keySet("LocalRules BypassLanTraffic OnFailure AllowedApps DisallowedApps AllowedIPs DisallowedIPs")

func readOption(o *model.Options, key, val string) error {
	switch key {
	case "LocalRules":
		v, err := strconv.ParseBool(val)
		if err != nil {
			return model.Problem("profileField", key)
		}
		o.Local = v
	case "BypassLanTraffic":
		switch strings.ToLower(val) {
		case "true":
			o.BypassLAN = "on"
		case "false":
			o.BypassLAN = "off"
		case "":
			o.BypassLAN = "inherit"
		default:
			return model.Problem("profileField", key)
		}
	case "OnFailure":
		if !model.ValidFailure(val) {
			return model.Problem("profileField", key)
		}
		o.OnFailure = val
	default:
		var list *[]string
		switch key {
		case "AllowedApps":
			list = &o.Rules.Apps
		case "DisallowedApps":
			list = &o.Rules.ExcludeApps
		case "AllowedIPs":
			list = &o.Rules.Nets
		case "DisallowedIPs":
			list = &o.Rules.ExcludeNets
		default:
			return model.Problem("profileOption")
		}
		if strings.HasPrefix(val, "[\"") {
			var items []string
			if err := json.Unmarshal([]byte(val), &items); err != nil {
				return model.Problem("profileList", key)
			}
			*list = append(*list, items...)
		} else {
			*list = append(*list, splitList(val)...)
		}
	}
	return nil
}

// Quote lists with punctuation in a path. Escape # inside the JSON string
// so the .conf reader cannot interpret it as the start of a comment.
func ruleText(items []string) string {
	for _, item := range items {
		if item == "" || strings.TrimSpace(item) != item || strings.ContainsAny(item, ",#\r\n") || strings.HasPrefix(item, "[\"") {
			data, _ := json.Marshal(items)
			return strings.ReplaceAll(string(data), "#", `\u0023`)
		}
	}
	return joinList(items)
}

type directive struct{ key, val string }

func optionDirectives(o model.Options) ([]directive, error) {
	bypass, ok := map[string]string{"inherit": "", "on": "true", "off": "false"}[o.BypassLAN]
	if !ok {
		return nil, model.Problem("profileBypassLAN")
	}
	failure := o.OnFailure
	if failure == "" || failure == "inherit" {
		failure = ""
	} else if !model.ValidFailure(failure) {
		return nil, model.Problem("profileOnFailure")
	}
	local := ""
	if !o.Local {
		local = "false"
	}
	return []directive{
		{"LocalRules", local},
		{"BypassLanTraffic", bypass},
		{"OnFailure", failure},
		{"AllowedApps", ruleText(o.Rules.Apps)},
		{"DisallowedApps", ruleText(o.Rules.ExcludeApps)},
		{"AllowedIPs", ruleText(o.Rules.Nets)},
		{"DisallowedIPs", ruleText(o.Rules.ExcludeNets)},
	}, nil
}
