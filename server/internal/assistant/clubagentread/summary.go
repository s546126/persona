package clubagentread

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/textfmt"
)

const (
	// runSummaryRunes is the most a personal Agent reply keeps as a run summary.
	runSummaryRunes = 300
	// runSummaryBytes is the most an external run's summary may hold (externalbinding.ParseRunSummary).
	runSummaryBytes = 1000
)

// RunSummary is an Agent's reply as a run summary the external-run contract takes: valid UTF-8, with control
// characters (a terminal's escapes among them) read as spaces, on one line, at most runSummaryRunes runes and
// runSummaryBytes bytes, cut on a rune boundary. A summary the contract refuses is never written, so the to-do's
// run would stay where it was and its supervisor would never be woken.
func RunSummary(reply string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(reply, "\uFFFD"))
	s = textfmt.ClipRunes(textfmt.OneLine(s), runSummaryRunes)
	if len(s) > runSummaryBytes {
		cut := runSummaryBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = strings.TrimSpace(s[:cut])
	}
	return s
}
