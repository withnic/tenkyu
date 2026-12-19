package scan

import (
	"bytes"
	"strings"
	"unicode"
)

const (
	// MaxOriginConfigBytes bounds `.git/config` and `.bare/config` reads for the origin URL (spec 004).
	MaxOriginConfigBytes int64 = 64 * 1024
	// MaxOriginURLLength bounds the normalized origin URL (spec 004).
	MaxOriginURLLength = 2048

	gitConfigFileName   = "config"
	originRemoteSection = "remote"
	originRemoteName    = "origin"
	originURLKey        = "url"
	schemeSeparator     = "://"
	schemeHTTPS         = "https"
	schemeHTTP          = "http"
	schemeSSH           = "ssh"
	gitRepoSuffix       = ".git"
	maxPortDigits       = 5
)

// NormalizeOriginURL turns an origin URL into `https://host/path` (ADR-013); userinfo, query and fragment are dropped.
func NormalizeOriginURL(raw string) (string, bool) {
	if raw == "" || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) ||
		strings.ContainsRune(raw, '\\') || strings.ContainsRune(raw, unicode.ReplacementChar) {
		return "", false
	}
	var scheme, host, port, path string
	if idx := strings.Index(raw, schemeSeparator); idx >= 0 {
		scheme = strings.ToLower(raw[:idx])
		rest := raw[idx+len(schemeSeparator):]
		authority := rest
		if end := strings.IndexAny(rest, "/?#"); end >= 0 {
			authority = rest[:end]
			path = rest[end:]
			if cut := strings.IndexAny(path, "?#"); cut >= 0 {
				path = path[:cut]
			}
		}
		var ok bool
		host, port, ok = splitOriginAuthority(authority)
		if !ok {
			return "", false
		}
		switch scheme {
		case schemeHTTPS, schemeHTTP:
		case schemeSSH:
			scheme, port = schemeHTTPS, ""
		default:
			return "", false
		}
	} else {
		colon := strings.IndexByte(raw, ':')
		if colon <= 0 {
			return "", false
		}
		if slash := strings.IndexByte(raw, '/'); slash >= 0 && slash < colon {
			return "", false
		}
		hostPart := raw[:colon]
		at := strings.LastIndexByte(hostPart, '@')
		if at >= 0 {
			hostPart = hostPart[at+1:]
		}
		// Without user@, a dotless word before the colon is a scheme (javascript:) or a drive, not a host.
		if len(hostPart) < 2 || !isOriginHostName(hostPart) || (at < 0 && !strings.ContainsRune(hostPart, '.')) {
			return "", false
		}
		scheme, host, path = schemeHTTPS, strings.ToLower(hostPart), raw[colon+1:]
	}
	path = strings.TrimRight(strings.TrimLeft(path, "/"), "/")
	path = strings.TrimRight(strings.TrimSuffix(path, gitRepoSuffix), "/")
	// '@' left in the path means userinfo was split by a '/' inside a password, so the value could leak it.
	if path == "" || strings.ContainsRune(path, '@') {
		return "", false
	}
	out := scheme + schemeSeparator + host
	if port != "" {
		out += ":" + port
	}
	out += "/" + path
	if len(out) > MaxOriginURLLength {
		return "", false
	}
	return out, true
}

// splitOriginAuthority drops userinfo and returns the lower-cased host and the port.
func splitOriginAuthority(authority string) (string, string, bool) {
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	host, port := authority, ""
	if strings.HasPrefix(authority, "[") {
		end := strings.IndexByte(authority, ']')
		if end < 0 {
			return "", "", false
		}
		host = authority[:end+1]
		rest := authority[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return "", "", false
			}
			port = rest[1:]
		}
		if !isOriginIPv6(host[1 : len(host)-1]) {
			return "", "", false
		}
	} else {
		if idx := strings.IndexByte(authority, ':'); idx >= 0 {
			host, port = authority[:idx], authority[idx+1:]
		}
		if !isOriginHostName(host) {
			return "", "", false
		}
	}
	if port != "" && !isOriginPort(port) {
		return "", "", false
	}
	return strings.ToLower(host), port, true
}

func isOriginHostName(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		if !isASCIIAlnum(r) && r != '.' && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func isASCIIHexDigit(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func isOriginIPv6(inner string) bool {
	if inner == "" || !strings.Contains(inner, ":") {
		return false
	}
	for _, r := range inner {
		if !isASCIIHexDigit(r) && r != ':' && r != '.' {
			return false
		}
	}
	return true
}

func isOriginPort(port string) bool {
	if len(port) > maxPortDigits {
		return false
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ParseOriginFromGitConfig returns the first url of `[remote "origin"]` normalized; include and insteadOf are not followed.
func ParseOriginFromGitConfig(raw []byte) (string, bool) {
	if int64(len(raw)) > MaxOriginConfigBytes {
		return "", false
	}
	raw = bytes.TrimPrefix(raw, utf8BOM)
	inSection := false
	inOrigin := false
	for _, line := range joinGitConfigLines(string(raw)) {
		cleaned := strings.TrimSpace(line)
		if cleaned == "" {
			continue
		}
		if strings.HasPrefix(cleaned, "[") {
			section, sub, quoted, ok := parseGitConfigHeader(cleaned)
			if !ok {
				return "", false
			}
			inSection = true
			inOrigin = section == originRemoteSection && quoted && sub == originRemoteName
			continue
		}
		if !inSection {
			return "", false
		}
		key, value, hasValue := strings.Cut(cleaned, "=")
		if !inOrigin || !strings.EqualFold(strings.TrimSpace(key), originURLKey) {
			continue
		}
		if !hasValue {
			return "", false
		}
		parsed, ok := parseGitConfigValue(value)
		if !ok {
			return "", false
		}
		return NormalizeOriginURL(parsed)
	}
	return "", false
}

// parseGitConfigHeader returns the lower-cased section and the case-sensitive quoted subsection.
func parseGitConfigHeader(line string) (string, string, bool, bool) {
	if !strings.HasSuffix(line, "]") || len(line) < len("[x]") {
		return "", "", false, false
	}
	inner := line[1 : len(line)-1]
	quote := strings.IndexByte(inner, '"')
	if quote < 0 {
		section := strings.TrimSpace(inner)
		if section == "" || strings.ContainsAny(section, " \t") {
			return "", "", false, false
		}
		return strings.ToLower(section), "", false, true
	}
	section := strings.TrimSpace(inner[:quote])
	rest := inner[quote:]
	if section == "" || strings.ContainsAny(section, " \t.") || len(rest) < len(`""`) || !strings.HasSuffix(rest, `"`) {
		return "", "", false, false
	}
	var sub strings.Builder
	body := rest[1 : len(rest)-1]
	for i := 0; i < len(body); i++ {
		ch := body[i]
		if ch == '"' {
			return "", "", false, false
		}
		if ch == '\\' {
			i++
			if i >= len(body) {
				return "", "", false, false
			}
			ch = body[i]
		}
		sub.WriteByte(ch)
	}
	return strings.ToLower(section), sub.String(), true, true
}

// parseGitConfigValue resolves quotes and escapes of a config value.
func parseGitConfigValue(value string) (string, bool) {
	value = strings.TrimSpace(value)
	var out strings.Builder
	inQuote := false
	for i := 0; i < len(value); i++ {
		ch := value[i]
		switch ch {
		case '"':
			inQuote = !inQuote
		case '\\':
			i++
			if i >= len(value) {
				return "", false
			}
			switch value[i] {
			case '"', '\\':
				out.WriteByte(value[i])
			case 'n':
				out.WriteByte('\n')
			case 't':
				out.WriteByte('\t')
			case 'b':
				out.WriteByte('\b')
			default:
				return "", false
			}
		default:
			out.WriteByte(ch)
		}
	}
	if inQuote {
		return "", false
	}
	return out.String(), true
}
