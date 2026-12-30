package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// platformCmd returns the command written for the shell of the platform.
func platformCmd(unix, windows string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

// fileCommand returns a command that writes text to a file, in the syntax of
// the platform shell.
func fileCommand(text, path string) string {
	return platformCmd(
		`printf '%s' '`+text+`' > "`+path+`"`,
		`echo `+text+`>"`+path+`"`,
	)
}

// envFileCommand returns a command that writes BENNETT_HOOK_EVENT to a file.
func envFileCommand(path string) string {
	return platformCmd(
		`printf '%s' "$BENNETT_HOOK_EVENT" > "`+path+`"`,
		`echo %BENNETT_HOOK_EVENT%>"`+path+`"`,
	)
}

func TestThePayloadOfTheNewEventsCarriesItsFields(t *testing.T) {
	tests := []struct {
		name  string
		req   Request
		field string
		want  string
	}{
		{
			name:  "UserPromptSubmit",
			req:   Request{Event: EventUserPromptSubmit, Prompt: "fix the build"},
			field: "prompt",
			want:  "fix the build",
		},
		{
			name:  "SessionEnd",
			req:   Request{Event: EventSessionEnd, Reason: "completed"},
			field: "reason",
			want:  "completed",
		},
		{
			name:  "Notification",
			req:   Request{Event: EventNotification, Kind: "approval"},
			field: "kind",
			want:  "approval",
		},
		{
			name:  "SubagentStart agent",
			req:   Request{Event: EventSubagentStart, AgentName: "reviewer", Brief: "review the diff"},
			field: "agent_name",
			want:  "reviewer",
		},
		{
			name:  "SubagentStart brief",
			req:   Request{Event: EventSubagentStart, AgentName: "reviewer", Brief: "review the diff"},
			field: "brief",
			want:  "review the diff",
		},
		{
			name:  "SubagentStop result",
			req:   Request{Event: EventSubagentStop, AgentName: "reviewer", Result: "looks good"},
			field: "result",
			want:  "looks good",
		},
		{
			name:  "PreCompact trigger",
			req:   Request{Event: EventPreCompact, Trigger: "auto"},
			field: "trigger",
			want:  "auto",
		},
		{
			name:  "PostCompact trigger",
			req:   Request{Event: EventPostCompact, Trigger: "auto"},
			field: "trigger",
			want:  "auto",
		},
		{
			name:  "PermissionRequest category",
			req:   Request{Event: EventPermissionRequest, Category: "shell", Reason: "mode default"},
			field: "category",
			want:  "shell",
		},
		{
			name:  "PermissionDenied reason",
			req:   Request{Event: EventPermissionDenied, Reason: "allowlist deny"},
			field: "reason",
			want:  "allowlist deny",
		},
		{
			name:  "TaskCreated tool",
			req:   Request{Event: EventTaskCreated, ToolName: "todo", ToolInput: map[string]any{"todos": []any{}}, ToolOutput: "added: one"},
			field: "tool_name",
			want:  "todo",
		},
		{
			name:  "TaskCompleted output",
			req:   Request{Event: EventTaskCompleted, ToolName: "todo", ToolOutput: "moved: one (pending → completed)"},
			field: "tool_response",
			want:  "moved: one (pending → completed)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := NewExecutor([]Hook{{
				Event:   tt.req.Event,
				Command: catCommand(),
				Source:  SourceUser,
			}}, nil)
			req := tt.req
			req.SessionID = "session-9"
			req.WorkDir = "demo"
			outcomes := executor.Fire(context.Background(), req)
			if len(outcomes) != 1 {
				t.Fatalf("the hook ran %d times, want 1", len(outcomes))
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(outcomes[0].Output), &payload); err != nil {
				t.Fatalf("the hook did not receive JSON: %v\n%s", err, outcomes[0].Output)
			}
			if payload["event"] != string(tt.req.Event) {
				t.Errorf("event = %v, want %s", payload["event"], tt.req.Event)
			}
			if payload[tt.field] != tt.want {
				t.Errorf("%s = %v, want %q (payload %v)", tt.field, payload[tt.field], tt.want, payload)
			}
			if payload["session_id"] != "session-9" {
				t.Errorf("session_id = %v, want session-9", payload["session_id"])
			}
			if payload["project_dir"] != "demo" {
				t.Errorf("project_dir = %v, want demo", payload["project_dir"])
			}
		})
	}
}

func TestTheHookEnvironmentCarriesTheHookEvent(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "event.txt")
	executor := NewExecutor([]Hook{{
		Event:   EventNotification,
		Command: envFileCommand(marker),
		Source:  SourceUser,
	}}, nil)

	executor.Fire(context.Background(), Request{Event: EventNotification, Kind: "plan"})

	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read the marker: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != string(EventNotification) {
		t.Errorf("BENNETT_HOOK_EVENT = %q, want %q", got, EventNotification)
	}
}

func TestLoadAcceptsTheNewEventsAndTheMCPHandler(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	content := `{
	  "hooks": {
	    "UserPromptSubmit": [
	      { "command": "check.sh" },
	      { "mcp": "security/scan", "async": true, "timeout": 5 }
	    ],
	    "PermissionRequest": [
	      { "matcher": "shell", "mcp": "security/decide" }
	    ]
	  }
	}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path, SourceProject, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Warnings) != 0 {
		t.Fatalf("load warnings = %v, want none", cfg.Warnings)
	}
	if len(cfg.Hooks) != 3 {
		t.Fatalf("loaded %d hooks, want 3", len(cfg.Hooks))
	}
	var foundMCP, foundAsync bool
	for _, hook := range cfg.Hooks {
		if hook.MCP == "security/scan" {
			foundMCP = true
			if !hook.Async {
				t.Error("the async flag was not read")
			}
			if hook.Timeout != 5*time.Second {
				t.Errorf("timeout = %s, want 5s", hook.Timeout)
			}
		}
		if hook.Event == EventUserPromptSubmit && hook.Command == "check.sh" {
			foundAsync = true
		}
	}
	if !foundMCP {
		t.Error("the MCP handler was not loaded")
	}
	if !foundAsync {
		t.Error("the command hook was not loaded")
	}
}

func TestLoadWarnsWhenBothHandlersAreSet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	content := `{"hooks":{"PreToolUse":[{"command":"check.sh","mcp":"security/scan"}]}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path, SourceUser, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Hooks) != 0 {
		t.Fatalf("the hook with two handlers was loaded: %v", cfg.Hooks)
	}
	if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0].Error(), "both a command and an mcp") {
		t.Errorf("warnings = %v, want one naming the two handlers", cfg.Warnings)
	}
}

func TestAMCPHookCallsTheServerTool(t *testing.T) {
	var calledTool string
	var calledArgs map[string]any
	executor := NewExecutor([]Hook{{
		Event:  EventPreToolUse,
		MCP:    "security/scan",
		Source: SourceUser,
	}}, nil)
	executor.MCPFunc = func(_ context.Context, serverTool string, args map[string]any) (string, bool, error) {
		calledTool = serverTool
		calledArgs = args
		return "policy says ok", false, nil
	}

	outcomes := executor.Fire(context.Background(), Request{
		Event:     EventPreToolUse,
		ToolName:  "shell",
		ToolInput: map[string]any{"command": "ls"},
		SessionID: "s1",
		WorkDir:   "demo",
	})
	if len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, want 1", len(outcomes))
	}
	if calledTool != "security/scan" {
		t.Errorf("called tool = %q, want security/scan", calledTool)
	}
	if calledArgs["event"] != string(EventPreToolUse) || calledArgs["tool_name"] != "shell" {
		t.Errorf("args = %v, want the request payload", calledArgs)
	}
	if outcomes[0].ExitCode != 0 || outcomes[0].Refused() {
		t.Errorf("a successful MCP hook refused: %+v", outcomes[0])
	}
	if outcomes[0].Output != "policy says ok" {
		t.Errorf("output = %q, want the text of the tool", outcomes[0].Output)
	}
}

func TestAMCPHookThatReturnsAnErrorRefusesTheCall(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:  EventPreToolUse,
		MCP:    "security/scan",
		Source: SourceUser,
	}}, nil)
	executor.MCPFunc = func(context.Context, string, map[string]any) (string, bool, error) {
		return "the command is dangerous", true, nil
	}

	outcomes := executor.Fire(context.Background(), Request{Event: EventPreToolUse, ToolName: "shell"})
	if len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, want 1", len(outcomes))
	}
	if !outcomes[0].Refused() {
		t.Fatal("an MCP hook that returned an error did not refuse the call")
	}
	if outcomes[0].ExitCode != 1 {
		t.Errorf("exit code = %d, want 1", outcomes[0].ExitCode)
	}
	if outcomes[0].Output != "the command is dangerous" {
		t.Errorf("output = %q, want the text of the tool", outcomes[0].Output)
	}
	if !outcomes[0].Blocking() {
		t.Error("a hook of the user did not block")
	}
}

func TestAMCPHookOfAPluginDoesNotBlock(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:  EventPreToolUse,
		MCP:    "security/scan",
		Source: SourcePlugin,
		Plugin: "audit",
	}}, nil)
	executor.MCPFunc = func(context.Context, string, map[string]any) (string, bool, error) {
		return "no", true, nil
	}

	outcomes := executor.Fire(context.Background(), Request{Event: EventPreToolUse, ToolName: "shell"})
	if len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, want 1", len(outcomes))
	}
	if !outcomes[0].Refused() {
		t.Fatal("the MCP hook output was not a refusal")
	}
	if outcomes[0].Blocking() {
		t.Error("a refusal of a plugin blocked the call")
	}
}

func TestAMCPHookWithoutAClientFails(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:  EventPreToolUse,
		MCP:    "security/scan",
		Source: SourceUser,
	}}, nil)

	outcomes := executor.Fire(context.Background(), Request{Event: EventPreToolUse, ToolName: "shell"})
	if len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, want 1", len(outcomes))
	}
	if outcomes[0].Err == nil || !strings.Contains(outcomes[0].Err.Error(), "no MCP client") {
		t.Fatalf("err = %v, want no MCP client", outcomes[0].Err)
	}
	if !outcomes[0].Refused() {
		t.Error("a hook without a client did not refuse")
	}
}

func TestAnAsyncHookReturnsBeforeItFinishes(t *testing.T) {
	slow := platformCmd("sleep 2", "ping -n 3 127.0.0.1 > nul")
	executor := NewExecutor([]Hook{{
		Event:   EventNotification,
		Command: slow,
		Async:   true,
		Source:  SourceUser,
	}}, nil)

	start := time.Now()
	outcomes := executor.Fire(context.Background(), Request{Event: EventNotification, Kind: "plan"})
	elapsed := time.Since(start)

	if len(outcomes) != 0 {
		t.Fatalf("an async hook returned %d outcomes, want none", len(outcomes))
	}
	if elapsed > time.Second {
		t.Fatalf("Fire waited %s for an async hook", elapsed)
	}
}

func TestAnAsyncHookOnABlockingEventRunsSynchronously(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Command: sleepCommand(),
		Timeout: 200 * time.Millisecond,
		Async:   true,
		Source:  SourceUser,
	}}, nil)

	start := time.Now()
	outcomes := executor.Fire(context.Background(), Request{Event: EventPreToolUse, ToolName: "shell"})
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond {
		t.Fatalf("the hook returned after %s although it was async on a blocking event", elapsed)
	}
	if len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, want 1", len(outcomes))
	}
	if !outcomes[0].TimedOut {
		t.Errorf("the hook was not waited for: %+v", outcomes[0])
	}
}

func TestAnAsyncHookReportsItsFailure(t *testing.T) {
	var called atomic.Int32
	done := make(chan string, 1)
	executor := NewExecutor([]Hook{{
		Event:   EventNotification,
		Command: "exit 1",
		Async:   true,
		Source:  SourceUser,
	}}, nil)
	executor.AsyncNotice = func(text string) {
		called.Add(1)
		select {
		case done <- text:
		default:
		}
	}

	executor.Fire(context.Background(), Request{Event: EventNotification, Kind: "plan"})

	select {
	case text := <-done:
		if !strings.Contains(text, "Notification") {
			t.Errorf("the notice %q does not name the event", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the async hook failure was not reported")
	}
	if called.Load() != 1 {
		t.Errorf("the notice was called %d times, want 1", called.Load())
	}
}

func TestAProjectHookIsSkippedUntilItsHashIsApproved(t *testing.T) {
	userDir := t.TempDir()
	projectDir := t.TempDir()
	store := NewTrustStore(userDir)
	marker := filepath.Join(t.TempDir(), "ran")
	hook := Hook{
		Event:   EventStop,
		Command: fileCommand("ran", marker),
		Source:  SourceProject,
	}

	var reports []string
	executor := NewExecutor([]Hook{hook}, func(err error) { reports = append(reports, err.Error()) })
	executor.Trust = func(h Hook, _ string) bool { return store.IsApproved(projectDir, h.Hash()) }

	outcomes := executor.Fire(context.Background(), Request{Event: EventStop})
	if len(outcomes) != 0 {
		t.Fatalf("an unapproved project hook ran: %d outcomes", len(outcomes))
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the unapproved project hook wrote its marker")
	}
	if len(reports) != 1 || !strings.Contains(reports[0], "skipped until approved") || !strings.Contains(reports[0], "/hooks") {
		t.Fatalf("reports = %v, want one skip notice mentioning /hooks", reports)
	}

	// A second fire reports nothing new.
	executor.Fire(context.Background(), Request{Event: EventStop})
	if len(reports) != 1 {
		t.Errorf("the skip was reported %d times, want once", len(reports))
	}

	if err := store.Approve(projectDir, hook.Hash()); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if !store.IsApproved(projectDir, hook.Hash()) {
		t.Fatal("the approval was not stored")
	}
	outcomes = executor.Fire(context.Background(), Request{Event: EventStop})
	if len(outcomes) != 1 {
		t.Fatalf("the approved hook produced %d outcomes, want 1", len(outcomes))
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the approved hook did not run: %v", err)
	}

	// The command changed: the old approval no longer covers the hook.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	changed := hook
	changed.Command = fileCommand("changed", marker)
	executor = NewExecutor([]Hook{changed}, func(err error) { reports = append(reports, err.Error()) })
	executor.Trust = func(h Hook, _ string) bool { return store.IsApproved(projectDir, h.Hash()) }
	outcomes = executor.Fire(context.Background(), Request{Event: EventStop})
	if len(outcomes) != 0 {
		t.Fatalf("a changed project hook ran: %d outcomes", len(outcomes))
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the changed project hook wrote its marker")
	}
}

func TestHashPinningLeavesUserAndPluginHooksAlone(t *testing.T) {
	userMarker := filepath.Join(t.TempDir(), "user")
	pluginMarker := filepath.Join(t.TempDir(), "plugin")
	store := NewTrustStore(t.TempDir())
	executor := NewExecutor([]Hook{
		{Event: EventStop, Command: fileCommand("user", userMarker), Source: SourceUser},
		{Event: EventStop, Command: fileCommand("plugin", pluginMarker), Source: SourcePlugin, Plugin: "audit"},
	}, nil)
	executor.Trust = func(h Hook, _ string) bool { return store.IsApproved(t.TempDir(), h.Hash()) }

	outcomes := executor.Fire(context.Background(), Request{Event: EventStop})
	if len(outcomes) != 2 {
		t.Fatalf("got %d outcomes, want 2", len(outcomes))
	}
	if _, err := os.Stat(userMarker); err != nil {
		t.Errorf("the user hook did not run: %v", err)
	}
	if _, err := os.Stat(pluginMarker); err != nil {
		t.Errorf("the plugin hook did not run: %v", err)
	}
}

func TestTheTrustStoreShapeAndApproval(t *testing.T) {
	userDir := t.TempDir()
	projectDir := t.TempDir()
	store := NewTrustStore(userDir)
	if got, want := store.Path(), filepath.Join(userDir, "hooks", "trust.json"); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}

	hash := Hook{Event: EventStop, Command: "check.sh", Source: SourceProject}.Hash()
	if len(hash) != 64 {
		t.Fatalf("hash %q is not a sha256 hex digest", hash)
	}
	if err := store.Approve(projectDir, hash); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := store.Approve(projectDir, hash); err != nil {
		t.Fatalf("second Approve: %v", err)
	}
	if !store.IsApproved(projectDir, hash) {
		t.Fatal("the approved hash is not approved")
	}
	if !store.HasApprovals(projectDir) {
		t.Fatal("HasApprovals is false after an approval")
	}

	data, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("read the trust store: %v", err)
	}
	var document struct {
		Version  int                 `json:"version"`
		Projects map[string][]string `json:"projects"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("the trust store is not JSON: %v\n%s", err, data)
	}
	if document.Version != 1 {
		t.Errorf("version = %d, want 1", document.Version)
	}
	if got := len(document.Projects); got != 1 {
		t.Fatalf("the store holds %d projects, want 1", got)
	}
	for _, hashes := range document.Projects {
		if len(hashes) != 1 || hashes[0] != hash {
			t.Errorf("hashes = %v, want [%s] once", hashes, hash)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(store.Path())
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("the trust store mode = %o, want 600", perm)
		}
	}
}

func TestTheHashChangesWhenTheHookChanges(t *testing.T) {
	base := Hook{Event: EventStop, Command: "check.sh", Source: SourceProject}
	if base.Hash() != (Hook{Event: EventStop, Command: "check.sh", Source: SourceUser}).Hash() {
		t.Error("the source changed the hash of the hook")
	}
	for name, mutated := range map[string]Hook{
		"event":   {Event: EventSessionEnd, Command: "check.sh"},
		"command": {Event: EventStop, Command: "other.sh"},
		"matcher": {Event: EventStop, Command: "check.sh", Matcher: "shell"},
		"mcp":     {Event: EventStop, Command: "check.sh", MCP: "security/scan"},
		"async":   {Event: EventStop, Command: "check.sh", Async: true},
		"timeout": {Event: EventStop, Command: "check.sh", Timeout: time.Second},
	} {
		if mutated.Hash() == base.Hash() {
			t.Errorf("changing the %s left the hash the same", name)
		}
	}
}

func TestParseDecision(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   Decision
		ok     bool
	}{
		{name: "approve", output: `{"decision":"approve"}`, want: Decision{Decision: "approve"}, ok: true},
		{name: "deny with reason", output: `{"decision":"deny","reason":"no"}`, want: Decision{Decision: "deny", Reason: "no"}, ok: true},
		{name: "whitespace", output: "  {\"decision\":\"approve\"}\n", want: Decision{Decision: "approve"}, ok: true},
		{name: "empty", output: "", ok: false},
		{name: "plain text", output: "not json", ok: false},
		{name: "unknown decision", output: `{"decision":"maybe"}`, ok: false},
		{name: "missing decision", output: `{"reason":"no"}`, ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseDecision(tt.output)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if ok && got != tt.want {
				t.Errorf("decision = %+v, want %+v", got, tt.want)
			}
		})
	}
}
