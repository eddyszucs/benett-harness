package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writeHooksFile writes a hooks.json in a temporary directory and returns its
// path.
func writeHooksFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write the hooks file: %v", err)
	}
	return path
}

// TestLoadMissingFileIsNotAnError checks that a session without hooks is the
// normal case and not a failure.
func TestLoadMissingFileIsNotAnError(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), FileName), SourceUser, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Hooks) != 0 {
		t.Fatalf("the file does not exist, but it has %d hooks", len(cfg.Hooks))
	}
}

// TestLoadReadsTheHooks checks that the events, the matchers and the commands
// of a file reach the hooks.
func TestLoadReadsTheHooks(t *testing.T) {
	path := writeHooksFile(t, `{
	  "hooks": {
	    "PreToolUse": [
	      { "matcher": "shell", "command": "check.sh", "timeout": 15 }
	    ],
	    "Stop": [ { "command": "bye.sh" } ]
	  }
	}`)

	cfg, err := Load(path, SourceProject, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Warnings) != 0 {
		t.Fatalf("the file is valid, but it has the warnings %v", cfg.Warnings)
	}
	if len(cfg.Hooks) != 2 {
		t.Fatalf("the file has two commands, but %d hooks were read", len(cfg.Hooks))
	}

	pre := findHook(t, cfg.Hooks, EventPreToolUse)
	if pre.Matcher != "shell" {
		t.Errorf("the matcher is %q, want %q", pre.Matcher, "shell")
	}
	if pre.Command != "check.sh" {
		t.Errorf("the command is %q, want %q", pre.Command, "check.sh")
	}
	if pre.Timeout != 15*time.Second {
		t.Errorf("the timeout is %s, want %s", pre.Timeout, 15*time.Second)
	}
	if pre.Source != SourceProject {
		t.Errorf("the source is %q, want %q", pre.Source, SourceProject)
	}
	if pre.Path != path {
		t.Errorf("the path is %q, want %q", pre.Path, path)
	}
}

// findHook returns the hook of an event.
//
// The hooks of a file are sorted, so the order is stable, but a test that
// looks the hook up does not depend on it.
func findHook(t *testing.T, hooks []Hook, event Event) Hook {
	t.Helper()

	for _, hook := range hooks {
		if hook.Event == event {
			return hook
		}
	}
	t.Fatalf("the file has no %s hook: %v", event, hooks)
	return Hook{}
}

// TestTheHooksOfAFileAreSorted checks that the hooks of a file come in the
// same order every time.
//
// The events of a file are read from a map, and the order of a map changes
// from run to run. The first hook that refuses a call is the one the model
// reads, so the order of the hooks is part of the behavior.
func TestTheHooksOfAFileAreSorted(t *testing.T) {
	path := writeHooksFile(t, `{
	  "hooks": {
	    "Stop": [ { "command": "b.sh" } ],
	    "PreToolUse": [ { "command": "a.sh" }, { "command": "c.sh" } ]
	  }
	}`)

	cfg, err := Load(path, SourceUser, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []string{"a.sh", "c.sh", "b.sh"}
	if len(cfg.Hooks) != len(want) {
		t.Fatalf("the file has %d hooks, want %d", len(cfg.Hooks), len(want))
	}
	for i, command := range want {
		if cfg.Hooks[i].Command != command {
			t.Errorf("the hook %d is %q, want %q", i, cfg.Hooks[i].Command, command)
		}
	}
}

// TestLoadWarnsAboutAnUnknownEvent checks that an event the harness does not
// know is reported and does not take the file down.
func TestLoadWarnsAboutAnUnknownEvent(t *testing.T) {
	path := writeHooksFile(t, `{
	  "hooks": {
	    "BeforeTheWorld": [ { "command": "nope.sh" } ],
	    "Stop": [ { "command": "bye.sh" } ]
	  }
	}`)

	cfg, err := Load(path, SourceUser, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Warnings) != 1 {
		t.Fatalf("the file names one unknown event, but it has %d warnings", len(cfg.Warnings))
	}
	if !strings.Contains(cfg.Warnings[0].Error(), "BeforeTheWorld") {
		t.Errorf("the warning %q does not name the unknown event", cfg.Warnings[0])
	}
	if len(cfg.Hooks) != 1 {
		t.Fatalf("the good hook of the file was lost: %d hooks", len(cfg.Hooks))
	}
}

// TestLoadWarnsAboutAMissingCommand checks that a command without a command
// line is reported and skipped.
func TestLoadWarnsAboutAMissingCommand(t *testing.T) {
	path := writeHooksFile(t, `{
	  "hooks": {
	    "PreToolUse": [ { "matcher": "shell" }, { "command": "  " } ]
	  }
	}`)

	cfg, err := Load(path, SourceUser, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Warnings) != 2 {
		t.Fatalf("the file has two broken entries, but it has %d warnings", len(cfg.Warnings))
	}
	if len(cfg.Hooks) != 0 {
		t.Fatalf("the file has no command, but it has %d hooks", len(cfg.Hooks))
	}
}

// TestLoadReportsAMalformedFile checks that a file that is not JSON is an
// error, so the caller can report it and carry on.
func TestLoadReportsAMalformedFile(t *testing.T) {
	path := writeHooksFile(t, "{ this is not json")

	if _, err := Load(path, SourceUser, ""); err == nil {
		t.Fatal("a malformed file was accepted")
	}
}

// TestMatcher checks which tools a hook runs for.
func TestMatcher(t *testing.T) {
	tests := []struct {
		name    string
		matcher string
		tool    string
		want    bool
	}{
		{name: "an empty matcher takes every tool", matcher: "", tool: "shell", want: true},
		{name: "a star takes every tool", matcher: "*", tool: "read_file", want: true},
		{name: "the name of the tool", matcher: "shell", tool: "shell", want: true},
		{name: "another tool", matcher: "shell", tool: "read_file", want: false},
		{name: "the name of the tool is not a prefix", matcher: "shell", tool: "shellx", want: false},
		{name: "a pattern", matcher: "read_.*", tool: "read_file", want: true},
		{name: "a pattern that does not match", matcher: "read_.*", tool: "write_file", want: false},
		{name: "an alternation", matcher: "read_file|write_file", tool: "write_file", want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hook := Hook{Event: EventPreToolUse, Matcher: tc.matcher}
			if got := hook.Matches(tc.tool); got != tc.want {
				t.Errorf("the matcher %q matches %q: %v, want %v", tc.matcher, tc.tool, got, tc.want)
			}
		})
	}
}

// TestExecutorSkipsAHookWithABrokenMatcher checks that a hook that could
// never be selected is reported and does not run.
func TestExecutorSkipsAHookWithABrokenMatcher(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Matcher: "([",
		Command: "echo hello",
	}}, nil)

	if len(executor.Warnings()) != 1 {
		t.Fatalf("the matcher is broken, but there are %d warnings", len(executor.Warnings()))
	}
	if len(executor.Hooks()) != 0 {
		t.Fatalf("the broken hook is still in the executor")
	}
}

// TestExecutorRunsTheHookOfTheEvent checks that only the hooks of the event
// run, and only for the tools their matcher names.
func TestExecutorRunsTheHookOfTheEvent(t *testing.T) {
	executor := NewExecutor([]Hook{
		{Event: EventPreToolUse, Matcher: "shell", Command: "echo pre"},
		{Event: EventPostToolUse, Matcher: "*", Command: "echo post"},
	}, nil)

	outcomes := executor.Fire(context.Background(), Request{
		Event:    EventPreToolUse,
		ToolName: "read_file",
	})
	if len(outcomes) != 0 {
		t.Fatalf("the matcher names another tool, but %d hooks ran", len(outcomes))
	}

	outcomes = executor.Fire(context.Background(), Request{
		Event:    EventPreToolUse,
		ToolName: "shell",
	})
	if len(outcomes) != 1 {
		t.Fatalf("the hook of the tool ran %d times", len(outcomes))
	}
	if outcomes[0].Refused() {
		t.Errorf("the hook exited with the status %d, but it refused", outcomes[0].ExitCode)
	}
}

// TestExecutorPassesTheArgumentsOnStandardInput checks that the arguments of
// the call reach the hook, and that the environment carries the session.
func TestExecutorPassesTheArgumentsOnStandardInput(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Matcher: "shell",
		Command: catCommand(),
	}}, nil)

	outcomes := executor.Fire(context.Background(), Request{
		Event:     EventPreToolUse,
		ToolName:  "shell",
		ToolInput: map[string]any{"command": "ls -la"},
		SessionID: "session-1",
		WorkDir:   "/tmp/project",
	})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(outcomes[0].Output), &payload); err != nil {
		t.Fatalf("the hook did not read a JSON payload: %v\n%s", err, outcomes[0].Output)
	}
	if payload["tool_name"] != "shell" {
		t.Errorf("the payload names the tool %v, want shell", payload["tool_name"])
	}
	if payload["event"] != string(EventPreToolUse) {
		t.Errorf("the payload names the event %v, want %s", payload["event"], EventPreToolUse)
	}
	if payload["session_id"] != "session-1" {
		t.Errorf("the payload names the session %v, want session-1", payload["session_id"])
	}
	input, ok := payload["tool_input"].(map[string]any)
	if !ok {
		t.Fatalf("the payload has no arguments: %v", payload["tool_input"])
	}
	if input["command"] != "ls -la" {
		t.Errorf("the arguments are %v, want the command of the call", input["tool_input"])
	}
}

// TestExecutorPassesTheEnvironment checks that the hook finds the directory
// of the session and the id of the session in its environment.
func TestExecutorPassesTheEnvironment(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventSessionStart,
		Command: envEchoCommand(),
	}}, nil)

	outcomes := executor.Fire(context.Background(), Request{
		Event:     EventSessionStart,
		SessionID: "session-7",
		WorkDir:   "demo-project",
	})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}
	if !strings.Contains(outcomes[0].Output, "session-7") {
		t.Errorf("the output %q does not carry the session", outcomes[0].Output)
	}
	if !strings.Contains(outcomes[0].Output, "demo") {
		t.Errorf("the output %q does not carry the directory of the session", outcomes[0].Output)
	}
}

// TestExecutorReportsARefusal checks that a hook that exits with a non-zero
// status refuses the call.
func TestExecutorReportsARefusal(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Command: "echo refused && exit 3",
	}}, nil)

	outcomes := executor.Fire(context.Background(), Request{
		Event:    EventPreToolUse,
		ToolName: "shell",
	})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}
	outcome := outcomes[0]
	if !outcome.Refused() {
		t.Fatalf("the hook exited with the status %d, but it did not refuse", outcome.ExitCode)
	}
	if outcome.ExitCode != 3 {
		t.Errorf("the hook exited with the status %d, want 3", outcome.ExitCode)
	}
	if !strings.Contains(outcome.Output, "refused") {
		t.Errorf("the output %q does not carry what the hook said", outcome.Output)
	}
}

// TestOutcomeBlocking checks who may refuse a call.
func TestOutcomeBlocking(t *testing.T) {
	tests := []struct {
		name   string
		source Source
		want   bool
	}{
		{name: "the user may refuse", source: SourceUser, want: true},
		{name: "the project may refuse", source: SourceProject, want: true},
		{name: "a plugin may not refuse", source: SourcePlugin, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outcome := Outcome{Hook: Hook{Event: EventPreToolUse, Source: tc.source}, ExitCode: 1}
			if got := outcome.Blocking(); got != tc.want {
				t.Errorf("the refusal blocks: %v, want %v", got, tc.want)
			}
		})
	}
}

// TestExecutorKillsAHookThatTakesTooLong checks that a hook that hangs is
// stopped and reported: a check that did not happen is not a check that
// passed.
func TestExecutorKillsAHookThatTakesTooLong(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Command: sleepCommand(),
		Timeout: 300 * time.Millisecond,
	}}, nil)

	start := time.Now()
	outcomes := executor.Fire(context.Background(), Request{
		Event:    EventPreToolUse,
		ToolName: "shell",
	})
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Fatalf("the call took %s, the timeout did not stop the hook", elapsed)
	}
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}
	outcome := outcomes[0]
	if !outcome.TimedOut {
		t.Fatalf("the hook was not reported as timed out: %+v", outcome)
	}
	if !outcome.Refused() {
		t.Fatal("a hook that timed out did not refuse the call")
	}
}

// TestExecutorReportsACommandThatCannotRun checks that a hook that cannot
// start at all refuses the call and is reported.
func TestExecutorReportsACommandThatCannotRun(t *testing.T) {
	reported := 0
	executor := NewExecutor([]Hook{{
		Event:   EventSessionStart,
		Command: "this-command-does-not-exist-anywhere",
	}}, func(error) { reported++ })

	outcomes := executor.Fire(context.Background(), Request{Event: EventSessionStart})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}
	if !outcomes[0].Refused() {
		t.Fatal("a hook that could not run did not refuse")
	}
	if reported != 1 {
		t.Fatalf("the failure was reported %d times, want 1", reported)
	}
}

// TestIsCredentialName checks which names say that they carry a credential.
//
// The rule is on the name: the harness cannot know what a value holds, but
// a name that says "key" or "token" is a credential everywhere.
func TestIsCredentialName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "MINIMAX_API_KEY", want: true},
		{name: "ANTHROPIC_API_KEY", want: true},
		{name: "OPENROUTER_API_KEY", want: true},
		{name: "GITHUB_TOKEN", want: true},
		{name: "MY_SECRET", want: true},
		{name: "DB_PASSWORD", want: true},
		{name: "DB_PASSWD", want: true},
		{name: "APP_CREDENTIALS", want: true},
		{name: "APP_CREDENTIAL", want: true},
		{name: "API_KEY", want: true},
		{name: "TOKEN", want: true},
		{name: "SECRET", want: true},
		{name: "PASSWORD", want: true},
		{name: "AWS_SECRET_ACCESS_KEY", want: true},
		{name: "AWS_SESSION_TOKEN", want: true},
		{name: "PATH", want: false},
		{name: "HOME", want: false},
		{name: "TERM", want: false},
		{name: "LANG", want: false},
		{name: "BENNETT_SESSION_ID", want: false},
		{name: "CLAUDE_PROJECT_DIR", want: false},
		{name: "API_KEYSTORE", want: false},
		{name: "TOKENIZER", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCredentialName(tc.name); got != tc.want {
				t.Errorf("the name %q carries a credential: %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// TestHookEnvDropsTheCredentials checks that the environment of a hook
// carries no credential.
//
// A hook is a third party: a hook of a project is committed to the
// repository and a hook of a plugin comes from outside, so either of them
// is able to print the key that pays for the session. A third party does
// not read the credential of the user.
func TestHookEnvDropsTheCredentials(t *testing.T) {
	names := []string{
		"MINIMAX_API_KEY",
		"ANTHROPIC_API_KEY",
		"GITHUB_TOKEN",
		"MY_SECRET",
		"DB_PASSWORD",
		"DB_PASSWD",
		"APP_CREDENTIALS",
		"APP_CREDENTIAL",
		"API_KEY",
		"TOKEN",
		"SECRET",
		"PASSWORD",
		"AWS_SECRET_ACCESS_KEY",
		"AWS_SESSION_TOKEN",
	}

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "the-secret")

			env := envMap(hookEnv())
			if value, ok := env[name]; ok {
				t.Errorf("the environment of the hook carries %s=%s", name, value)
			}
		})
	}
}

// TestHookEnvKeepsTheAllowedVariables checks that a hook sees the
// variables of the machine and nothing else.
func TestHookEnvKeepsTheAllowedVariables(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("BENNETT_HOOK_TEST_UNDECLARED", "undeclared")

	env := envMap(hookEnv())

	if env["TERM"] != "xterm-256color" {
		t.Errorf("TERM = %q, want the value of the machine", env["TERM"])
	}
	if _, ok := env["BENNETT_HOOK_TEST_UNDECLARED"]; ok {
		t.Error("the environment of the hook carries a variable it did not ask for")
	}
	if _, ok := os.LookupEnv("PATH"); ok {
		if _, ok := env["PATH"]; !ok {
			t.Error("the environment of the hook has no PATH")
		}
	}
}

// TestHookEnvCarriesTheContractVariables checks that the variables the
// hook contract promises are always there.
//
// A hook needs the directory of the session and the identity of the
// session, whatever the environment of the machine holds.
func TestHookEnvCarriesTheContractVariables(t *testing.T) {
	env := envMap(hookEnv(
		"CLAUDE_PROJECT_DIR=/tmp/project",
		"BENNETT_SESSION_ID=session-1",
		"BENNETT_EVENT=SessionStart",
		"BENNETT_TOOL_NAME=shell",
	))

	want := map[string]string{
		"CLAUDE_PROJECT_DIR": "/tmp/project",
		"BENNETT_SESSION_ID": "session-1",
		"BENNETT_EVENT":      "SessionStart",
		"BENNETT_TOOL_NAME":  "shell",
	}
	for name, value := range want {
		if env[name] != value {
			t.Errorf("%s = %q, want %q", name, env[name], value)
		}
	}
}

// TestExecutorDoesNotGiveTheCredentialToAHook checks that a hook does not
// see the key of the user.
//
// The hook prints its whole environment, so this is the check that the
// credential does not reach a third party.
func TestExecutorDoesNotGiveTheCredentialToAHook(t *testing.T) {
	t.Setenv("MINIMAX_API_KEY", "the-secret-key")

	command := "set"
	if runtime.GOOS != "windows" {
		command = "env"
	}

	executor := NewExecutor([]Hook{{
		Event:   EventSessionStart,
		Command: command,
	}}, nil)

	outcomes := executor.Fire(context.Background(), Request{
		Event:     EventSessionStart,
		SessionID: "session-1",
		WorkDir:   "demo-project",
	})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}
	if outcomes[0].Err != nil {
		t.Fatalf("the hook failed: %v", outcomes[0].Err)
	}
	if strings.Contains(outcomes[0].Output, "the-secret-key") {
		t.Errorf("the hook saw the credential of the user:\n%s", outcomes[0].Output)
	}
	if !strings.Contains(outcomes[0].Output, "CLAUDE_PROJECT_DIR") {
		t.Errorf("the hook did not see the directory of the session:\n%s", outcomes[0].Output)
	}
}

// envMap turns an environment into a map.
func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		out[name] = value
	}
	return out
}
