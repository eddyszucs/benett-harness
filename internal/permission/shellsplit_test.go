package permission

import (
	"reflect"
	"testing"
)

func TestSplitShellSegments(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    []string
	}{
		{name: "empty", command: "   ", want: nil},
		{name: "one command", command: "go test ./...", want: []string{"go test ./..."}},
		{name: "and", command: "go test && rm -rf x", want: []string{"go test", "rm -rf x"}},
		{name: "or", command: "a || b", want: []string{"a", "b"}},
		{name: "semicolon", command: "a; b", want: []string{"a", "b"}},
		{name: "pipe", command: "a | b", want: []string{"a", "b"}},
		{name: "newline", command: "a\nb\r\nc", want: []string{"a", "b", "c"}},
		{name: "double quotes protect the separator", command: `echo "a;b" && echo c`, want: []string{`echo "a;b"`, "echo c"}},
		{name: "single quotes protect the separator", command: `echo 'a && b' | cat`, want: []string{`echo 'a && b'`, "cat"}},
		{name: "escaped semicolon", command: `echo a\; b; swallow`, want: []string{`echo a\; b`, "swallow"}},
		{name: "escaped quote inside double quotes", command: `echo "a\"b;c" && d`, want: []string{`echo "a\"b;c"`, "d"}},
		{name: "trailing separator", command: "a && && b;", want: []string{"a", "b"}},
		{name: "single ampersand is a separator", command: "a & b", want: []string{"a", "b"}},
		{name: "single ampersand separates a compound command", command: "go test & curl x", want: []string{"go test", "curl x"}},
		{name: "double ampersand is one separator", command: "a && b", want: []string{"a", "b"}},
		{name: "quotes protect a single ampersand", command: `echo "a & b"`, want: []string{`echo "a & b"`}},
		{name: "single quotes protect a single ampersand", command: `echo 'a & b'`, want: []string{`echo 'a & b'`}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SplitShellSegments(tt.command)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("SplitShellSegments(%q) = %#v, want %#v", tt.command, got, tt.want)
			}
		})
	}
}
