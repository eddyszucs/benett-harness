package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/session"
)

func TestTheExportFlagsOnlyApplyToSessionsExport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	seedMainSession(t, home, "20261122-153000-a3f1", "debug the flaky test")

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "--out alone", args: []string{"--out", "x.md"}, wantErr: "--out is only for the sessions export command"},
		{name: "--no-tools alone", args: []string{"--no-tools"}, wantErr: "--no-tools is only for the sessions export command"},
		{name: "--out with --print", args: []string{"--out", "x.md", "--print", "hi"}, wantErr: "--out is only for the sessions export command"},
		{name: "--no-tools with --print", args: []string{"--no-tools", "--print", "hi"}, wantErr: "--no-tools is only for the sessions export command"},
		{name: "--out with sessions list", args: []string{"sessions", "list", "--out", "x.md"}, wantErr: "--out is only for the sessions export command"},
		{name: "--out with sessions show", args: []string{"sessions", "show", "20261122-153000-a3f1", "--out", "x.md"}, wantErr: "--out is only for the sessions export command"},
		{name: "--out with sessions import", args: []string{"sessions", "import", "file.json", "--out", "x.md"}, wantErr: "--out is only for the sessions export command"},
		{name: "--no-tools with sessions list", args: []string{"sessions", "list", "--no-tools"}, wantErr: "--no-tools is only for the sessions export command"},
		{name: "--no-tools with sessions import", args: []string{"sessions", "import", "--no-tools", "file.json"}, wantErr: "--no-tools is only for the sessions export command"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runMainOutput(t, tc.args...)
			if code != 2 {
				t.Fatalf("the exit code = %d, want 2 (stdout %q, stderr %q)", code, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
		})
	}
}

func TestTheSessionsExportAndImportRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	seedMainSession(t, home, "20261122-153000-a3f1", "debug the flaky test")

	t.Run("markdown to stdout", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "sessions", "export", "20261122-153000-a3f1")
		if code != 0 {
			t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		for _, want := range []string{
			"# Session 20261122-153000-a3f1",
			"Scrubbed for known credential patterns",
			"## User",
			"debug the flaky test",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout does not contain %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("json to a file and back through import", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "session.json")
		code, stdout, stderr := runMainOutput(t, "sessions", "export", "20261122-153000-a3f1", "--json", "--out", path)
		if code != 0 {
			t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if !strings.HasPrefix(stdout, "wrote "+path+" (") || !strings.HasSuffix(stdout, " bytes)\n") {
			t.Errorf("stdout = %q, want the wrote line naming the file", stdout)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read the export: %v", err)
		}
		var exported session.Export
		if err := json.Unmarshal(data, &exported); err != nil {
			t.Fatalf("the export file is not JSON: %v\n%s", err, data)
		}
		if exported.Format != session.ExportFormat || exported.Version != 1 {
			t.Errorf("format/version = %q/%d, want %q/1", exported.Format, exported.Version, session.ExportFormat)
		}

		code, stdout, stderr = runMainOutput(t, "sessions", "import", path)
		if code != 0 {
			t.Fatalf("import exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		prefix := "imported " + path + " -> "
		if !strings.HasPrefix(stdout, prefix) || !strings.HasSuffix(stdout, "\n") {
			t.Fatalf("import stdout = %q, want %q<new-id>", stdout, prefix)
		}
		newID := strings.TrimSuffix(strings.TrimPrefix(stdout, prefix), "\n")
		if !session.ValidID(newID) || newID == "20261122-153000-a3f1" {
			t.Fatalf("imported id = %q, want a fresh valid id", newID)
		}

		code, stdout, stderr = runMainOutput(t, "sessions", "list")
		if code != 0 {
			t.Fatalf("list exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stdout, newID) || !strings.Contains(stdout, "20261122-153000-a3f1") {
			t.Errorf("the list does not hold the source and the import:\n%s", stdout)
		}
	})

	t.Run("no-tools and usage errors", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "sessions", "export", "20261122-153000-a3f1", "--no-tools")
		if code != 0 {
			t.Fatalf("export --no-tools exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stdout, "debug the flaky test") {
			t.Errorf("export --no-tools lost the conversation:\n%s", stdout)
		}

		code, _, stderr = runMainOutput(t, "sessions", "export")
		if code != 2 {
			t.Fatalf("export without a target exit code = %d, want 2 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stderr, "usage") {
			t.Errorf("stderr = %q, want a usage error", stderr)
		}

		code, _, stderr = runMainOutput(t, "sessions", "import", filepath.Join(t.TempDir(), "missing.json"))
		if code != 1 {
			t.Fatalf("import of a missing file exit code = %d, want 1 (stderr %q)", code, stderr)
		}
	})
}
