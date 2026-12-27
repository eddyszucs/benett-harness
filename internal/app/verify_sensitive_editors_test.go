package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
)

// TestBuiltEditorsEachOmitAFreshSensitiveCanary checks every built editor
// against a sensitive file that holds a canary right before the call. The
// older mixed test overwrote the canary with the first write, so its canary
// assertions on edit_file and apply_patch could not fail; here each tool gets
// its own fresh old content, so a leaked diff is caught by the canary and by
// the exact summary.
func TestBuiltEditorsEachOmitAFreshSensitiveCanary(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	secret := filepath.Join(home, ".netrc")
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":"http://127.0.0.1:1","api_key_env":"MINIMAX_API_KEY"}},`+
			`"permissions":{"additional_dirs":[%q]}}`, home))
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	sess, err := Build(Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	sess.Loop.SetSink(noopSink{})
	t.Cleanup(func() { _ = sess.Close("test") })

	ctx := context.Background()
	cases := []struct {
		name    string
		tool    string
		canary  string
		args    func(canary string) map[string]any
		want    func(canary string) string
		wantRaw string
	}{
		{
			name:   "write_file overwrites a sensitive file",
			tool:   "write_file",
			canary: "SENSITIVE-WRITE-CANARY-1a2b",
			args: func(string) map[string]any {
				return map[string]any{"path": secret, "content": "replacement\n"}
			},
			want: func(string) string {
				return fmt.Sprintf("wrote %s (%d bytes)", secret, len("replacement\n"))
			},
			wantRaw: "replacement\n",
		},
		{
			name:   "edit_file edits a sensitive file",
			tool:   "edit_file",
			canary: "SENSITIVE-EDIT-CANARY-3c4d",
			args: func(canary string) map[string]any {
				return map[string]any{"path": secret, "old_string": canary, "new_string": "replacement"}
			},
			want: func(string) string {
				return fmt.Sprintf("edited %s (1 replacement)", secret)
			},
			wantRaw: "replacement\n",
		},
		{
			name:   "apply_patch updates a sensitive file",
			tool:   "apply_patch",
			canary: "SENSITIVE-PATCH-CANARY-5e6f",
			args: func(canary string) map[string]any {
				patch := "*** Begin Patch\n" +
					"*** Update File: " + secret + "\n" +
					"@@\n" +
					"-" + canary + "\n" +
					"+replacement\n" +
					"*** End Patch\n"
				return map[string]any{"patch": patch}
			},
			want: func(string) string {
				return "M " + secret + " (1 hunk)"
			},
			wantRaw: "replacement\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The canary has to be in the file before the tool runs, or a
			// leak check could not fail.
			writeFileIn(t, secret, tc.canary+"\n")
			before, err := os.ReadFile(secret)
			if err != nil {
				t.Fatalf("read secret before the call: %v", err)
			}
			if !strings.Contains(string(before), tc.canary) {
				t.Fatalf("the canary is not in the file before the call: %q", before)
			}

			// The read-before-write guard requires an existing target to be
			// read in the session before an editor changes it.
			readTool, ok := sess.Tools.Get("read_file")
			if !ok {
				t.Fatal("the session has no read_file tool")
			}
			if _, err := readTool.Run(ctx, map[string]any{"path": secret}); err != nil {
				t.Fatalf("read_file: %v", err)
			}

			tool, ok := sess.Tools.Get(tc.tool)
			if !ok {
				t.Fatalf("the session has no %s tool", tc.tool)
			}
			out, err := tool.Run(ctx, tc.args(tc.canary))
			if err != nil {
				t.Fatalf("%s: %v", tc.tool, err)
			}
			want := tc.want(tc.canary)
			if out != want {
				t.Errorf("%s output = %q, want summary only %q", tc.tool, out, want)
			}
			if strings.Contains(out, tc.canary) {
				t.Errorf("the %s result leaked the sensitive canary: %q", tc.tool, out)
			}
			after, err := os.ReadFile(secret)
			if err != nil {
				t.Fatalf("read secret after the call: %v", err)
			}
			if string(after) != tc.wantRaw {
				t.Errorf("the secret file holds %q, want %q", after, tc.wantRaw)
			}
		})
	}
}
