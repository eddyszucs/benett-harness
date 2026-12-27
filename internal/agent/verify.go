package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// This file is the verification gate of the loop.
//
// A model that edits source files and answers without running a check has
// not shown that the change works. At the candidate-final branch of a
// non-delegated run, the gate looks at the edits that succeeded since the run
// started and at the checks that followed them: a successful foreground shell
// call with exit status 0 after the last edit means the work was checked.
// When it was not, the gate holds the answer back: it runs the configured
// verification command when the permission layer allows it without asking,
// or injects one short reminder that names the changed files, or forwards
// the output of a failed check. The gate is bounded by MaxReminders and
// never extends the run past the turn cap.
//
// A delegated (subagent) loop has no gate of its own: no reminder and no
// verification command. Its successful edits and checks are reported to the
// tracker of the parent loop, which it shares, so the parent's gate sees the
// work a child did — a model cannot skip verification by delegating the
// edit.
//
// The tracking is by tool name only; the command of a shell call is never
// parsed. Only successful calls of the report phase are recorded, in call
// order, so a refused or failed edit neither starts a gate nor verifies one.

const (
	// DefaultVerifyMaxReminders is how many times the gate may hold a
	// candidate answer back before letting it through.
	DefaultVerifyMaxReminders = 2

	// verifyTimeoutMS bounds the configured verification command. A check
	// that hangs must not hold the session: the shell tool kills it at the
	// timeout.
	verifyTimeoutMS = 60 * 1000

	// verifyOutputMaxBytes caps the output of a failed verification
	// command that is injected into the conversation.
	verifyOutputMaxBytes = 4 * 1024

	// verifyMaxNamedFiles caps how many changed files the reminder names.
	verifyMaxNamedFiles = 5
)

// VerifyOptions configures the verification gate of the loop.
type VerifyOptions struct {
	// Command is the check the gate runs when source files were edited
	// and the model offers an answer without a successful check after the
	// last edit. The command runs through the registered shell tool only
	// when the permission layer is configured and allows the call without
	// asking; an empty Command keeps the gate to reminders only.
	Command string

	// MaxReminders is how many times the gate may hold an answer back
	// before letting it through. Zero means DefaultVerifyMaxReminders.
	MaxReminders int
}

// verifyTracker is the verification state of a run.
//
// The parent loop owns the tracker and every loop that shares its run
// reports to it: a subagent's successful edits and shell checks are evidence
// for the parent's gate, even though the child has no gate of its own.
// Background agents report from their own goroutine while the parent runs,
// so every access is guarded by mu.
type verifyTracker struct {
	mu sync.Mutex

	// edited are the non-documentation paths written, in call order.
	edited []string

	// verified reports whether a successful foreground shell call with
	// exit status 0 followed the last recorded edit.
	verified bool

	// reminders is how many times the gate held an answer back in this
	// run.
	reminders int

	// version counts the recorded edits. A verification command that
	// started at one version only marks the run verified while no edit
	// landed since.
	version uint64
}

// newVerifyTracker returns an empty verification tracker.
func newVerifyTracker() *verifyTracker {
	return &verifyTracker{}
}

// reset clears the state for a new run of the loop that owns it.
func (t *verifyTracker) reset() {
	t.mu.Lock()
	t.edited = nil
	t.verified = false
	t.reminders = 0
	t.version = 0
	t.mu.Unlock()
}

// recordEdit records a successful edit of a path and invalidates a check
// that came before it.
func (t *verifyTracker) recordEdit(path string) {
	if path == "" || isVerifyDocPath(path) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.version++
	t.verified = false
	for _, existing := range t.edited {
		if existing == path {
			return
		}
	}
	t.edited = append(t.edited, path)
}

// recordCheck records a successful foreground shell call with exit status 0.
func (t *verifyTracker) recordCheck() {
	t.mu.Lock()
	t.verified = true
	t.mu.Unlock()
}

// snapshot returns what the gate reads: the edited files, whether a check
// followed the last edit, the reminders spent and the edit version.
func (t *verifyTracker) snapshot() (edited []string, verified bool, reminders int, version uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.edited...), t.verified, t.reminders, t.version
}

// markVerified marks the run verified when no edit was recorded after
// version. It reports whether the state was marked.
func (t *verifyTracker) markVerified(version uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.version != version {
		return false
	}
	t.verified = true
	return true
}

// countReminder records that the gate held an answer back once.
func (t *verifyTracker) countReminder() {
	t.mu.Lock()
	t.reminders++
	t.mu.Unlock()
}

// verifyDocExtensions are the file extensions that count as documentation:
// an edit to one of them does not start the gate.
var verifyDocExtensions = map[string]bool{
	".md":       true,
	".markdown": true,
	".mdx":      true,
	".txt":      true,
	".rst":      true,
	".adoc":     true,
	".org":      true,
}

// isVerifyDocPath reports whether a path counts as documentation.
//
// Classification is by the lowercased extension; a file without an extension
// is source, not documentation.
func isVerifyDocPath(path string) bool {
	return verifyDocExtensions[strings.ToLower(filepath.Ext(path))]
}

// verificationEnabled reports whether the gate is active for this loop.
func (l *Loop) verificationEnabled() bool {
	return l.verifyOpts != nil && !l.delegated && l.verify != nil
}

// observeVerification records the outcome of one successful tool call: the
// files an edit tool changed and a successful foreground shell call with exit
// status 0. It is called from the report phase of a batch, in call order, and
// only on success.
//
// The observation goes to the tracker of the loop, which is the parent's
// tracker for a subagent: a child has no gate of its own, but its work is
// evidence for the gate of the parent that delegated it.
func (l *Loop) observeVerification(call provider.Content, output string) {
	tracker := l.verify
	if tracker == nil {
		return
	}

	name := call.Name
	if l.tools != nil {
		if tool, ok := l.tools.Get(call.Name); ok {
			name = tools.PermissionName(tool)
		}
	}

	switch name {
	case "write_file", "edit_file":
		tracker.recordEdit(stringArgument(call.Input, "path"))
	case "apply_patch":
		for _, path := range applyPatchPaths(stringArgument(call.Input, "patch")) {
			tracker.recordEdit(path)
		}
	case "shell":
		// A background call returns a handle and no exit status; only a
		// foreground call that exited 0 is a successful check.
		if shellIsBackground(call.Input) {
			return
		}
		if shellExitStatus(output) == 0 {
			tracker.recordCheck()
		}
	}
}

// applyPatchPaths extracts the paths of the operations of an apply_patch
// call: every Add, Update and Delete marker between the Begin and End lines
// names a file the call changed. The scan is anchored the way the patch
// parser is, so marker text outside the patch is not an edit.
func applyPatchPaths(patch string) []string {
	lines := strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")

	start, end := -1, -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if start < 0 && trimmed == "*** Begin Patch" {
			start = i
			continue
		}
		if trimmed == "*** End Patch" {
			end = i
			break
		}
	}
	if start < 0 || end < 0 || end < start {
		return nil
	}

	var paths []string
	for _, line := range lines[start+1 : end] {
		trimmed := strings.TrimSpace(line)
		for _, prefix := range []string{"*** Add File:", "*** Update File:", "*** Delete File:"} {
			if !strings.HasPrefix(trimmed, prefix) {
				continue
			}
			if path := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)); path != "" {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

// shellIsBackground reports whether a shell call asked for background mode.
func shellIsBackground(input map[string]any) bool {
	value, ok := input["background"]
	if !ok {
		return false
	}
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	}
	return false
}

// verificationGate evaluates the gate at the candidate-final branch.
//
// It returns the text of the user message that holds the answer back and
// true when the gate extends the run. It returns "", false when the answer
// may proceed: the gate is off, nothing was edited, the edits were verified,
// or the reminder cap is reached.
func (l *Loop) verificationGate(ctx context.Context) (string, bool) {
	if !l.verificationEnabled() {
		return "", false
	}
	edited, verified, reminders, version := l.verify.snapshot()
	if len(edited) == 0 || verified {
		return "", false
	}
	if reminders >= l.verifyOpts.MaxReminders {
		return "", false
	}

	if command := strings.TrimSpace(l.verifyOpts.Command); command != "" {
		attempt := l.tryVerifyCommand(ctx, command)
		if attempt.ran {
			if attempt.passed {
				if l.verify.markVerified(version) {
					l.notice(fmt.Sprintf("verification command passed: %s", command))
					return "", false
				}
				// An edit landed while the command ran: the pass does
				// not cover it, so the gate falls through to the
				// reminder.
				l.notice("verification command passed, but an edit was recorded while it ran; asking for a check again")
			} else {
				l.verify.countReminder()
				return verifyFailureText(command, attempt.output, attempt.err), true
			}
		}
		// Skipped or not allowed: the notice already said why. Fall
		// through to the reminder.
	}

	l.verify.countReminder()
	// Re-snapshot: an edit recorded while a verification command ran is
	// not in the snapshot the gate started from, and the reminder must
	// name it.
	edited, _, _, _ = l.verify.snapshot()
	return verifyReminderText(edited), true
}

// verifyAttempt is the outcome of running the configured verification
// command.
type verifyAttempt struct {
	ran    bool
	passed bool
	output string
	err    error
}

// tryVerifyCommand runs the configured verification command through the
// registered shell tool when the session would allow the call without asking.
//
// The decision is read from the permission layer directly, with the agent
// rules of the loop: no approver is asked, no hook and no auto-review runs,
// and a prompt or a deny is a skip. The plan mode is read-only and skips the
// command as well, and a session without a permission layer skips it because
// nothing approved the call. A canceled run skips the command instead of
// reporting it as a failed check.
func (l *Loop) tryVerifyCommand(ctx context.Context, command string) verifyAttempt {
	if err := ctx.Err(); err != nil {
		l.notice("verification command skipped: the run was canceled: " + err.Error())
		return verifyAttempt{}
	}
	if l.mode() == permission.ModePlan {
		l.notice("verification command skipped: plan mode is read-only")
		return verifyAttempt{}
	}
	if l.permission == nil {
		l.notice("verification command skipped: no permission layer is configured")
		return verifyAttempt{}
	}
	decision, err := l.permission.Decide(l.withAgentRules(ctx), permission.ToolCall{
		Name: "shell",
		Args: map[string]any{"command": command},
	})
	if err != nil {
		l.notice("verification command skipped: the permission check failed: " + err.Error())
		return verifyAttempt{}
	}
	if decision != permission.Allow {
		l.notice(fmt.Sprintf("verification command skipped: the permission layer decided %s, not allow", decision))
		return verifyAttempt{}
	}
	if l.tools == nil {
		l.notice("verification command skipped: no shell tool is registered")
		return verifyAttempt{}
	}
	tool, ok := l.tools.Get("shell")
	if !ok || tool == nil {
		l.notice("verification command skipped: no shell tool is registered")
		return verifyAttempt{}
	}
	if err := ctx.Err(); err != nil {
		l.notice("verification command skipped: the run was canceled: " + err.Error())
		return verifyAttempt{}
	}

	output, err := tool.Run(ctx, map[string]any{
		"command":    command,
		"timeout_ms": verifyTimeoutMS,
	})
	if canceled := ctx.Err(); canceled != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		if canceled == nil {
			canceled = err
		}
		l.notice("verification command skipped: the run was canceled: " + canceled.Error())
		return verifyAttempt{}
	}

	// The verification command is a check of the session even though it
	// is not a call of the model: its result reaches the factory engine
	// as shell evidence, without hooks or an approver.
	l.observeVerifyResult(command, output, err != nil)

	if err != nil {
		return verifyAttempt{ran: true, output: output, err: err}
	}
	return verifyAttempt{ran: true, passed: shellExitStatus(output) == 0, output: output}
}

// observeVerifyResult hands the result of the verification command to the
// factory engine as the result of a shell call, so a closing step with a
// shell.result predicate is proven by the configured check.
func (l *Loop) observeVerifyResult(command, output string, isError bool) {
	if l.factories == nil {
		return
	}
	l.observeToolResult(provider.Content{
		Type:  provider.BlockToolUse,
		ID:    "verify-command",
		Name:  "shell",
		Input: map[string]any{"command": command},
	}, output, isError)
}

// verifyReminderText renders the one short reminder the gate sends when a
// candidate answer has no observed check after the last edit.
func verifyReminderText(files []string) string {
	shown := files
	extra := 0
	if len(shown) > verifyMaxNamedFiles {
		extra = len(shown) - verifyMaxNamedFiles
		shown = shown[:verifyMaxNamedFiles]
	}
	named := strings.Join(shown, ", ")
	if extra > 0 {
		named = fmt.Sprintf("%s and %d more", named, extra)
	}
	return fmt.Sprintf(
		"Verification: you changed %s, and no successful check observed after the last edit. "+
			"Run the relevant check (tests, build, lint) and confirm it passes before giving the final answer.",
		named)
}

// verifyFailureText renders the message the model reads when the configured
// verification command ran and failed. The text is redacted and the output is
// capped.
func verifyFailureText(command, output string, err error) string {
	body := output
	if err != nil {
		if strings.TrimSpace(body) == "" {
			body = err.Error()
		} else {
			body = body + "\n" + err.Error()
		}
	}
	body = capUTF8(strings.TrimSpace(session.Redact(body)), verifyOutputMaxBytes)

	var b strings.Builder
	fmt.Fprintf(&b, "The verification command failed: %s\n", command)
	if body != "" {
		b.WriteString("Output:\n")
		b.WriteString(body)
		b.WriteString("\n")
	}
	b.WriteString("Fix the failure and check again before giving the final answer.")
	return session.Redact(b.String())
}
