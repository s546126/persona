package prompts

import (
	"regexp"
	"strings"

	"github.com/nwverse/persona/server/internal/lazyre"
)

// styleSampleTag matches any literal opening or closing delimiter tag prefix that
// wraps untrusted style samples or outbound tone drafts (case-insensitive, optional
// whitespace around '/'), even without a closing '>'.
var styleSampleTag = lazyre.New(`(?i)<(\s*/?\s*(?:owner-style-samples(?:-[a-z0-9_-]*)?|style_samples(?:_[a-z0-9_-]*)?|draft_[a-z0-9_-]*)\b)`)

// StyleSampleBody makes a single untrusted owner style sample safe to embed as a
// bullet inside an isolated delimiter block:
//   - escapes any <persona-context> or style/draft delimiter tags (plus any extra
//     caller-supplied forbidden tag names) by rewriting '<' to '&lt;', and
//   - indents continuation lines by two spaces so a sample cannot forge a top-level
//     bullet or unindented closing tag line.
func StyleSampleBody(sample string, forbiddenTags ...string) string {
	out := ContextBody(sample)
	if strings.ContainsRune(out, '<') {
		out = styleSampleTag.ReplaceAllString(out, "&lt;$1")
		for _, tag := range forbiddenTags {
			tag = strings.TrimSpace(tag)
			if tag == "" {
				continue
			}
			// Only allocate a custom regex if the tag wasn't already covered above
			// and actually appears (case-insensitively) in the sample.
			if !strings.Contains(strings.ToLower(out), strings.ToLower(tag)) {
				continue
			}
			re := regexp.MustCompile(`(?i)<(\s*/?\s*` + regexp.QuoteMeta(tag) + `\b)`)
			out = re.ReplaceAllString(out, "&lt;$1")
		}
	}
	if strings.ContainsRune(out, '\n') {
		out = strings.ReplaceAll(out, "\n", "\n  ")
	}
	return out
}
