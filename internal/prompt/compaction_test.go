package prompt

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestTheCompactionPromptAsksForARecord checks the prompt of the
// compaction.
//
// The compaction call summarizes a conversation instead of answering a
// request, so it has its own prompt, and the prompt has to ask for the
// parts that a summary without them throws away.
func TestTheCompactionPromptAsksForARecord(t *testing.T) {
	got, err := Compaction(CompactionOptions{})
	if err != nil {
		t.Fatalf("Compaction: %v", err)
	}

	for _, want := range []string{"## Task", "## Decisions", "## Files", "## Plan", "## Verification", "## Failed attempts", "## User messages", "## Errors", "## Where work stopped", "update, not a first summary"} {
		if !strings.Contains(got, want) {
			t.Errorf("the compaction prompt does not ask for %q:\n%s", want, got)
		}
	}
}

// TestTheCompactionPromptOfTheUser checks that the user may replace the
// prompt of the compaction as well.
func TestTheCompactionPromptOfTheUser(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compaction.md")
	write(t, path, "my own summary format\n")

	got, err := Compaction(CompactionOptions{Template: path})
	if err != nil {
		t.Fatalf("Compaction: %v", err)
	}
	if got != "my own summary format\n" {
		t.Errorf("the compaction prompt = %q, want the template of the user", got)
	}
}

// TestTheCompactionPromptFailsOnABrokenTemplate checks that a broken
// template is an error.
//
// A compaction with an empty prompt summarizes the conversation into
// nothing, and the transcript of the session is gone.
func TestTheCompactionPromptFailsOnABrokenTemplate(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "a template that does not parse", content: "{{ if }}\n", wantErr: "parse the system prompt"},
		{name: "a field that does not exist", content: "{{ .NoSuchField }}\n", wantErr: "render the compaction prompt"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "compaction.md")
			write(t, path, tt.content)

			_, err := Compaction(CompactionOptions{Template: path})
			if err == nil {
				t.Fatal("Compaction returned no error, want one")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestTheCompactionPromptFailsOnATemplateThatCannotBeRead checks the error
// of a template that is named and not there.
func TestTheCompactionPromptFailsOnATemplateThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()

	_, err := Compaction(CompactionOptions{Template: filepath.Join(dir, "missing.md")})
	if err == nil {
		t.Fatal("Compaction returned no error, want one")
	}
	if !strings.Contains(err.Error(), "read the template") {
		t.Errorf("error = %q, want it to name the template", err)
	}
}
