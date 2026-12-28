package factories

import (
	"testing"
	"unicode/utf8"
)

func TestOneLine(t *testing.T) {
	tests := []struct {
		name  string
		value string
		max   int
		want  string
	}{
		{"collapses whitespace", "a  b\nc\td", 100, "a b c d"},
		{"fits unchanged", "short", 100, "short"},
		{"zero limit passes through", "some text here", 0, "some text here"},
		{"ascii cut with dots", "hello world this is long", 10, "hello w..."},
		{"tiny limit cuts without dots", "hello", 3, "hel"},
		{"cut inside a rune drops the partial rune", "héllo wörld", 5, "h..."},
		{"tiny limit inside a rune drops the partial rune", "éééé", 3, "é"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := OneLine(tc.value, tc.max)
			if got != tc.want {
				t.Errorf("OneLine(%q, %d) = %q, want %q", tc.value, tc.max, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("OneLine(%q, %d) = %q, not valid UTF-8", tc.value, tc.max, got)
			}
		})
	}
}
