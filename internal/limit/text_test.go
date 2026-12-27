package limit

import "testing"

func TestPrefix(t *testing.T) {
	tests := []struct {
		name string
		s    string
		max  int
		want string
	}{
		{"ascii cut", "hello world", 5, "hello"},
		{"cut inside a two byte rune", "héllo", 2, "h"},
		{"cut after a two byte rune", "héllo", 3, "hé"},
		{"cut inside a three byte rune", "a€b", 2, "a"},
		{"cut after a three byte rune", "a€b", 4, "a€"},
		{"cut inside a four byte rune", "a😀b", 3, "a"},
		{"cut after a four byte rune", "a😀b", 5, "a😀"},
		{"invalid byte inside the kept part drops alone", "ab\xffcdx", 5, "abcd"},
		{"text that fits passes through, invalid bytes included", "ab\xff", 10, "ab\xff"},
		{"zero keeps nothing", "abc", 0, ""},
		{"negative keeps nothing", "abc", -3, ""},
		{"empty stays empty", "", 4, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Prefix(tc.s, tc.max); got != tc.want {
				t.Errorf("Prefix(%q, %d) = %q, want %q", tc.s, tc.max, got, tc.want)
			}
		})
	}
}

func TestSuffix(t *testing.T) {
	tests := []struct {
		name string
		s    string
		max  int
		want string
	}{
		{"ascii tail", "hello world", 5, "world"},
		{"tail starts at a rune boundary", "héllo", 3, "llo"},
		{"partial rune at the head drops", "a€b", 3, "b"},
		{"text that fits passes through", "héllo", 99, "héllo"},
		{"zero keeps nothing", "abc", 0, ""},
		{"empty stays empty", "", 4, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Suffix(tc.s, tc.max); got != tc.want {
				t.Errorf("Suffix(%q, %d) = %q, want %q", tc.s, tc.max, got, tc.want)
			}
		})
	}
}

func TestTruncated(t *testing.T) {
	tests := []struct {
		name   string
		s      string
		max    int
		suffix string
		want   string
	}{
		{"cut announces itself", "hello world", 5, "\n[truncated]", "hello\n[truncated]"},
		{"fits passes through", "hi", 5, "…", "hi"},
		{"cut repairs a split rune", "héllo", 2, "…", "h…"},
		{"empty suffix is a plain cut", "hello", 3, "", "hel"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Truncated(tc.s, tc.max, tc.suffix); got != tc.want {
				t.Errorf("Truncated(%q, %d, %q) = %q, want %q", tc.s, tc.max, tc.suffix, got, tc.want)
			}
		})
	}
}

func TestEllipsis(t *testing.T) {
	tests := []struct {
		name  string
		s     string
		limit int
		want  string
	}{
		{"mark counted in the limit", "hello world", 8, "hello…"},
		{"limit too small for the mark cuts without one", "hello world", 3, "hel"},
		{"tiny limit cuts inside a rune", "héllo", 2, "h"},
		{"text that fits passes through", "hello", 10, "hello"},
		{"zero limit passes through", "hello", 0, "hello"},
		{"negative limit passes through", "hello", -1, "hello"},
		{"kept part of only spaces is empty", "   abcdef", 6, ""},
		{"no trailing space before the mark", "ab cd ef", 7, "ab c…"},
		{"trailing spaces trimmed before the mark", "ab  cdef", 7, "ab…"},
		{"invalid byte drops before the mark", "ab\xffcd ef", 6, "ab…"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Ellipsis(tc.s, tc.limit); got != tc.want {
				t.Errorf("Ellipsis(%q, %d) = %q, want %q", tc.s, tc.limit, got, tc.want)
			}
		})
	}
}
