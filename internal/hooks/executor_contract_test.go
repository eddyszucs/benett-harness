package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/shell"
)

// hooksDirWith writes a hooks.json in a directory and returns the
// directory.
//
// The directory is the unit the plugins and the projects are mounted on, so
// a test that reads the hooks of a directory needs one.
func hooksDirWith(t *testing.T, content string) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write the hooks file: %v", err)
	}
	return dir
}

// TestLoadDirReadsTheHooksOfADirectory checks that the hooks of a
// directory are read from its hooks.json.
func TestLoadDirReadsTheHooksOfADirectory(t *testing.T) {
	dir := hooksDirWith(t, `{
	  "hooks": {
	    "PreToolUse": [ { "matcher": "shell", "command": "check.sh" } ]
	  }
	}`)

	cfg, err := LoadDir(dir, SourceProject, "")
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if len(cfg.Hooks) != 1 {
		t.Fatalf("the directory has one command, but %d hooks were read", len(cfg.Hooks))
	}
	if cfg.Hooks[0].Command != "check.sh" {
		t.Errorf("the command = %q, want check.sh", cfg.Hooks[0].Command)
	}
	if cfg.Hooks[0].Source != SourceProject {
		t.Errorf("the source = %q, want %q", cfg.Hooks[0].Source, SourceProject)
	}
}

// TestLoadDirOfADirectoryWithoutHooks checks that a directory without a
// hooks.json has no hooks.
//
// A project without hooks is the normal case and not a failure.
func TestLoadDirOfADirectoryWithoutHooks(t *testing.T) {
	cfg, err := LoadDir(t.TempDir(), SourceUser, "")
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if len(cfg.Hooks) != 0 {
		t.Errorf("the directory has no hooks.json, but %d hooks were read", len(cfg.Hooks))
	}
}

// TestLoadReadsTheAwkwardFiles checks the files that hold no hooks but are
// not missing.
//
// An empty file is a file a user has opened and not filled in, and a file
// with a byte order mark was written by an editor on Windows.
func TestLoadReadsTheAwkwardFiles(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "an empty file", content: ""},
		{name: "a file with only whitespace", content: "  \n\t\n"},
		{name: "a file with a byte order mark", content: "\xef\xbb\xbf" + `{"hooks":{"Stop":[{"command":"bye.sh"}]}}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), FileName)
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}

			cfg, err := Load(path, SourceUser, "")
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if len(cfg.Warnings) != 0 {
				t.Errorf("the file has %d warnings, want none: %v", len(cfg.Warnings), cfg.Warnings)
			}
		})
	}
}

// TestLoadReportsAFileThatCannotBeRead checks that a hooks.json that cannot
// be read is an error.
//
// The caller reports it and carries on, so it has to know that the file is
// there and that it could not be read.
func TestLoadReportsAFileThatCannotBeRead(t *testing.T) {
	// A directory where the file should be: the file can be opened and
	// it cannot be read.
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Load(path, SourceUser, ""); err == nil {
		t.Fatal("Load returned no error for a hooks file that cannot be read")
	}
}

// TestDescribeNamesTheOriginOfTheHook checks the sentence a model reads
// about the hook that refused a call.
//
// The sentence says who decided: the user, the project or a plugin.
func TestDescribeNamesTheOriginOfTheHook(t *testing.T) {
	tests := []struct {
		name string
		hook Hook
		want string
	}{
		{
			name: "a hook of the user",
			hook: Hook{Source: SourceUser},
			want: "the user",
		},
		{
			name: "a hook of the project",
			hook: Hook{Source: SourceProject},
			want: "the project",
		},
		{
			name: "a hook of a plugin",
			hook: Hook{Source: SourcePlugin, Plugin: "web"},
			want: `the plugin "web"`,
		},
		{
			name: "a hook of an unknown source",
			hook: Hook{Source: Source("somewhere")},
			want: "the user",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.hook.Describe(); got != tt.want {
				t.Errorf("Describe() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestAMatcherThatIsNotARegexNeverMatches checks that a hook with a broken
// matcher matches no tool.
//
// A hook that cannot be selected never runs, and it is reported when the
// executor is built.
func TestAMatcherThatIsNotARegexNeverMatches(t *testing.T) {
	hook := Hook{Event: EventPreToolUse, Matcher: "(["}

	if hook.Matches("shell") {
		t.Error("the hook with a broken matcher matched a tool")
	}
}

// TestNewExecutorCapsTheTimeoutOfAHook checks that a hook that asks for
// more than the longest a hook may run is capped and reported.
//
// The cap is a rule of the harness: a hook cannot hold the session for an
// hour because its file says so.
func TestNewExecutorCapsTheTimeoutOfAHook(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventStop,
		Command: "echo hi",
		Timeout: MaxTimeout + time.Minute,
	}}, nil)

	if len(executor.Warnings()) != 1 {
		t.Fatalf("the hook asks for too much, but there are %d warnings", len(executor.Warnings()))
	}
	if !strings.Contains(executor.Warnings()[0].Error(), "longest a hook may run") {
		t.Errorf("the warning %q does not name the cap", executor.Warnings()[0])
	}

	hooks := executor.Hooks()
	if len(hooks) != 1 {
		t.Fatalf("the executor holds %d hooks, want 1", len(hooks))
	}
	if hooks[0].Timeout != MaxTimeout {
		t.Errorf("the timeout = %s, want the cap of %s", hooks[0].Timeout, MaxTimeout)
	}
}

// TestTheExitCodeOfARefusal checks the statuses that refuse a call.
//
// Every status that is not zero is a refusal, and the status is the one
// the hook exited with.
func TestTheExitCodeOfARefusal(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    int
	}{
		{name: "the first status", command: "exit 1", want: 1},
		{name: "the second status", command: "exit 2", want: 2},
		{name: "the third status", command: "exit 3", want: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := NewExecutor([]Hook{{
				Event:   EventPreToolUse,
				Command: tt.command,
			}}, nil)

			outcomes := executor.Fire(context.Background(), Request{
				Event:    EventPreToolUse,
				ToolName: "shell",
			})
			if len(outcomes) != 1 {
				t.Fatalf("the hook ran %d times", len(outcomes))
			}

			outcome := outcomes[0]
			if outcome.ExitCode != tt.want {
				t.Errorf("the exit code = %d, want %d", outcome.ExitCode, tt.want)
			}
			if !outcome.Refused() {
				t.Error("the hook exited with a status that is not zero, but it did not refuse")
			}
			if !strings.Contains(outcome.Failure().Error(), "exited with the status") {
				t.Errorf("the failure = %q, want it to name the status", outcome.Failure())
			}
		})
	}
}

// TestACommandThatDoesNotExistRefusesTheCall checks that a hook whose
// command is not there refuses the call.
//
// A check that did not happen is not a check that passed.
func TestACommandThatDoesNotExistRefusesTheCall(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Command: "this-command-does-not-exist-anywhere",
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
		t.Fatalf("the command does not exist, but the call was not refused: %+v", outcome)
	}
	if outcome.ExitCode == 0 {
		t.Errorf("the exit code = 0, want a status that is not zero")
	}
	if outcome.Output == "" {
		t.Error("the shell said nothing about the command it could not find")
	}
}

// TestTheFailureOfAnOutcome checks the three reasons a hook can refuse a
// call.
//
// The sentence is what the model reads, so it has to say what happened.
func TestTheFailureOfAnOutcome(t *testing.T) {
	tests := []struct {
		name    string
		outcome Outcome
		want    string
	}{
		{
			name: "the hook timed out",
			outcome: Outcome{
				Hook:     Hook{Event: EventPreToolUse, Source: SourceUser, Timeout: time.Second},
				TimedOut: true,
			},
			want: "timed out after 1s and was killed",
		},
		{
			name: "the hook could not run",
			outcome: Outcome{
				Hook: Hook{Event: EventPreToolUse, Source: SourceProject},
				Err:  errors.New("the shell is gone"),
			},
			want: "the shell is gone",
		},
		{
			name: "the hook exited with a status",
			outcome: Outcome{
				Hook:     Hook{Event: EventPreToolUse, Source: SourcePlugin, Plugin: "web"},
				ExitCode: 7,
			},
			want: "exited with the status 7",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.outcome.Failure()
			if got == nil {
				t.Fatal("Failure returned no error")
			}
			if !strings.Contains(got.Error(), tt.want) {
				t.Errorf("the failure = %q, want it to say %q", got, tt.want)
			}
		})
	}
}

// TestARefusalWithoutAReportIsNotAFailure checks that a refusal of a hook
// that is not about a call is reported to nobody when there is nobody to
// report to.
//
// The report belongs to the program that owns the terminal, and a session
// without one has no report.
func TestARefusalWithoutAReportIsNotAFailure(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventStop,
		Command: "exit 3",
	}}, nil)

	outcomes := executor.Fire(context.Background(), Request{Event: EventStop})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}
	if !outcomes[0].Refused() {
		t.Errorf("the hook exited with the status %d, but it did not refuse", outcomes[0].ExitCode)
	}
}

// TestSetReportReceivesTheProblemsOfTheHooks checks that the report
// function can be installed after the executor was built.
//
// The interactive session installs it when the session starts, because the
// report belongs to the program that owns the terminal.
func TestSetReportReceivesTheProblemsOfTheHooks(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventStop,
		Command: "exit 3",
	}}, nil)

	var reported []error
	executor.SetReport(func(err error) {
		reported = append(reported, err)
	})

	executor.Fire(context.Background(), Request{Event: EventStop})

	if len(reported) != 1 {
		t.Fatalf("the hook refused %d times, want 1 report", len(reported))
	}
	if !strings.Contains(reported[0].Error(), "the user") {
		t.Errorf("the report %q does not name who refused", reported[0])
	}
}

// TestThePayloadOfAHookCarriesTheWholeCall checks what a hook reads on its
// standard input.
//
// The arguments of the call reach the hook as JSON, and the plugin of the
// hook is named so that a hook of a plugin knows where it came from.
func TestThePayloadOfAHookCarriesTheWholeCall(t *testing.T) {
	tests := []struct {
		name      string
		hook      Hook
		request   Request
		wantField string
		wantValue string
		wantGone  string
	}{
		{
			name: "the plugin of the hook is named",
			hook: Hook{Event: EventPreToolUse, Command: catCommand(), Source: SourcePlugin, Plugin: "web"},
			request: Request{
				Event:    EventPreToolUse,
				ToolName: "web_search",
			},
			wantField: "plugin",
			wantValue: "web",
		},
		{
			name: "a hook of the user has no plugin",
			hook: Hook{Event: EventPreToolUse, Command: catCommand(), Source: SourceUser},
			request: Request{
				Event:    EventPreToolUse,
				ToolName: "web_search",
			},
			wantGone: "plugin",
		},
		{
			name: "the output of the tool is carried",
			hook: Hook{Event: EventPostToolUse, Command: catCommand(), Source: SourceUser},
			request: Request{
				Event:      EventPostToolUse,
				ToolName:   "read_file",
				ToolOutput: "the file holds 12 bytes",
			},
			wantField: "tool_response",
			wantValue: "the file holds 12 bytes",
		},
		{
			name: "the directory of the session is carried",
			hook: Hook{Event: EventSessionStart, Command: catCommand(), Source: SourceUser},
			request: Request{
				Event:   EventSessionStart,
				WorkDir: "/tmp/demo-project",
			},
			wantField: "project_dir",
			wantValue: "/tmp/demo-project",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := NewExecutor([]Hook{tt.hook}, nil)

			outcomes := executor.Fire(context.Background(), tt.request)
			if len(outcomes) != 1 {
				t.Fatalf("the hook ran %d times", len(outcomes))
			}

			var payload map[string]any
			if err := json.Unmarshal([]byte(outcomes[0].Output), &payload); err != nil {
				t.Fatalf("the hook did not read a JSON payload: %v\n%s", err, outcomes[0].Output)
			}

			if tt.wantGone != "" {
				if _, ok := payload[tt.wantGone]; ok {
					t.Errorf("the payload carries %s: %v", tt.wantGone, payload[tt.wantGone])
				}
				return
			}
			if payload[tt.wantField] != tt.wantValue {
				t.Errorf("the payload carries %s = %v, want %q", tt.wantField, payload[tt.wantField], tt.wantValue)
			}
		})
	}
}

// TestAHookWhosePayloadCannotBeEncodedRefusesTheCall checks that a call
// with arguments that are not JSON refuses the call.
//
// The hook cannot be told what the call is, so it cannot check it.
func TestAHookWhosePayloadCannotBeEncodedRefusesTheCall(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Command: catCommand(),
	}}, nil)

	outcomes := executor.Fire(context.Background(), Request{
		Event:     EventPreToolUse,
		ToolName:  "shell",
		ToolInput: map[string]any{"broken": make(chan int)},
	})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}

	outcome := outcomes[0]
	if outcome.Err == nil {
		t.Fatalf("the payload could not be encoded, but the hook did not fail: %+v", outcome)
	}
	if outcome.ExitCode != -1 {
		t.Errorf("the exit code = %d, want -1", outcome.ExitCode)
	}
	if !outcome.Refused() {
		t.Error("a hook that could not be told what the call is did not refuse it")
	}
}

// TestAHookThatIsCanceledRefusesTheCall checks that a hook that is
// canceled stops and refuses the call.
//
// The session was ended while the hook was running, and the check did not
// happen.
func TestAHookThatIsCanceledRefusesTheCall(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPreToolUse,
		Command: sleepCommand(),
		Timeout: time.Minute,
	}}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	defer cancel()

	outcomes := executor.Fire(ctx, Request{
		Event:    EventPreToolUse,
		ToolName: "shell",
	})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times", len(outcomes))
	}

	outcome := outcomes[0]
	if outcome.Err == nil {
		t.Fatalf("the hook was canceled, but it did not fail: %+v", outcome)
	}
	if !strings.Contains(outcome.Err.Error(), "canceled") {
		t.Errorf("the error = %q, want it to say the hook was canceled", outcome.Err)
	}
	if !outcome.Refused() {
		t.Error("a hook that was canceled did not refuse the call")
	}
}

// A non-blocking hook whose run was canceled is not a failed hook: the run
// ended, and reporting its kill as a failure would blame the configuration
// of the user for a cancellation.
func TestACanceledNonBlockingHookIsNotReportedAsAFailure(t *testing.T) {
	reported := 0
	executor := NewExecutor([]Hook{{
		Event:   EventPostToolUse,
		Command: sleepCommand(),
		Timeout: time.Minute,
	}}, func(error) { reported++ })

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	defer cancel()

	outcomes := executor.Fire(ctx, Request{Event: EventPostToolUse, ToolName: "shell", ToolOutput: "ok"})
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times, want 1", len(outcomes))
	}
	if !outcomes[0].Refused() {
		t.Errorf("the canceled hook did not stop: %+v", outcomes[0])
	}
	if reported != 0 {
		t.Errorf("the canceled hook was reported as a failure %d times, want 0", reported)
	}
}

// TestCapOutputCutsAnOversizedOutput checks that the output of a hook is
// cut and that the cut is announced.
//
// A hook that writes a lot must not flood the terminal, and the reader has
// to know that the output was cut.
func TestCapOutputCutsAnOversizedOutput(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "an output that fits",
			output: "hello",
			want:   "hello",
		},
		{
			name:   "an output that is cut",
			output: strings.Repeat("x", maxOutput+10),
			want:   "\n[truncated 10 bytes]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := capOutput(tt.output)
			if tt.output == "hello" {
				if got != tt.want {
					t.Errorf("capOutput = %q, want %q", got, tt.want)
				}
				return
			}
			if !strings.HasSuffix(got, tt.want) {
				t.Errorf("capOutput does not end with %q", tt.want)
			}
			if len(got) != maxOutput+len(tt.want) {
				t.Errorf("the cut output holds %d bytes, want %d", len(got), maxOutput+len(tt.want))
			}
		})
	}
}

// TestExitCodeReadsTheStatusOfACommand checks the two shapes of a failure
// of a command.
//
// A command that ran and failed has a status, and a command that could not
// run has no status at all.
func TestExitCodeReadsTheStatusOfACommand(t *testing.T) {
	t.Run("a command that ran", func(t *testing.T) {
		cmd := shell.Command("exit 3")
		err := cmd.Run()

		code, failure := exitCode(err)
		if code != 3 {
			t.Errorf("the status = %d, want 3", code)
		}
		if failure != nil {
			t.Errorf("the failure = %v, want none", failure)
		}
	})

	t.Run("a command that could not run", func(t *testing.T) {
		boom := errors.New("the shell is gone")

		code, failure := exitCode(boom)
		if code != -1 {
			t.Errorf("the status = %d, want -1", code)
		}
		if !errors.Is(failure, boom) {
			t.Errorf("the failure = %v, want the error of the command", failure)
		}
	})

	t.Run("a command that worked", func(t *testing.T) {
		code, failure := exitCode(nil)
		if code != 0 {
			t.Errorf("the status = %d, want 0", code)
		}
		if failure != nil {
			t.Errorf("the failure = %v, want none", failure)
		}
	})
}
