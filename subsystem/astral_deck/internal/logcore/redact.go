package logcore

import (
	"encoding/json"
	"regexp"
	"strings"

	"LunarSubsystem/AstralDeck/internal/contract"
)

var (
	secretKeyPattern = regexp.MustCompile(`(?i)(authorization|cookie|set-cookie|token|secret|password|passwd|api[_-]?key)`)
	headerSecret     = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie)\b(\s*[:=]\s*)([^\r\n,;]+)`)
	kvSecret         = regexp.MustCompile(`(?i)\b(token|secret|password|passwd|api[_-]?key)\b(\s*[:=]\s*)([^\s,;]+)`)
	bearerPattern    = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]+`)
)

const maskedValue = "••••"

// RedactEvent returns a copy with sensitive fields masked. mode "raw" leaves data intact.
func RedactEvent(ev contract.LogEvent, mode string) (contract.LogEvent, bool) {
	if strings.EqualFold(mode, "raw") {
		return ev.Clone(), false
	}
	out := ev.Clone()
	changed := false
	if out.Attrs != nil {
		for k, v := range out.Attrs {
			if secretKeyPattern.MatchString(k) {
				out.Attrs[k] = maskedValue
				changed = true
				continue
			}
			if s, ok := v.(string); ok {
				ns := redactText(s)
				if ns != s {
					out.Attrs[k] = ns
					changed = true
				}
			}
		}
		if len(out.Attrs) == 0 {
			out.Attrs = nil
		}
	}
	if out.Message != "" {
		if ns := redactText(out.Message); ns != out.Message {
			out.Message = ns
			changed = true
		}
	}
	if out.Payload != "" {
		if ns := redactText(out.Payload); ns != out.Payload {
			out.Payload = ns
			changed = true
		}
	}
	out.Redacted = changed || ev.Redacted
	return out, changed
}

func redactText(s string) string {
	s = headerSecret.ReplaceAllString(s, "${1}${2}"+maskedValue)
	s = bearerPattern.ReplaceAllString(s, "${1} "+maskedValue)
	s = kvSecret.ReplaceAllString(s, "${1}${2}"+maskedValue)
	return s
}

// RedactConfig redacts secret-valued entries before including config in diagnostic bundles.
func RedactConfig(entries []contract.ConfigEntry, mode string) []contract.ConfigEntry {
	out := make([]contract.ConfigEntry, 0, len(entries))
	for _, e := range entries {
		cp := e
		if strings.EqualFold(mode, "raw") {
			out = append(out, cp)
			continue
		}
		if cp.Secret {
			cp.Value = maskedValue
		} else if s, ok := cp.Value.(string); ok {
			cp.Value = redactText(s)
		}
		out = append(out, cp)
	}
	return out
}

// redactedJSON is a helper for manifest-safe debug payloads.
func redactedJSON(v any) string {
	b, _ := json.Marshal(v)
	return redactText(string(b))
}
