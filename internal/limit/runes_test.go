package limit

import "testing"

func TestRunePrefix(t *testing.T) {
	tests := []struct {
		name string
		s    string
		max  int
		want string
	}{
		{"ascii cut", "hello world", 5, "hello"},
		{"multibyte runes count once", "héllo wörld", 5, "héllo"},
		{"text that fits passes through", "héllo", 5, "héllo"},
		{"zero keeps nothing", "abc", 0, ""},
		{"negative keeps nothing", "abc", -2, ""},
		{"empty stays empty", "", 3, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RunePrefix(tc.s, tc.max); got != tc.want {
				t.Errorf("RunePrefix(%q, %d) = %q, want %q", tc.s, tc.max, got, tc.want)
			}
		})
	}
}

func TestRuneEllipsis(t *testing.T) {
	tests := []struct {
		name  string
		s     string
		limit int
		want  string
	}{
		{"mark counted in the limit", "hello world", 8, "hello w…"},
		{"multibyte runes count once", "héllo wörld", 6, "héllo…"},
		{"text that fits passes through", "héllo", 5, "héllo"},
		{"limit of one is only the mark", "hello", 1, "…"},
		{"zero keeps nothing", "hello", 0, ""},
		{"negative keeps nothing", "hello", -1, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RuneEllipsis(tc.s, tc.limit); got != tc.want {
				t.Errorf("RuneEllipsis(%q, %d) = %q, want %q", tc.s, tc.limit, got, tc.want)
			}
		})
	}
}

func TestFirstLine(t *testing.T) {
	tests := []struct {
		name string
		s    string
		want string
	}{
		{"first line", "one\ntwo", "one"},
		{"leading blank lines skipped and trimmed", "\n  \n  spaced  \nsecond", "spaced"},
		{"no lines", "", ""},
		{"only blanks", " \n\t\n", ""},
		{"single line", "only", "only"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := FirstLine(tc.s); got != tc.want {
				t.Errorf("FirstLine(%q) = %q, want %q", tc.s, got, tc.want)
			}
		})
	}
}
