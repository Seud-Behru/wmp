package ai

import "regexp"

var (
	emailRe = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	phoneRe = regexp.MustCompile(`(?:\+?\d[\d\s\-().]{6,}\d)`)
)

// RedactPII masks email addresses and phone numbers before data leaves the boundary to an AI provider.
func RedactPII(s string) string {
	if s == "" {
		return ""
	}
	out := emailRe.ReplaceAllString(s, "[REDACTED_EMAIL]")
	out = phoneRe.ReplaceAllString(out, "[REDACTED_PHONE]")
	return out
}
