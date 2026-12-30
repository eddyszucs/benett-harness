// The background mode of the shell tool.
//
// A long-running command — a dev server, a watcher, a slow build — must not
// block the agent until the timeout expires. The shell tool therefore
// starts it, hands back a handle, and the agent reads the output later
// with shell_output.

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/env"
	limitpkg "github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/shell"
)

const (
	// maxBackgroundOutput is how much output a background job keeps. The
	// tail is kept, because the last lines of a server log are the
	// interesting ones.
	maxBackgroundOutput = 256 * 1024

	// maxBackgroundJobs is how many background jobs one session keeps.
	// The table is a convenience, not a queue: a session that starts more
	// jobs than this is a session that forgot to stop them.
	maxBackgroundJobs = 32
)

// backgroundJob is one command running in the background.
type backgroundJob struct {
	// handle is the name the agent uses to reach the job.
	handle string

	// cmd is the running command.
	cmd *exec.Cmd

	// done is closed when the command exits.
	done chan struct{}

	mu sync.Mutex
	// output holds the output collected so far.
	output []byte
	// dropped counts the bytes that were dropped from the front.
	dropped int
	// err is the result of the command.
	err error
}

// append collects output of the job.
func (j *backgroundJob) append(chunk []byte) {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.output = append(j.output, chunk...)
	if len(j.output) > maxBackgroundOutput {
		drop := len(j.output) - maxBackgroundOutput
		j.output = append([]byte{}, j.output[drop:]...)
		j.dropped += drop
	}
}

// snapshot returns the output collected so far and the state of the job.
// running reports whether the command is still alive.
func (j *backgroundJob) running() bool {
	select {
	case <-j.done:
		return false
	default:
		return true
	}
}

func (j *backgroundJob) snapshot() (output string, dropped int, running bool, exit int) {
	j.mu.Lock()
	defer j.mu.Unlock()

	select {
	case <-j.done:
		running = false
	default:
		running = true
	}

	exit = 0
	if j.err != nil {
		var exitErr *exec.ExitError
		if errors.As(j.err, &exitErr) {
			exit = exitErr.ExitCode()
		} else {
			exit = -1
		}
	}
	return string(j.output), j.dropped, running, exit
}

// jobWriter feeds the output of a background job into its buffer.
type jobWriter struct {
	job *backgroundJob
}

// Write implements io.Writer.
func (w *jobWriter) Write(p []byte) (int, error) {
	w.job.append(p)
	return len(p), nil
}

// startBackground starts the command and returns the job without waiting
// for it.
func (t *Shell) startBackground(command string) (*backgroundJob, error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, fmt.Errorf("shell: the shell is closed")
	}
	t.pruneFinishedLocked()
	if len(t.jobs) >= maxBackgroundJobs {
		t.mu.Unlock()
		return nil, fmt.Errorf("shell: %d background jobs are already running, stop one before starting another", maxBackgroundJobs)
	}
	t.mu.Unlock()

	cmd := shell.Command(command)
	if t.workDir != "" {
		cmd.Dir = t.workDir
	}
	cmd.Env = env.Safe(t.envAllow, t.envValues)
	job := &backgroundJob{cmd: cmd, done: make(chan struct{})}

	writer := &jobWriter{job: job}
	cmd.Stdout = writer
	cmd.Stderr = writer

	if t.sandbox != nil {
		if err := t.sandbox.Wrap(cmd); err != nil {
			return nil, fmt.Errorf("shell: sandbox: %w", err)
		}
	}
	if err := cmd.Start(); err != nil {
		if t.sandbox != nil {
			t.sandbox.Release(cmd)
		}
		return nil, fmt.Errorf("shell: start %q: %w", command, err)
	}
	if t.sandbox != nil {
		t.sandbox.Release(cmd)
	}

	go func() {
		err := cmd.Wait()
		job.mu.Lock()
		job.err = err
		job.mu.Unlock()
		close(job.done)
	}()

	t.mu.Lock()
	defer t.mu.Unlock()
	t.addJobLocked(job)
	return job, nil
}

// pruneFinishedLocked drops finished jobs from the table when it is full.
// The caller holds t.mu.
func (t *Shell) pruneFinishedLocked() {
	if len(t.jobs) < maxBackgroundJobs {
		return
	}
	for handle, job := range t.jobs {
		if !job.running() {
			delete(t.jobs, handle)
		}
	}
}

// addJobLocked assigns the next handle to job and stores it in the table.
// The caller holds t.mu.
func (t *Shell) addJobLocked(job *backgroundJob) string {
	t.seq++
	job.handle = fmt.Sprintf("shell_%d", t.seq)
	t.jobs[job.handle] = job
	return job.handle
}

// promoteBackground registers a running foreground command as a background
// job when the shell is open and the table has room. It reports false
// otherwise, leaving the caller to keep waiting in the foreground.
func (t *Shell) promoteBackground(job *backgroundJob) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return "", false
	}
	t.pruneFinishedLocked()
	if len(t.jobs) >= maxBackgroundJobs {
		return "", false
	}
	return t.addJobLocked(job), true
}

// Close stops every background job, removes the spilled outputs of
// truncated runs, and refuses new work.
func (t *Shell) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	jobs := make([]*backgroundJob, 0, len(t.jobs))
	for _, job := range t.jobs {
		jobs = append(jobs, job)
	}
	t.jobs = map[string]*backgroundJob{}
	spills := t.spills
	t.spills = nil
	t.mu.Unlock()
	for _, path := range spills {
		_ = os.Remove(path)
	}

	for _, job := range jobs {
		if job.running() {
			shell.Kill(job.cmd)
		}
	}
	for _, job := range jobs {
		select {
		case <-job.done:
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

// BackgroundJobView is one background job as a reader of the job table
// sees it: its handle, whether it still runs, and how it ended when it
// did. The command line is not part of the view: the job table never
// stored it, and a restoration block names handles, not commands.
type BackgroundJobView struct {
	Handle  string
	Running bool
	Exit    int
}

// BackgroundLister is implemented by a tool that keeps background jobs a
// reader can list: the shell, with its background mode. Listing is
// read-only metadata, like the deferred catalog the loop already reads
// from its tools.
type BackgroundLister interface {
	BackgroundJobs() []BackgroundJobView
}

// BackgroundJobs lists the background jobs of the shell in handle order.
func (t *Shell) BackgroundJobs() []BackgroundJobView {
	t.mu.Lock()
	jobs := make([]*backgroundJob, 0, len(t.jobs))
	for _, job := range t.jobs {
		jobs = append(jobs, job)
	}
	t.mu.Unlock()

	views := make([]BackgroundJobView, 0, len(jobs))
	for _, job := range jobs {
		_, _, running, exit := job.snapshot()
		views = append(views, BackgroundJobView{Handle: job.handle, Running: running, Exit: exit})
	}
	sortBackgroundJobs(views)
	return views
}

// sortBackgroundJobs orders job views by their numeric handle suffix, so
// shell_2 precedes shell_10.
func sortBackgroundJobs(views []BackgroundJobView) {
	seq := func(handle string) int {
		n, err := strconv.Atoi(strings.TrimPrefix(handle, "shell_"))
		if err != nil {
			return 0
		}
		return n
	}
	sort.Slice(views, func(i, j int) bool { return seq(views[i].Handle) < seq(views[j].Handle) })
}

// job returns the background job with the given handle.
func (t *Shell) job(handle string) (*backgroundJob, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	job, ok := t.jobs[handle]
	return job, ok
}

// ShellOutput reads the output of a background command.
type ShellOutput struct {
	shell *Shell
}

// NewShellOutput returns the shell_output tool of a shell tool.
func NewShellOutput(shell *Shell) *ShellOutput {
	return &ShellOutput{shell: shell}
}

// Name implements tools.Tool.
func (t *ShellOutput) Name() string { return "shell_output" }

// Policy implements PolicyProvider.
func (t *ShellOutput) Policy() ToolPolicy {
	return ToolPolicy{
		ReadOnly: true,
		Polling:  true,
		Category: "shell",
		Subagent: SubagentInherited,
	}
}

// Description implements tools.Tool.
func (t *ShellOutput) Description() string {
	return "Read the output of a command started in the background with the shell tool. " +
		"The handle is the one the shell tool returned. " +
		"The output is everything the command has written so far, and the state says " +
		"whether it is still running and how it ended."
}

// ConcurrencySafe reports that the tool may run in parallel with others: the
// job table of the shell is guarded by its mutex and every job guards its
// own output buffer.
func (t *ShellOutput) ConcurrencySafe(map[string]any) bool { return true }

// Schema implements tools.Tool.
func (t *ShellOutput) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"handle": map[string]any{
				"type":        "string",
				"description": "Handle of the background command, e.g. \"shell_1\".",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Byte offset to start from. Defaults to the beginning of the output.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of bytes to return. Defaults to the whole output.",
			},
		},
		"required": []string{"handle"},
	}
}

// Run implements tools.Tool.
func (t *ShellOutput) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "shell_output"); err != nil {
		return "", err
	}
	handle, err := requireString("shell_output", args, "handle")
	if err != nil {
		return "", err
	}
	offset, hasOffset, err := optionalInt("shell_output", args, "offset")
	if err != nil {
		return "", err
	}
	limit, hasLimit, err := optionalInt("shell_output", args, "limit")
	if err != nil {
		return "", err
	}
	if hasOffset && offset < 0 {
		return "", fmt.Errorf("shell_output: %s: offset must not be negative, got %d", handle, offset)
	}
	if hasLimit && limit < 0 {
		return "", fmt.Errorf("shell_output: %s: limit must not be negative, got %d", handle, limit)
	}

	job, ok := t.shell.job(handle)
	if !ok {
		return "", fmt.Errorf("shell_output: unknown handle %q", handle)
	}

	output, dropped, running, exit := job.snapshot()

	if hasOffset && offset > len(output) {
		return "", fmt.Errorf("shell_output: %s: offset %d is beyond the end of the output (%d bytes)", handle, offset, len(output))
	}
	if hasOffset {
		output = output[offset:]
	}

	truncated := 0
	if hasLimit && limit < len(output) {
		// The cut is UTF-8-safe: it may stop short of the byte
		// limit at a rune boundary, and what was omitted is
		// measured against the cut actually returned.
		total := len(output)
		output = limitpkg.Prefix(output, limit)
		truncated = total - len(output)
	}

	var b strings.Builder
	if dropped > 0 {
		fmt.Fprintf(&b, "%s [%d earlier bytes dropped]\n", ellipsis, dropped)
	}
	b.WriteString(output)
	if truncated > 0 {
		fmt.Fprintf(&b, "\n%s [truncated %d bytes]\n", ellipsis, truncated)
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteByte('\n')
	}
	if running {
		b.WriteString("still running\n")
	} else {
		fmt.Fprintf(&b, "exit status %d\n", exit)
	}
	return b.String(), nil
}

// ShellStop stops a background command.
type ShellStop struct {
	shell *Shell
}

// NewShellStop returns the shell_stop tool of a shell tool.
func NewShellStop(shell *Shell) *ShellStop {
	return &ShellStop{shell: shell}
}

// Name implements tools.Tool.
func (t *ShellStop) Name() string { return "shell_stop" }

// Policy implements PolicyProvider.
func (t *ShellStop) Policy() ToolPolicy {
	return ToolPolicy{
		Category: "shell",
		Subagent: SubagentInherited,
	}
}

// Description implements tools.Tool.
func (t *ShellStop) Description() string {
	return "Stop a command running in the background and release its handle. " +
		"The whole process tree is stopped, so the children of the command die with it. " +
		"Stopping a command that already ended is reported, not an error."
}

// Schema implements tools.Tool.
func (t *ShellStop) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"handle": map[string]any{
				"type":        "string",
				"description": "Handle of the background command, e.g. \"shell_1\".",
			},
		},
		"required": []string{"handle"},
	}
}

// Run implements tools.Tool.
func (t *ShellStop) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "shell_stop"); err != nil {
		return "", err
	}
	handle, err := requireString("shell_stop", args, "handle")
	if err != nil {
		return "", err
	}

	job, ok := t.shell.job(handle)
	if !ok {
		return "", fmt.Errorf("shell_stop: unknown handle %q", handle)
	}

	select {
	case <-job.done:
		t.shell.mu.Lock()
		delete(t.shell.jobs, handle)
		t.shell.mu.Unlock()
		return fmt.Sprintf("%s already finished\n", handle), nil
	default:
	}

	shell.Kill(job.cmd)
	select {
	case <-job.done:
	case <-ctx.Done():
		return "", fmt.Errorf("shell_stop: %s: %w", handle, ctx.Err())
	}

	t.shell.mu.Lock()
	delete(t.shell.jobs, handle)
	t.shell.mu.Unlock()

	return fmt.Sprintf("stopped %s\n", handle), nil
}
