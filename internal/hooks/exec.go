package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/shell"
)

const (
	// DefaultTimeout is how long a hook may run when its file does not
	// say otherwise.
	DefaultTimeout = 30 * time.Second
	// MaxTimeout is the longest a hook may run. A file that asks for
	// more is capped, and the cap is reported.
	MaxTimeout = 10 * time.Minute
	// maxOutput is how much output of a hook is kept. A hook that
	// writes more is cut, and the cut is announced in the output.
	maxOutput = 32 * 1024
)

// Executor runs the hooks of a session.
//
// The executor is safe for concurrent use: the hooks of a session run one
// after the other, but a session may have several requests in flight.
type Executor struct {
	hooks    []compiled
	timeout  time.Duration
	report   func(error)
	warnings []error
}

// compiled is a hook with its matcher compiled.
type compiled struct {
	hook    Hook
	matcher *regexp.Regexp
}

// NewExecutor returns an executor for the hooks of a session.
//
// The report function receives the problems of the hooks: a command that
// could not run and a command that was killed because it took too long. It
// may be nil.
//
// A hook with a matcher that is not a regular expression is skipped and
// reported: a hook that cannot be selected would never run, and a silent
// hook is a trap.
func NewExecutor(hooks []Hook, report func(error)) *Executor {
	e := &Executor{timeout: DefaultTimeout, report: report}
	for _, hook := range hooks {
		pattern, err := compileMatcher(hook.Matcher)
		if err != nil {
			e.warn(fmt.Errorf("the matcher %q of the %s hook of %s is not a regular expression: %w",
				hook.Matcher, hook.Event, hook.Path, err))
			continue
		}
		if hook.Timeout > MaxTimeout {
			e.warn(fmt.Errorf("the %s hook of %s asks for %s, the longest a hook may run is %s",
				hook.Event, hook.Path, hook.Timeout, MaxTimeout))
			hook.Timeout = MaxTimeout
		}
		e.hooks = append(e.hooks, compiled{hook: hook, matcher: pattern})
	}
	return e
}

// Warnings returns the problems found while the executor was built.
func (e *Executor) Warnings() []error {
	return e.warnings
}

// SetReport sets the function that receives the problems of the hooks.
//
// The interactive session installs it when the session starts, because the
// report belongs to the program that owns the terminal.
func (e *Executor) SetReport(report func(error)) {
	e.report = report
}

// Hooks returns the hooks the executor runs.
func (e *Executor) Hooks() []Hook {
	hooks := make([]Hook, 0, len(e.hooks))
	for _, entry := range e.hooks {
		hooks = append(hooks, entry.hook)
	}
	return hooks
}

// Fire runs the hooks of an event and returns what they said.
//
// The hooks of PreToolUse run for the tool of the request. The hooks of the
// other events run for every call, because they are not about a call.
//
// A hook that refuses a call it may not refuse is reported: the user has to
// know that a third party asked for something.
func (e *Executor) Fire(ctx context.Context, req Request) []Outcome {
	var outcomes []Outcome
	for _, entry := range e.hooks {
		if entry.hook.Event != req.Event {
			continue
		}
		if req.ToolName != "" && !matchTool(entry.matcher, req.ToolName) {
			continue
		}
		outcome := e.run(ctx, entry.hook, req)
		outcomes = append(outcomes, outcome)
		if outcome.Refused() && req.Event != EventPreToolUse {
			e.reportf(fmt.Errorf("%s: %w", entry.hook.Describe(), outcome.Failure()))
		}
	}
	return outcomes
}

// run executes one hook and returns what it produced.
func (e *Executor) run(ctx context.Context, hook Hook, req Request) Outcome {
	payload, err := json.Marshal(newRequestPayload(req, hook))
	if err != nil {
		return Outcome{Hook: hook, ExitCode: -1, Err: fmt.Errorf("encode the payload of the %s hook: %w", hook.Event, err)}
	}

	timeout := hook.Timeout
	if timeout <= 0 {
		timeout = e.timeout
	}

	cmd := shell.Command(hook.Command)
	if req.WorkDir != "" {
		// A hook of the session runs in the project of that session,
		// not in whatever directory the process happens to sit in.
		if info, statErr := os.Stat(req.WorkDir); statErr == nil && info.IsDir() {
			cmd.Dir = req.WorkDir
		}
	}
	cmd.Env = hookEnv(
		"CLAUDE_PROJECT_DIR="+req.WorkDir,
		"BENNETT_SESSION_ID="+req.SessionID,
		"BENNETT_EVENT="+string(hook.Event),
		"BENNETT_TOOL_NAME="+req.ToolName,
	)
	cmd.Stdin = strings.NewReader(string(payload))
	out := limit.NewWriter(maxOutput)
	cmd.Stdout = out
	cmd.Stderr = out

	if err := cmd.Start(); err != nil {
		return Outcome{Hook: hook, ExitCode: -1, Err: fmt.Errorf("start the %s hook: %w", hook.Event, err)}
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-done:
		code, failure := exitCode(err)
		return Outcome{Hook: hook, ExitCode: code, Output: boundedOutput(out), Err: failure}
	case <-ctx.Done():
		shell.Kill(cmd)
		waitForKill(done)
		return Outcome{Hook: hook, ExitCode: -1, Output: boundedOutput(out),
			Err: fmt.Errorf("the %s hook was canceled: %w", hook.Event, ctx.Err())}
	case <-timer.C:
		shell.Kill(cmd)
		waitForKill(done)
		return Outcome{Hook: hook, ExitCode: -1, Output: boundedOutput(out), TimedOut: true}
	}
}

// hookEnvNames are the environment variables a hook process may see.
//
// The list is short on purpose. A hook is a third party: a hook of a
// project is committed to the repository and a hook of a plugin comes
// from outside, so either of them is able to print the key that pays for
// the session. A hook that needs a variable of the harness reads it from
// the payload on its standard input, or from the variables the hook
// contract promises.
var hookEnvNames = []string{
	"PATH",
	"HOME",
	"USERPROFILE",
	"TMPDIR",
	"TEMP",
	"TMP",
	"SYSTEMROOT",
	"WINDIR",
	"COMSPEC",
	"PATHEXT",
	"SHELL",
	"LANG",
	"LC_ALL",
	"TERM",
}

// credentialSuffixes are the endings of the names of the variables that
// carry a credential.
//
// The rule is on the name and not on the value: the harness cannot know
// what a value holds, but a name that says "key" or "token" is a
// credential everywhere.
var credentialSuffixes = []string{
	"_API_KEY",
	"_TOKEN",
	"_SECRET",
	"_PASSWORD",
	"_PASSWD",
	"_CREDENTIALS",
	"_CREDENTIAL",
}

// credentialNames are the names that carry a credential without an ending
// that names them.
var credentialNames = map[string]bool{
	"API_KEY":               true,
	"TOKEN":                 true,
	"SECRET":                true,
	"PASSWORD":              true,
	"AWS_SECRET_ACCESS_KEY": true,
	"AWS_SESSION_TOKEN":     true,
}

// hookEnv builds the environment of a hook process.
//
// The environment of the harness is not inherited: only the variables on
// the list are passed on, and the variables whose name says that they
// carry a credential are dropped even when they are on the list. The
// variables of the hook contract are added at the end.
//
// The rationale is the same as the one of the permission rules: a hook is
// a third party, and a third party does not read the credential of the
// user.
func hookEnv(contract ...string) []string {
	env := make([]string, 0, len(hookEnvNames)+len(contract))

	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}

		upper := strings.ToUpper(name)
		if isCredentialName(upper) {
			continue
		}
		if !slices.Contains(hookEnvNames, upper) {
			continue
		}

		env = append(env, name+"="+value)
	}

	return append(env, contract...)
}

// isCredentialName reports whether the name of a variable says that it
// carries a credential.
func isCredentialName(name string) bool {
	if credentialNames[name] {
		return true
	}
	for _, suffix := range credentialSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// waitForKill waits for the killed hook to be reaped, but not forever: a
// grandchild that still holds the output pipe must not block the session.
func waitForKill(done <-chan error) {
	select {
	case err := <-done:
		// The hook was killed, so its status says nothing useful here:
		// the caller reports the timeout or the cancellation.
		_ = err
	case <-time.After(2 * time.Second):
	}
}

// warn records a problem of the executor.
func (e *Executor) warn(err error) {
	e.warnings = append(e.warnings, err)
}

// reportf hands a problem of a hook to the report function.
func (e *Executor) reportf(err error) {
	if e.report == nil {
		return
	}
	e.report(err)
}

// Failure renders the reason of a refusal in a sentence a model reads.
func (o Outcome) Failure() error {
	switch {
	case o.TimedOut:
		return fmt.Errorf("the %s hook of %s timed out after %s and was killed", o.Hook.Event, o.Hook.Describe(), o.Hook.Timeout)
	case o.Err != nil:
		return fmt.Errorf("the %s hook of %s failed: %w", o.Hook.Event, o.Hook.Describe(), o.Err)
	default:
		return fmt.Errorf("the %s hook of %s exited with the status %d", o.Hook.Event, o.Hook.Describe(), o.ExitCode)
	}
}

// requestPayload is what a hook reads on its standard input.
type requestPayload struct {
	SessionID  string         `json:"session_id"`
	Event      Event          `json:"event"`
	ToolName   string         `json:"tool_name,omitempty"`
	ToolInput  map[string]any `json:"tool_input,omitempty"`
	ToolOutput string         `json:"tool_response,omitempty"`
	ProjectDir string         `json:"project_dir"`
	Plugin     string         `json:"plugin,omitempty"`
}

// newRequestPayload turns the request of a hook into what it reads.
//
// The plugin is the plugin of the hook, not of the request: a hook of the
// user has no plugin, and the field is left out.
func newRequestPayload(req Request, hook Hook) requestPayload {
	return requestPayload{
		SessionID:  req.SessionID,
		Event:      req.Event,
		ToolName:   req.ToolName,
		ToolInput:  req.ToolInput,
		ToolOutput: req.ToolOutput,
		ProjectDir: req.WorkDir,
		Plugin:     hook.Plugin,
	}
}

// exitCode reads the status the command exited with.
func exitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return -1, err
}

// boundedOutput renders a bounded writer and announces any cut.
func boundedOutput(out *limit.Writer) string {
	text := out.String()
	if out.Dropped() > 0 {
		text += fmt.Sprintf("\n[truncated %d bytes]", out.Dropped())
	}
	return text
}

// capOutput cuts an oversized output and says how much was dropped.
//
// It is kept for callers that already hold a complete string. The executor
// itself uses the bounded writer so the string never grows in the first
// place.
func capOutput(output string) string {
	if len(output) <= maxOutput {
		return output
	}
	dropped := len(output) - maxOutput
	return output[:maxOutput] + fmt.Sprintf("\n[truncated %d bytes]", dropped)
}
