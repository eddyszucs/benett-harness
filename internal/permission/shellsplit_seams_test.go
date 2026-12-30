package permission

import (
	"reflect"
	"testing"
)

// Characterization of the scanner seams the shellsplit file split
// moves: substitution extraction, word building, and the
// executor/assignment tables. Each case pins the POSIX-mode scan
// (Top segments, substitution flag, unclassified flag, flattened
// segment words) exactly as the scanner behaves today, so a
// mechanical move that changes any of it fails here first.
func TestScanShellSeams(t *testing.T) {
	tests := []struct {
		name       string
		command    string
		wantTop    []string
		wantSubst  bool
		wantUnclas bool
		wantWords  [][]string
	}{
		{
			name:    "plain command",
			command: "go test ./...",
			wantTop: []string{"go test ./..."}, wantWords: [][]string{{"go", "test", "./..."}},
		},
		{
			name:    "command substitution extracts the inner command",
			command: "echo $(rm -rf x)",
			wantTop: []string{"echo $(rm -rf x)"}, wantSubst: true,
			wantWords: [][]string{{"echo", "$(rm -rf x)"}, {"rm", "-rf", "x"}},
		},
		{
			name:    "backtick substitution",
			command: "echo `id`",
			wantTop: []string{"echo `id`"}, wantSubst: true,
			wantWords: [][]string{{"echo", "`id`"}, {"id"}},
		},
		{
			name:    "process substitution",
			command: "cat <(ls)",
			wantTop: []string{"cat <(ls)"}, wantSubst: true,
			wantWords: [][]string{{"cat", "<(ls)"}, {"ls"}},
		},
		{
			name:      "arithmetic expansion is not a substitution",
			command:   "echo $((1+2))",
			wantTop:   []string{"echo $((1+2))"},
			wantWords: [][]string{{"echo", "$((1+2))"}},
		},
		{
			name:       "unterminated substitution is unclassified",
			command:    "echo $(unterminated",
			wantTop:    []string{"echo $(unterminated"},
			wantSubst:  true,
			wantUnclas: true,
			wantWords:  [][]string{{"echo", "$(unterminated"}, {"unterminated"}},
		},
		{
			name:    "nested substitutions flatten in order",
			command: "echo $(echo $(date))",
			wantTop: []string{"echo $(echo $(date))"}, wantSubst: true,
			wantWords: [][]string{{"echo", "$(echo $(date))"}, {"echo", "$(date)"}, {"date"}},
		},
		{
			name:      "assignment prefix stays a word",
			command:   "FOO=bar go test",
			wantTop:   []string{"FOO=bar go test"},
			wantWords: [][]string{{"FOO=bar", "go", "test"}},
		},
		{
			name:      "executor prefix stays words",
			command:   "sudo rm x",
			wantTop:   []string{"sudo rm x"},
			wantWords: [][]string{{"sudo", "rm", "x"}},
		},
		{
			name:      "time prefix stays words",
			command:   "time go test",
			wantTop:   []string{"time go test"},
			wantWords: [][]string{{"time", "go", "test"}},
		},
		{
			name:       "unterminated quote is unclassified",
			command:    "echo 'unterminated",
			wantTop:    []string{"echo 'unterminated"},
			wantUnclas: true,
			wantWords:  [][]string{{"echo", "unterminated"}},
		},
		{
			// The body lines are consumed up to the delimiter, so
			// they never become segments of their own; the command
			// stays unclassified.
			name:       "here-document is unclassified and its body is consumed",
			command:    "cat <<EOF\nx\nEOF",
			wantTop:    []string{"cat <<EOF"},
			wantUnclas: true,
			wantWords:  [][]string{{"cat", "<<EOF"}},
		},
		{
			name:       "executor argument with a variable trigger is unclassified",
			command:    "env FOO=$BAR git status",
			wantTop:    []string{"env FOO=$BAR git status"},
			wantUnclas: true,
			wantWords:  [][]string{{"env", "FOO=$BAR", "git", "status"}},
		},
		{
			name:      "assignments before an executor with a literal value classify",
			command:   "a=1 b=2 env X=1 git status",
			wantTop:   []string{"a=1 b=2 env X=1 git status"},
			wantWords: [][]string{{"a=1", "b=2", "env", "X=1", "git", "status"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := scanShell(tc.command, false)
			if !reflect.DeepEqual(got.Top, tc.wantTop) {
				t.Errorf("Top = %#v, want %#v", got.Top, tc.wantTop)
			}
			if got.HasSubstitution != tc.wantSubst {
				t.Errorf("HasSubstitution = %v, want %v", got.HasSubstitution, tc.wantSubst)
			}
			if got.Unclassified != tc.wantUnclas {
				t.Errorf("Unclassified = %v, want %v", got.Unclassified, tc.wantUnclas)
			}
			var words [][]string
			for _, seg := range got.Segments {
				words = append(words, seg.Words)
			}
			if !reflect.DeepEqual(words, tc.wantWords) {
				t.Errorf("segment words = %#v, want %#v", words, tc.wantWords)
			}
		})
	}
}
