package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
)

func TestStatusLinePayloadAndFirstLine(t *testing.T) {
	m := newTestModel(t)
	m.sessionID = "sess-1"
	m.profile = "work"
	m.modeFn = func() string { return "default" }
	m.effortFn = func() string { return "high" }
	// InputTokens is the uncached share; the total input is 30 + 80 + 10.
	m.usage.InputTokens = 30
	m.usage.OutputTokens = 30
	m.usage.CacheReadTokens = 80
	m.usage.CacheCreationTokens = 10
	m.contextWindow = 1000
	m.contextTokens = 250
	m.sessionCostFn = func() (float64, bool) { return 0.25, true }
	m.statusCmd = "status-script"
	m.statusInterval = 5 * time.Second

	var gotCmd, gotDir, gotPayload string
	m.statusRunner = func(_ context.Context, command, workDir, payload string) (string, error) {
		gotCmd, gotDir, gotPayload = command, workDir, payload
		return "line one\x1b[31m red\x1b[0m\nline two\nline three", nil
	}

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	cmd := m.dueStatusRun(m.tab, now)
	if cmd == nil {
		t.Fatal("a due status-line script did not start")
	}
	msg := cmd()
	result, ok := msg.(statusLineResultMsg)
	if !ok {
		t.Fatalf("runner produced %T, want statusLineResultMsg", msg)
	}
	if result.err != nil {
		t.Fatalf("runner error: %v", result.err)
	}
	if gotCmd != "status-script" || gotDir != "/tmp/project" {
		t.Errorf("command = %q dir = %q, want the script in the working directory", gotCmd, gotDir)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(gotPayload), &payload); err != nil {
		t.Fatalf("payload is not JSON: %v\n%s", err, gotPayload)
	}
	for _, key := range []string{
		"model", "branch", "workdir", "mode", "profile", "effort",
		"context_percent", "tokens_in", "tokens_out",
		"cache_read_tokens", "cache_creation_tokens", "cache_hit_percent",
		"cost_usd", "session_id", "tabs", "timestamp",
	} {
		if _, ok := payload[key]; !ok {
			t.Errorf("payload has no %q key: %s", key, gotPayload)
		}
	}
	if payload["model"] != "stub/model" || payload["branch"] != "feat/test" {
		t.Errorf("payload model/branch = %v/%v", payload["model"], payload["branch"])
	}
	if payload["workdir"] != "/tmp/project" || payload["mode"] != "default" || payload["profile"] != "work" || payload["effort"] != "high" {
		t.Errorf("payload fields = %v", payload)
	}
	if payload["context_percent"] != float64(25) {
		t.Errorf("context_percent = %v, want 25", payload["context_percent"])
	}
	if payload["tokens_in"] != float64(120) || payload["tokens_out"] != float64(30) {
		t.Errorf("tokens = %v/%v, want 120/30", payload["tokens_in"], payload["tokens_out"])
	}
	if payload["cache_read_tokens"] != float64(80) || payload["cache_creation_tokens"] != float64(10) {
		t.Errorf("cache tokens = %v/%v, want 80/10", payload["cache_read_tokens"], payload["cache_creation_tokens"])
	}
	if payload["cache_hit_percent"] != float64(66) {
		t.Errorf("cache_hit_percent = %v, want 66", payload["cache_hit_percent"])
	}
	if payload["cost_usd"] != 0.25 {
		t.Errorf("cost_usd = %v, want 0.25", payload["cost_usd"])
	}
	if payload["session_id"] != "sess-1" {
		t.Errorf("session_id = %v, want sess-1", payload["session_id"])
	}
	tabs, ok := payload["tabs"].([]any)
	if !ok || len(tabs) != 1 {
		t.Fatalf("tabs = %v, want one entry", payload["tabs"])
	}
	tabEntry, ok := tabs[0].(map[string]any)
	if !ok || tabEntry["state"] != "active" {
		t.Errorf("tab entry = %v, want active state", tabs[0])
	}
	if _, ok := tabEntry["title"]; !ok {
		t.Errorf("tab entry has no title: %v", tabEntry)
	}
	if ts, _ := payload["timestamp"].(string); ts == "" {
		t.Errorf("timestamp is empty")
	}

	m.Update(msg)
	if got, want := m.statusText, "line one red"; got != want {
		t.Fatalf("statusText = %q, want %q (first line, controls stripped)", got, want)
	}
	m.width = 80
	if view := m.View(); !strings.Contains(view, "line one red") {
		t.Errorf("the status-line text is not rendered:\n%s", view)
	} else if strings.Contains(view, "line two") {
		t.Errorf("only the first line may be rendered:\n%s", view)
	}
}

func TestStatusLineUnknownValues(t *testing.T) {
	m := newTestModel(t)
	m.contextUnmeasured = true
	m.sessionCostFn = func() (float64, bool) { return 0, false }

	data, err := m.statusPayload(m.tab, time.Now())
	if err != nil {
		t.Fatalf("statusPayload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["context_percent"] != float64(-1) {
		t.Errorf("context_percent = %v, want -1 when unmeasured", payload["context_percent"])
	}
	if payload["cost_usd"] != nil {
		t.Errorf("cost_usd = %v, want null when unpriced", payload["cost_usd"])
	}
	if payload["profile"] != "" || payload["mode"] != "" || payload["effort"] != "" {
		t.Errorf("unset fields = %v/%v/%v, want empty", payload["profile"], payload["mode"], payload["effort"])
	}
	if payload["cache_hit_percent"] != float64(-1) {
		t.Errorf("cache_hit_percent = %v, want -1 without input", payload["cache_hit_percent"])
	}
}

func TestStatusLineIntervalGatesTheRun(t *testing.T) {
	m := newTestModel(t)
	m.statusCmd = "status-script"
	m.statusInterval = 5 * time.Second
	runs := 0
	m.statusRunner = func(context.Context, string, string, string) (string, error) {
		runs++
		return "ok", nil
	}

	now := time.Now()
	if cmd := m.dueStatusRun(m.tab, now); cmd == nil {
		t.Fatal("the first run was not started")
	}
	if cmd := m.dueStatusRun(m.tab, now.Add(2*time.Second)); cmd != nil {
		t.Fatal("the script ran again before its interval elapsed")
	}
	if cmd := m.dueStatusRun(m.tab, now.Add(6*time.Second)); cmd == nil {
		t.Fatal("the script did not run when its interval elapsed")
	}
	if runs != 0 {
		t.Fatalf("the runner ran %d times before its command was executed", runs)
	}
}

func TestStatusLineFailureKeepsTextAndReportsOnce(t *testing.T) {
	m := newTestModel(t)
	m.statusCmd = "status-script"
	m.Update(statusLineResultMsg{tab: m.tab, text: "the last good line"})
	if got := m.statusText; got != "the last good line" {
		t.Fatalf("statusText = %q", got)
	}

	err := statusLineResultMsg{tab: m.tab, err: errString("boom")}
	m.Update(err)
	m.Update(err)
	if got := m.statusText; got != "the last good line" {
		t.Fatalf("statusText = %q, want the last good text kept", got)
	}
	lines := conversationLines(m)
	if got := strings.Count(lines, "status line: boom"); got != 1 {
		t.Errorf("the failure was reported %d times, want once:\n%s", got, lines)
	}

	// A different error is reported as its own line.
	m.Update(statusLineResultMsg{tab: m.tab, err: errString("other failure")})
	lines = conversationLines(m)
	if !strings.Contains(lines, "status line: other failure") {
		t.Errorf("a distinct failure was not reported:\n%s", lines)
	}
}

func TestStatusLineTruncatesToWidth(t *testing.T) {
	m := newTestModel(t)
	m.statusText = strings.Repeat("x", 200)
	lines := m.statusScriptLine(20)
	if len(lines) != 1 {
		t.Fatalf("statusScriptLine returned %d lines, want one", len(lines))
	}
	if width := lipgloss.Width(lines[0]); width > 20 {
		t.Fatalf("status line is %d columns wide, want at most 20", width)
	}
}

func TestStatusLineNotConfiguredNoTick(t *testing.T) {
	m := newTestModel(t)
	if m.statusConfigured() {
		t.Fatal("a model with no status command reports one configured")
	}
	m.statusCmd = "status-script"
	if !m.statusConfigured() {
		t.Fatal("a model with a status command reports none configured")
	}
}

// errString is a trivial error with the given text.
type errString string

func (e errString) Error() string { return string(e) }
