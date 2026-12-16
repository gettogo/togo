package redact

import (
	"strings"
)

// oldString is String as it was before it learned to skip patterns that
// cannot match: every pattern runs on every text. The tests hold the two
// to the same output.
func oldString(s string) string {
	if s == "" {
		return s
	}
	for _, re := range valuePatterns {
		s = re.ReplaceAllString(s, Marker)
	}
	s = bearerValue.ReplaceAllString(s, "$1 "+Marker)
	s = queryParam.ReplaceAllString(s, "$1"+Marker)
	s = envAssign.ReplaceAllStringFunc(s, hideEnv)
	s = flagValue.ReplaceAllString(s, "$1"+Marker)
	s = urlCreds.ReplaceAllString(s, "$1"+Marker+"@")
	s = headerLine.ReplaceAllStringFunc(s, func(m string) string {
		g := headerLine.FindStringSubmatch(m)
		if strings.Contains(g[2], Marker) && !strings.EqualFold(strings.TrimSpace(strings.TrimRight(g[1], ": \t")), "cookie") {
			return m
		}
		return g[1] + Marker
	})
	s = replaceKV(quotedKV, s, 1)
	s = replaceKV(spacedKV, s, 1)
	return replaceKV(yamlKV, s, 6)
}

// oldTokens is Tokens as it was.
func oldTokens(s string) string {
	for _, re := range valuePatterns {
		s = re.ReplaceAllString(s, Marker)
	}
	return s
}
