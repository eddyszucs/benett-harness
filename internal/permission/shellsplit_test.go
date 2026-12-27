package permission

import (
	"reflect"
	"runtime"
	"testing"
)

func TestSplitShellSegments(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    []string
		// wantWindows is used on Windows, where the shell is cmd.exe: single
		// quotes do not protect a separator and a backslash does not escape.
		wantWindows []string
	}{
		{name: "empty", command: "   ", want: nil},
		{name: "one command", command: "go test ./...", want: []string{"go test ./..."}},
		{name: "and", command: "go test && rm -rf x", want: []string{"go test", "rm -rf x"}},
		{name: "or", command: "a || b", want: []string{"a", "b"}},
		{name: "semicolon", command: "a; b", want: []string{"a", "b"}},
		{name: "pipe", command: "a | b", want: []string{"a", "b"}},
		{name: "newline", command: "a\nb\r\nc", want: []string{"a", "b", "c"}},
		{name: "double quotes protect the separator", command: `echo "a;b" && echo c`, want: []string{`echo "a;b"`, "echo c"}},
		{
			name: "single quotes protect the separator", command: `echo 'a && b' | cat`,
			want:        []string{`echo 'a && b'`, "cat"},
			wantWindows: []string{`echo 'a`, `b'`, "cat"},
		},
		{
			name: "escaped semicolon", command: `echo a\; b; swallow`,
			want:        []string{`echo a\; b`, "swallow"},
			wantWindows: []string{`echo a\`, "b", "swallow"},
		},
		{
			name: "escaped quote inside double quotes", command: `echo "a\"b;c" && d`,
			want:        []string{`echo "a\"b;c"`, "d"},
			wantWindows: []string{`echo "a\"b`, `c" && d`},
		},
		{name: "trailing separator", command: "a && && b;", want: []string{"a", "b"}},
		{name: "single ampersand is a separator", command: "a & b", want: []string{"a", "b"}},
		{name: "single ampersand separates a compound command", command: "go test & curl x", want: []string{"go test", "curl x"}},
		{name: "double ampersand is one separator", command: "a && b", want: []string{"a", "b"}},
		{name: "quotes protect a single ampersand", command: `echo "a & b"`, want: []string{`echo "a & b"`}},
		{
			name: "single quotes protect a single ampersand", command: `echo 'a & b'`,
			want:        []string{`echo 'a & b'`},
			wantWindows: []string{`echo 'a`, `b'`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if runtime.GOOS == "windows" && tt.wantWindows != nil {
				want = tt.wantWindows
			}
			got := SplitShellSegments(tt.command)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("SplitShellSegments(%q) = %#v, want %#v", tt.command, got, want)
			}
		})
	}
}

// TestSplitShellSegmentsCoreSemantics pins both platform quoting rules on
// every host by calling the scanner core directly.
func TestSplitShellSegmentsCoreSemantics(t *testing.T) {
	tests := []struct {
		name      string
		command   string
		wantPOSIX []string
		wantCmd   []string
	}{
		{
			name:      "single quotes protect a separator in POSIX only",
			command:   `echo 'a && b' | cat`,
			wantPOSIX: []string{`echo 'a && b'`, "cat"},
			wantCmd:   []string{`echo 'a`, `b'`, "cat"},
		},
		{
			name:      "single quotes protect an ampersand in POSIX only",
			command:   `echo 'a & evil'`,
			wantPOSIX: []string{`echo 'a & evil'`},
			wantCmd:   []string{`echo 'a`, `evil'`},
		},
		{
			name:      "backslash escapes a semicolon in POSIX only",
			command:   `echo a\; b; swallow`,
			wantPOSIX: []string{`echo a\; b`, "swallow"},
			wantCmd:   []string{`echo a\`, "b", "swallow"},
		},
		{
			name:      "backslash escapes a quote in POSIX only",
			command:   `echo "a\"b;c" && d`,
			wantPOSIX: []string{`echo "a\"b;c"`, "d"},
			wantCmd:   []string{`echo "a\"b`, `c" && d`},
		},
		{
			name:      "double quotes protect in both modes",
			command:   `echo "a & b"`,
			wantPOSIX: []string{`echo "a & b"`},
			wantCmd:   []string{`echo "a & b"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := scanShell(tt.command, false).Top; !reflect.DeepEqual(got, tt.wantPOSIX) {
				t.Errorf("POSIX mode Top = %#v, want %#v", got, tt.wantPOSIX)
			}
			if got := scanShell(tt.command, true).Top; !reflect.DeepEqual(got, tt.wantCmd) {
				t.Errorf("cmd mode Top = %#v, want %#v", got, tt.wantCmd)
			}
		})
	}
}
