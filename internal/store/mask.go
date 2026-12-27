package store

import (
	"database/sql/driver"
	"regexp"
	"strings"

	"modernc.org/sqlite"
)

// Masked stands where text looked like a secret.
const Masked = "[hidden: looks like a secret]"

// The forms a password, key or token is usually written in. What they find by
// mistake is hidden too: a reader can ask the owner, but cannot give back a
// secret. A secret that looks like an ordinary word is not found.
var (
	secretForms = regexp.MustCompile(strings.Join([]string{
		`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----(?s:.*?)(?:-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----|\z)`,
		`(?m:^[ \t>]*[A-Za-z0-9+/]{60,}={0,2}[ \t]*$)`, // a line of such a key, when a passage starts inside it
		`\bsk-[A-Za-z0-9_-]{12,}`,
		`\b(?:AKIA|ASIA)[A-Z0-9]{12,}`,
		`\bAIza[A-Za-z0-9_-]{20,}`,
		`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]*)?`,
		`\b\d{8,10}:[A-Za-z0-9_-]{30,}`, // a Telegram bot
		`\bhttps://hooks\.slack\.com/[^\s)>"']+`,
	}, "|"))
	secretPrefix = regexp.MustCompile(`\b(?:(?:gh[pousr]|github_pat|ppat|npm|hf|dop_v1|shpat|[rsp]k_live|[rsp]k_test|whsec|pdl_[a-z]+|re)_|(?:glpat|tskey|pypi|xox[abeoprs]|xapp|GOCSPX)-|ya29\.)[A-Za-z0-9_.-]{8,}`)
	secretInURL  = regexp.MustCompile(`(://[^/\s:@]*:)[^/\s@]+(@)`)
	secretParam  = regexp.MustCompile(`(?i)([?&](?:key|token|sig|signature|secret|password|access_token|api_key)=)[^\s&)>"'` + "`" + `]+`)
	secretNamed  = regexp.MustCompile(`(?i)((?:pass(?:word|wd|phrase|code)|\bpwd|secret|token|api[ _-]?key|access[ _-]?key|private[ _-]?key|credentials?|비밀번호|비번|패스워드|암호|시크릿|토큰|인증 ?키|서비스 ?키)[A-Za-z0-9_]*["'*` + "`" + `]*[ \t]*(?:[:=：|]|은|는)[ \t|]*(?:Bearer[ \t]+)?["'*` + "`" + `]*)([^\s"'` + "`" + `|,;)<>(\[\]{}$]{6,})`)
)

// mask hides what looks like a secret, and leaves the text around it.
func mask(s string) string {
	s = secretForms.ReplaceAllString(s, Masked)
	s = secretPrefix.ReplaceAllStringFunc(s, func(m string) string {
		if strings.ContainsAny(m[3:], "0123456789") || strings.ToLower(m[3:]) != m[3:] {
			return Masked
		}
		return m // a name such as npm_config_registry
	})
	s = secretInURL.ReplaceAllString(s, "${1}"+Masked+"${2}")
	s = secretParam.ReplaceAllString(s, "${1}"+Masked)
	return secretNamed.ReplaceAllStringFunc(s, func(m string) string {
		p := secretNamed.FindStringSubmatch(m)
		if !random(p[2]) {
			return m
		}
		return p[1] + Masked
	})
}

// random tells a value from a word or a path that follows a name like
// "password:": it has a digit, and a letter or a sign, and is no path or number.
func random(v string) bool {
	v = strings.Trim(v, "*_.")
	digit := strings.ContainsAny(v, "0123456789")
	other := strings.ContainsFunc(v, func(r rune) bool { return r < 128 && (r < '0' || r > '9') && !strings.ContainsRune(".:-/%", r) })
	korean := strings.ContainsFunc(v, func(r rune) bool { return r >= 0x1100 })
	return digit && other && !korean && !strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "~") && !strings.Contains(v, "://")
}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("saerok_mask", 1, func(_ *sqlite.FunctionContext, a []driver.Value) (driver.Value, error) {
		if s, ok := a[0].(string); ok {
			return mask(s), nil
		}
		return a[0], nil
	})
}
