package clubagentread_test

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistant/clubagentread"
)

func TestRunSummaryFitsTheContract(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{
		{"plain", "Ported;\n 42 tests pass.", "Ported; 42 tests pass."},
		{"terminal escapes", "\x1b[31mFAIL\x1b[0m parser_test.go\x07", "[31mFAIL [0m parser_test.go"},
		{"bad UTF-8", "ok \xff done", "ok \uFFFD done"},
		{"only controls", "\x1b\x00\x7f", ""},
		{"300 emoji", strings.Repeat("😀", 300), strings.Repeat("😀", 250)},
		{"over 300 runes", strings.Repeat("a", 400), strings.Repeat("a", 300)},
		{"CJK", strings.Repeat("测", 400), strings.Repeat("测", 300)},
	} {
		got := clubagentread.RunSummary(tc.reply)
		if got != tc.want {
			t.Errorf("%s: got %q (%d bytes), want %q", tc.name, got, len(got), tc.want)
			continue
		}
		if len(got) > 1000 || !utf8.ValidString(got) {
			t.Errorf("%s: %d bytes, valid UTF-8 %v", tc.name, len(got), utf8.ValidString(got))
		}
		if strings.ContainsFunc(got, unicode.IsControl) {
			t.Errorf("%s: still has a control character: %q", tc.name, got)
		}
		if n := utf8.RuneCountInString(got); n > 300 {
			t.Errorf("%s: %d runes", tc.name, n)
		}
	}
}

func TestRunSummaryCutsOnARuneBoundary(t *testing.T) {
	// 249 emoji are 996 bytes; one more 4-byte rune would pass 1000, so the cut must drop that whole rune.
	reply := strings.Repeat("😀", 249) + "测" + strings.Repeat("😀", 50)
	got := clubagentread.RunSummary(reply)
	if !utf8.ValidString(got) {
		t.Fatalf("cut produced invalid UTF-8: %q", got)
	}
	if len(got) > 1000 {
		t.Fatalf("cut is %d bytes", len(got))
	}
	if !strings.HasSuffix(got, "测") || strings.Contains(got[len(got)-len("测"):], "😀") {
		t.Fatalf("cut did not stop on the last whole rune that fits: %q (%d bytes)", got, len(got))
	}
	if utf8.RuneCountInString(got) != 250 {
		t.Fatalf("cut kept %d runes, want 249 emoji and 测", utf8.RuneCountInString(got))
	}
}
