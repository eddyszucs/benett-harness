package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

func TestStatsAndDoctorFlagsOnlyApplyToTheirCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "--days alone", args: []string{"--days", "5"}, wantErr: "--days is only for the stats command"},
		{name: "--days with --print", args: []string{"--days", "5", "--print", "hi"}, wantErr: "--days is only for the stats command"},
		{name: "--days with sessions", args: []string{"--days", "5", "sessions"}, wantErr: "--days is only for the stats command"},
		{name: "--days with doctor", args: []string{"--days", "5", "doctor"}, wantErr: "--days is only for the stats command"},
		{name: "--project alone", args: []string{"--project"}, wantErr: "--project is only for the stats command"},
		{name: "--project with --print", args: []string{"--project", "--print", "hi"}, wantErr: "--project is only for the stats command"},
		{name: "--project with sessions", args: []string{"--project", "sessions"}, wantErr: "--project is only for the stats command"},
		{name: "--project with doctor", args: []string{"--project", "doctor"}, wantErr: "--project is only for the stats command"},
		{name: "--json with --print", args: []string{"--json", "--print", "hi"}, wantErr: "--json is only for the sessions, stats and doctor commands"},
		{name: "--format with stats", args: []string{"--format", "json", "stats"}, wantErr: "--format is only for --print; use --json with the stats command"},
		{name: "--format with doctor", args: []string{"--format", "json", "doctor"}, wantErr: "--format is only for --print; use --json with the doctor command"},
		{name: "stats extra argument", args: []string{"stats", "extra"}, wantErr: "stats takes no arguments"},
		{name: "doctor extra argument", args: []string{"doctor", "extra"}, wantErr: "doctor takes no arguments"},
		{name: "negative days", args: []string{"--days", "-1", "stats"}, wantErr: "--days must be zero or more"},
		{name: "--all with stats", args: []string{"--all", "stats"}, wantErr: "--all is only for the sessions command"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runMainOutput(t, tc.args...)
			if code != 2 {
				t.Fatalf("the exit code = %d, want 2 (stderr %q)", code, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
		})
	}
}

func TestTheStatsCommandReadsTheStore(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	t.Setenv("BENNETT_MODEL", "")

	store := session.NewStore(filepath.Join(home, ".benett", "sessions"))
	writer, err := store.Create("20261221-120000-a001", session.SessionInfo{
		Model:   "anthropic/claude-sonnet-4-5",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	now := time.Now()
	events := []session.Event{
		{Type: session.EventAssistantMessage, Time: now, Message: &session.MessageInfo{
			Usage: &session.Usage{Input: 1000, Output: 100, Model: "anthropic/claude-sonnet-4-5"},
		}},
		// Snapshot: gemini/gemma-4-26b-a4b-it carries no price fields.
		{Type: session.EventAssistantMessage, Time: now, Message: &session.MessageInfo{
			Usage: &session.Usage{Input: 100, Output: 10, Model: "gemini/gemma-4-26b-a4b-it"},
		}},
	}
	for _, ev := range events {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	code, stdout, stderr := runMainOutput(t, "--workdir", work, "stats")
	if code != 0 {
		t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
	}
	for _, want := range []string{
		"benett stats — last 30 days",
		"anthropic/claude-sonnet-4-5",
		"$0.0045",
		"gemini/gemma-4-26b-a4b-it",
		"(+ unpriced: gemini/gemma-4-26b-a4b-it)",
		"total: 1100 in · 110 out",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q:\n%s", want, stdout)
		}
	}

	t.Run("json", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "--workdir", work, "stats", "--json")
		if code != 0 {
			t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		var report struct {
			Days           int      `json:"days"`
			UnpricedModels []string `json:"unpriced_models"`
			Total          struct {
				InputTokens int      `json:"input_tokens"`
				CostUSD     *float64 `json:"cost_usd"`
			} `json:"total"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("stdout is not a JSON report: %v\n%s", err, stdout)
		}
		if report.Days != 30 || report.Total.InputTokens != 1100 || report.Total.CostUSD != nil {
			t.Errorf("report = %+v, want days 30, input 1100, null cost", report)
		}
		if len(report.UnpricedModels) != 1 || report.UnpricedModels[0] != "gemini/gemma-4-26b-a4b-it" {
			t.Errorf("unpriced_models = %v", report.UnpricedModels)
		}
	})

	t.Run("project filter", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "--workdir", work, "stats", "--project")
		if code != 0 {
			t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stdout, "project: "+filepath.Base(work)) {
			t.Errorf("stdout does not name the project basename:\n%s", stdout)
		}
		if strings.Contains(stdout, work) {
			t.Errorf("stdout leaks the full working directory:\n%s", stdout)
		}
	})

	t.Run("all time", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "--workdir", work, "stats", "--days", "0")
		if code != 0 {
			t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stdout, "benett stats — all time") {
			t.Errorf("stdout is not the all-time report:\n%s", stdout)
		}
	})
}

func TestTheDoctorCommandReportsABrokenConfigWithoutProbing(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	if err := os.MkdirAll(filepath.Join(home, ".benett"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".benett", "config.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runMainOutput(t, "--workdir", work, "doctor")
	if code != 1 {
		t.Fatalf("the exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "✗ config:") || !strings.Contains(stdout, "parse config") {
		t.Errorf("stdout = %q, want the failed config check with the parse error", stdout)
	}
	if !strings.Contains(stdout, "✓ bench: benett ") || !strings.Contains(stdout, " go ") {
		t.Errorf("stdout = %q, want the bench line", stdout)
	}

	t.Run("json", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "--workdir", work, "doctor", "--json")
		if code != 1 {
			t.Fatalf("the exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
		}
		var payload struct {
			Checks []tui.DoctorCheck `json:"checks"`
		}
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("stdout is not a JSON report: %v\n%s", err, stdout)
		}
		found := false
		for _, check := range payload.Checks {
			if check.Name == "config" && check.Status == tui.DoctorFail {
				found = true
			}
		}
		if !found {
			t.Errorf("checks = %+v, want a failed config check", payload.Checks)
		}
	})
}

func TestStatsAndDoctorStayTasksWithPrint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	t.Setenv("BENNETT_MODEL", "")
	t.Setenv("MINIMAX_API_KEY", "")

	code, _, stderr := runMainOutput(t, "--print", "stats", "--workdir", t.TempDir())
	if code != 1 {
		t.Fatalf("the exit code = %d, want 1 (the task failed without a key, not dispatched to stats) (stderr %q)", code, stderr)
	}
	if strings.Contains(stderr, "stats") {
		t.Errorf("stderr = %q, want the print task to run, not the stats command", stderr)
	}
}
