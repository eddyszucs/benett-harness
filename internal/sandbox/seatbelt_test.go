package sandbox

import (
	"strings"
	"testing"
)

func TestSeatbeltProfile(t *testing.T) {
	tests := []struct {
		name       string
		level      Level
		network    bool
		writable   []string
		wantLines  []string
		denyNet    bool
		allowCount int
	}{
		{
			name:       "workspace-write, network off",
			level:      LevelWorkspaceWrite,
			network:    false,
			writable:   []string{"/work", "/tmp"},
			wantLines:  []string{`(allow file-write* (subpath "/work"))`, `(allow file-write* (subpath "/tmp"))`},
			denyNet:    true,
			allowCount: 2,
		},
		{
			name:       "workspace-write, network on",
			level:      LevelWorkspaceWrite,
			network:    true,
			writable:   []string{"/work", "/tmp"},
			wantLines:  []string{`(allow file-write* (subpath "/work"))`},
			denyNet:    false,
			allowCount: 2,
		},
		{
			name:       "read-only, network off",
			level:      LevelReadOnly,
			network:    false,
			writable:   []string{"/tmp"},
			wantLines:  []string{`(allow file-write* (subpath "/tmp"))`},
			denyNet:    true,
			allowCount: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			profile := seatbeltProfile(tt.level, tt.network, tt.writable)
			for _, line := range []string{"(version 1)", "(allow default)", "(deny file-write*)"} {
				if !strings.Contains(profile, line) {
					t.Errorf("profile does not contain %q:\n%s", line, profile)
				}
			}
			for _, line := range tt.wantLines {
				if !strings.Contains(profile, line) {
					t.Errorf("profile does not contain %q:\n%s", line, profile)
				}
			}
			if got := strings.Count(profile, "(allow file-write*"); got != tt.allowCount {
				t.Errorf("allow rules = %d, want %d:\n%s", got, tt.allowCount, profile)
			}
			if got := strings.Contains(profile, "(deny network*)"); got != tt.denyNet {
				t.Errorf("deny network = %v, want %v:\n%s", got, tt.denyNet, profile)
			}
		})
	}
}

func TestSeatbeltStringEscapesQuotesAndBackslashes(t *testing.T) {
	got := seatbeltString(`/a/b"c\d`)
	want := `"/a/b\"c\\d"`
	if got != want {
		t.Errorf("seatbeltString = %s, want %s", got, want)
	}
}
