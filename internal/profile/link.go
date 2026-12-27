package profile

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"tungsten/internal/model"
)

func decodeBase64(s string) ([]byte, bool) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, true
		}
	}
	return nil, false
}

func parseLink(name, source string) (model.Profile, error) {
	scheme, body, _ := strings.Cut(source, "://")
	scheme = strings.ToLower(scheme)
	p := newProfile(name)
	p.Kind = "xray"
	unhandled := map[string]string{}
	if scheme == "vmess" && !strings.Contains(body, "@") {
		data, ok := decodeBase64(body)
		if !ok {
			return model.Profile{}, errors.New("invalid VMess link encoding")
		}
		var values map[string]any
		if err := json.Unmarshal(data, &values); err != nil {
			return model.Profile{}, errors.New("invalid VMess link data")
		}
		for key, v := range values {
			var s string
			switch t := v.(type) {
			case string:
				s = t
			case float64:
				s = strconv.FormatFloat(t, 'f', -1, 64)
			case nil:
				continue
			default:
				b, _ := json.Marshal(t)
				s = string(b)
			}
			switch key {
			case "v": // share-link format version
			case "ps":
				if p.Name == "" {
					p.Name = s
				}
			case "add":
				p.Fields["Server"] = s
			case "port":
				p.Fields["Port"] = s
			case "id":
				p.Fields["UUID"] = s
			case "aid":
				if s != "" && s != "0" {
					unhandled[key] = s
				}
			case "scy":
				p.Fields["Encryption"] = s
			case "net":
				p.Fields["Network"] = s
			case "host":
				p.Fields["Host"] = s
			case "path":
				p.Fields["Path"] = s
			case "tls":
				if s != "" && s != "none" {
					p.Fields["Security"] = s
				}
			case "sni":
				p.Fields["ServerName"] = s
			case "fp":
				p.Fields["Fingerprint"] = s
			case "alpn":
				p.Fields["ALPN"] = s
			case "type":
				if s != "" && s != "none" {
					unhandled[key] = s
				}
			default:
				unhandled[key] = s
			}
		}
		p.Fields["Protocol"] = "vmess"
	} else {
		if scheme == "ss" && !strings.Contains(body, "@") {
			encoded, fragment, hasFragment := strings.Cut(body, "#")
			if decoded, ok := decodeBase64(encoded); ok {
				body = string(decoded)
				if hasFragment {
					body += "#" + fragment
				}
			}
		}
		u, err := url.Parse(scheme + "://" + body)
		if err != nil || u.Hostname() == "" || u.Port() == "" || u.User == nil {
			return model.Profile{}, errors.New("invalid proxy link")
		}
		if u.Path != "" && u.Path != "/" {
			return model.Profile{}, errors.New("unsupported path in proxy link")
		}
		if p.Name == "" {
			p.Name = u.Fragment
		}
		p.Fields["Server"], p.Fields["Port"] = u.Hostname(), u.Port()
		password, hasPassword := u.User.Password()
		if hasPassword && scheme != "ss" {
			return model.Profile{}, errors.New("invalid proxy link credentials")
		}
		user := u.User.Username()
		switch scheme {
		case "vless", "vmess":
			p.Fields["Protocol"], p.Fields["UUID"] = scheme, user
		case "trojan":
			p.Fields["Protocol"], p.Fields["Password"] = "trojan", user
		case "ss":
			if hasPassword {
				user += ":" + password
			} else if decoded, ok := decodeBase64(user); ok {
				user = string(decoded)
			}
			method, password, ok := strings.Cut(user, ":")
			if !ok || method == "" || password == "" {
				return model.Profile{}, errors.New("invalid Shadowsocks credentials")
			}
			p.Fields["Protocol"], p.Fields["Method"], p.Fields["Password"] = "shadowsocks", method, password
		default:
			return model.Profile{}, errors.New("unsupported link scheme")
		}
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return model.Profile{}, errors.New("invalid proxy link parameters")
		}
		for key, values := range query {
			if len(values) != 1 {
				return model.Profile{}, errors.New("duplicate proxy link parameter")
			}
			s := values[0]
			field := map[string]string{
				"type": "Network", "security": "Security", "sni": "ServerName", "fp": "Fingerprint",
				"pbk": "PublicKey", "sid": "ShortID", "path": "Path", "host": "Host",
				"serviceName": "ServiceName", "flow": "Flow", "encryption": "Encryption", "alpn": "ALPN",
			}[key]
			if field == "" {
				unhandled[key] = s
			} else if s != "" {
				p.Fields[field] = s
			}
		}
		// Trojan share links use TLS by default unless explicitly overridden.
		if scheme == "trojan" && query.Get("security") == "" {
			p.Fields["Security"] = "tls"
		}
	}
	if p.Fields["Server"] == "" || p.Fields["Port"] == "" {
		return model.Profile{}, errors.New("proxy link requires a server and port")
	}
	// Resolve contextual parameters after parsing the whole query. Map
	// iteration order must not decide which transport receives a setting.
	if network := networkName(p.Fields["Network"]); network != "" {
		p.Fields["Network"] = network
	}
	if security := strings.ToLower(p.Fields["Security"]); security != "" {
		p.Fields["Security"] = security
	}
	for _, key := range []string{"allowInsecure", "insecure"} {
		if v := unhandled[key]; v == "0" || strings.EqualFold(v, "false") {
			delete(unhandled, key)
		}
	}
	take := func(key, field string) {
		if v, ok := unhandled[key]; ok {
			p.Fields[field] = v
			delete(unhandled, key)
		}
	}
	switch p.Fields["Network"] {
	case "", "tcp", "raw":
		if unhandled["headerType"] == "none" {
			delete(unhandled, "headerType")
		}
	case "xhttp", "splithttp":
		if mode := unhandled["mode"]; validXHTTPMode(mode) {
			p.Fields["XHTTPMode"] = mode
			delete(unhandled, "mode")
		}
	case "grpc":
		if mode := unhandled["mode"]; mode == "multi" || mode == "gun" {
			p.Fields["GRPCMode"] = mode
			delete(unhandled, "mode")
		}
		take("authority", "GRPCAuthority")
		if path := p.Fields["Path"]; path != "" && (p.Fields["ServiceName"] == "" || p.Fields["ServiceName"] == path) {
			p.Fields["ServiceName"] = path
			delete(p.Fields, "Path")
		}
	}
	// Preserve conflicting or misplaced options for review instead of
	// silently dropping them when rendering a different transport.
	preserve := func(field, key string) {
		if v := p.Fields[field]; v != "" {
			unhandled[key] = v
			delete(p.Fields, field)
		}
	}
	switch p.Fields["Network"] {
	case "ws", "xhttp", "splithttp", "httpupgrade":
	default:
		preserve("Path", "path")
		preserve("Host", "host")
	}
	if p.Fields["Network"] != "grpc" {
		preserve("ServiceName", "serviceName")
	}
	switch p.Fields["Security"] {
	case "reality":
		take("spx", "SpiderX")
		take("pqv", "MLDSA65Verify")
		preserve("ALPN", "alpn")
	case "tls":
		if p.Fields["Fingerprint"] == "none" {
			delete(p.Fields, "Fingerprint")
		}
		take("pcs", "PinnedPeerCertSHA256")
		take("vcn", "VerifyPeerCertByName")
		if peer := unhandled["peer"]; peer != "" && (p.Fields["ServerName"] == "" || p.Fields["ServerName"] == peer) {
			take("peer", "ServerName")
		}
	}
	if p.Name == "" {
		p.Name = "Imported"
	}
	result, err := Render(p)
	if err != nil {
		return model.Profile{}, err
	}
	if len(unhandled) == 0 {
		return result, nil
	}
	// JSON keeps unknown keys and values on one comment line, even for
	// links with embedded newlines. Never put their values in warnings.
	data, err := json.Marshal(unhandled)
	if err != nil {
		return model.Profile{}, err
	}
	return Parse(result.Name, wtPrefix+"Unhandled = "+string(data)+"\n"+result.Source)
}
