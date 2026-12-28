package agent

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// This file is the structured state of the session that follows a
// compaction. The summary replaces the head of the conversation, and the
// state block in the system prompt gives the model back the concrete facts
// the summary may have compressed: the task list, the files it changed, the
// checks that passed, the failures that are still open, the permission mode
// and the state of the working tree.
//
// The block is rendered only after a compaction and is never written to the
// transcript: the transcript keeps the tool calls and their results, and the
// tracker is rebuilt from them on resume. The rebuild sees only the messages
// that survived the head of the conversation: edits and checks absorbed into
// the summary before the compaction are not reconstructed (the summary's
// verification and failed-attempts sections carry them), whereas the live
// tracker kept everything it saw across the compaction. A subagent loop is
// delegated and keeps no state of its own: edits made only by a subagent are
// not in the parent's Files changed list, because the tracker is not shared
// with the child.

const (
	// stateMaxChecks is how many successful shell checks are kept.
	stateMaxChecks = 3

	// stateMaxFailures is how many unresolved failures are kept.
	stateMaxFailures = 5

	// stateMaxTodos caps the task list items rendered in the state block.
	stateMaxTodos = 20

	// stateMaxFiles caps the changed files rendered in the state block.
	stateMaxFiles = 20

	// stateMaxGitLines caps the lines of the rendered git state, the branch
	// line and the truncation marker included.
	stateMaxGitLines = 20

	// stateMaxEntry caps a single command, failure summary, path or git
	// line.
	stateMaxEntry = 160

	// toolNameMaxBytes caps a tool name rendered into the state block or
	// a prune placeholder.
	toolNameMaxBytes = 64

	// stateMaxBytes caps the rendered state block plus the separator
	// requestBlocks prepends to it.
	stateMaxBytes = 4096

	// stateGitTimeout bounds both git calls made for the state block
	// together.
	stateGitTimeout = 2 * time.Second

	// stateGitMaxOutput bounds what one git call may read into memory.
	stateGitMaxOutput = 64 * 1024

	// stateOpen and stateClose wrap the rendered state block.
	stateOpen  = "<session_state>\n"
	stateClose = "</session_state>"
)

// stateFailure is one tool failure that has not been cleared by a later
// success of the same tool.
type stateFailure struct {
	tool    string
	summary string
}

// loopState is the tracker behind the state block. It is scoped to the
// session (a compaction does not reset it, because the files and checks of
// the session remain true after the summary), and Reset clears it. The
// tracker of a subagent is its own and is not shared with the parent, so
// the parent's Files changed list misses files changed only by a subagent.
type loopState struct {
	filesChanged []string
	fileKeys     map[string]bool
	lastChecks   []string
	openFailures []stateFailure

	// compacted records that the conversation was compacted, set when a
	// compaction succeeds and when a restored conversation begins with a
	// compaction summary.
	compacted bool

	// gitReady and gitText cache the git state of the state block for
	// one Run, so rendering the system blocks per iteration never
	// spawns git per call. The cache is cleared at the start of every
	// Run.
	gitReady bool
	gitText  string
}

// reset clears the state of the conversation.
func (s *loopState) reset() {
	*s = loopState{}
}

// recordFile records a successful write to a path, in order and once.
func (s *loopState) recordFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	display := filepath.Clean(path)
	key := normalizePrunePath(display)
	if s.fileKeys == nil {
		s.fileKeys = make(map[string]bool)
	}
	if s.fileKeys[key] {
		return
	}
	s.fileKeys[key] = true
	s.filesChanged = append(s.filesChanged, display)
}

// recordCheck records a successful foreground shell command, keeping the
// last stateMaxChecks distinct commands. The command is redacted before it
// is truncated, so a credential is never split by the cap.
func (s *loopState) recordCheck(command string) {
	command = limit.Ellipsis(oneLine(session.Redact(command)), stateMaxEntry)
	if command == "" {
		return
	}
	for i, existing := range s.lastChecks {
		if existing == command {
			s.lastChecks = append(s.lastChecks[:i], s.lastChecks[i+1:]...)
			break
		}
	}
	s.lastChecks = append(s.lastChecks, command)
	if len(s.lastChecks) > stateMaxChecks {
		s.lastChecks = s.lastChecks[len(s.lastChecks)-stateMaxChecks:]
	}
}

// recordFailure records an unresolved failure of a tool. A newer failure of
// the same tool replaces the older one, and the last stateMaxFailures stay.
func (s *loopState) recordFailure(tool, output string) {
	tool = strings.TrimSpace(tool)
	if tool == "" {
		tool = "a tool"
	}
	s.clearFailure(tool)
	summary := failureSummary(output)
	// The loop wraps a tool error with the tool name; the state block
	// names the tool separately, so the duplicate prefix is dropped.
	if trimmed := strings.TrimSpace(strings.TrimPrefix(summary, tool+": ")); trimmed != "" {
		summary = trimmed
	}
	s.openFailures = append(s.openFailures, stateFailure{
		tool:    tool,
		summary: summary,
	})
	if len(s.openFailures) > stateMaxFailures {
		s.openFailures = s.openFailures[len(s.openFailures)-stateMaxFailures:]
	}
}

// clearFailure removes the open failures of a tool that just succeeded.
func (s *loopState) clearFailure(tool string) {
	kept := s.openFailures[:0]
	for _, failure := range s.openFailures {
		if failure.tool != tool {
			kept = append(kept, failure)
		}
	}
	s.openFailures = kept
}

// failureSummary turns a tool error into one redacted bounded line. The
// output is redacted before it is truncated, and only the first non-empty
// line is kept: the whole output never enters the state.
func failureSummary(output string) string {
	for _, line := range strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(output), "\n") {
		if single := oneLine(line); single != "" {
			return limit.Ellipsis(session.Redact(single), stateMaxEntry)
		}
	}
	return "failed"
}

// trackToolOutcome records the outcome of one tool call in the session
// state. It runs in the report phase, next to the factory observation, and
// only keeps bounded summaries and paths.
//
// The identity is the wire tool name the model called (call.Name). That is
// the only name the transcript carries back on resume, so live and restored
// sessions key the files, checks and failures of the state block the same
// way; a permission alias such as "server/tool" is not used here.
func (l *Loop) trackToolOutcome(call provider.Content, output string, isError bool) {
	l.trackOutcome(call.Name, call, output, isError)
}

// trackOutcome is the shared body of the tracker, also used when a
// conversation is rebuilt from restored messages. The name is the wire tool
// name of the call.
func (l *Loop) trackOutcome(name string, call provider.Content, output string, isError bool) {
	if isError {
		l.state.recordFailure(name, output)
		return
	}
	l.state.clearFailure(name)

	if l.isCheckTool(name) {
		background, _ := call.Input["background"].(bool)
		if background {
			return
		}
		status := shellExitStatus(output)
		switch {
		case status == 0:
			l.state.recordCheck(stringArgument(call.Input, "command"))
		case status > 0:
			summary := fmt.Sprintf("exit status %d", status)
			if command := oneLine(session.Redact(stringArgument(call.Input, "command"))); command != "" {
				summary += ": " + command
			}
			l.state.recordFailure(name, summary)
		}
		return
	}

	pol, declared := l.toolPolicy(name)
	if isEditToolWith(pol, declared, name) {
		for _, path := range editToolPathsWith(pol, declared, name, call.Input) {
			l.state.recordFile(path)
		}
	}
}

// restoreState rebuilds the tracker of the session walk-wise from the
// messages of a restored conversation. The messages hold the tool calls and
// their results, and the wire name of each call is what the live tracker
// recorded, so the same facts are derived again.
func (l *Loop) restoreState(messages []provider.Message) {
	l.state = loopState{}
	if len(messages) > 0 && isCompactionSummary(messages[0]) {
		l.state.compacted = true
	}

	uses := make(map[string]provider.Content)
	for _, message := range messages {
		for _, block := range message.Content {
			switch block.Type {
			case provider.BlockToolUse:
				if block.ID != "" {
					uses[block.ID] = provider.Content{
						Type:  provider.BlockToolUse,
						ID:    block.ID,
						Name:  block.Name,
						Input: block.Input,
					}
				}
			case provider.BlockToolResult:
				call, ok := uses[block.ToolUseID]
				if !ok {
					continue
				}
				l.trackOutcome(call.Name, call, block.Text, block.IsError)
			}
		}
	}
}

// stateBlock renders the structured state that accompanies the system prompt
// after a compaction. It returns "" before the first compaction and for a
// subagent.
//
// The block sits among the system blocks, before the rolling cache
// breakpoint on the conversation: the wire layout has no slot after that
// breakpoint, so the state cannot ride the cached tail. It is deterministic
// and has no timestamps, so while the state does not change it renders the
// same bytes on every call and the static breakpoint before it still hits;
// only a change of the state changes the block.
//
// The rendered block leaves room for the separator requestBlocks prepends:
// the block together with that "\n" stays within stateMaxBytes, and the
// closing tag is always present even when the body had to be truncated.
func (l *Loop) stateBlock() string {
	if l.delegated || !l.state.compacted {
		return ""
	}

	var b strings.Builder
	b.WriteString(stateOpen)

	if l.todos != nil {
		items := l.todos.Items()
		if len(items) > 0 {
			b.WriteString("Todo:\n")
			for i, item := range items {
				if i == stateMaxTodos {
					fmt.Fprintf(&b, "- … [%d more items]\n", len(items)-stateMaxTodos)
					break
				}
				content := limit.Ellipsis(oneLine(session.Redact(item.Content)), stateMaxEntry)
				fmt.Fprintf(&b, "- [%s] %s\n", item.Status, content)
			}
		}
	}

	if len(l.state.filesChanged) > 0 {
		fmt.Fprintf(&b, "Files changed (%d):\n", len(l.state.filesChanged))
		for i, path := range l.state.filesChanged {
			if i == stateMaxFiles {
				fmt.Fprintf(&b, "- … and %d more\n", len(l.state.filesChanged)-stateMaxFiles)
				break
			}
			entry := limit.Ellipsis(oneLine(session.Redact(path)), stateMaxEntry)
			fmt.Fprintf(&b, "- %s\n", entry)
		}
	}

	if len(l.state.lastChecks) > 0 {
		b.WriteString("Last successful checks:\n")
		for _, command := range l.state.lastChecks {
			fmt.Fprintf(&b, "- %s\n", session.Redact(command))
		}
	}

	if len(l.state.openFailures) > 0 {
		b.WriteString("Unresolved failures:\n")
		for _, failure := range l.state.openFailures {
			tool := limit.Ellipsis(session.Redact(failure.tool), toolNameMaxBytes)
			fmt.Fprintf(&b, "- %s: %s\n", tool, session.Redact(failure.summary))
		}
	}

	fmt.Fprintf(&b, "Mode: %s\n", l.mode())

	if git := l.gitStatusBlock(); git != "" {
		b.WriteString("Git:\n")
		b.WriteString(git)
		b.WriteString("\n")
	}

	b.WriteString(stateClose)
	return fitStateBlock(b.String())
}

// fitStateBlock keeps the rendered state block within stateMaxBytes together
// with the separator requestBlocks prepends to it, while keeping the closing
// tag. The body is redacted before it is truncated so a credential is never
// cut into a shape the redactor no longer recognizes.
func fitStateBlock(block string) string {
	block = session.Redact(block)
	if len(block)+1 <= stateMaxBytes {
		return block
	}
	prefix := stateOpen
	suffix := stateClose
	if !strings.HasPrefix(block, prefix) || !strings.HasSuffix(block, suffix) {
		// Not our shape: bound it like any other text.
		return limit.Ellipsis(block, stateMaxBytes-1)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(block, prefix), suffix)
	budget := stateMaxBytes - 1 - len(prefix) - len(suffix)
	if budget < 2 {
		return prefix + suffix
	}
	body = limit.Ellipsis(body, budget-1)
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return prefix + body + suffix
}

// resetGitCache clears the once-per-run git status of the state block. Run
// calls it at the start of every turn, so a tree that changed between turns
// is read again, and no git process is spawned per request iteration.
func (l *Loop) resetGitCache() {
	l.state.gitReady = false
	l.state.gitText = ""
}

// gitStatusBlock returns the git state of the working directory, computed
// at most once per Run. A directory that is not a repository, a missing git
// or a timeout is skipped silently.
func (l *Loop) gitStatusBlock() string {
	if l.state.gitReady {
		return l.state.gitText
	}
	l.state.gitReady = true
	l.state.gitText = l.computeGitStatus()
	return l.state.gitText
}

// computeGitStatus runs the two git commands that describe the working
// tree under one shared timeout and formats the bounded result.
func (l *Loop) computeGitStatus() string {
	if strings.TrimSpace(l.workDir) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), stateGitTimeout)
	defer cancel()

	branch, _, ok := l.gitOutput(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if !ok {
		return ""
	}
	status, truncated, ok := l.gitOutput(ctx, "status", "--short")
	if !ok {
		status, truncated = "", false
	}
	return formatGitStatus(branch, status, truncated)
}

// formatGitStatus renders the branch and the bounded status lines. The
// branch line and the truncation marker count toward stateMaxGitLines, so
// the whole git section is at most that many lines; every line is redacted
// and capped at stateMaxEntry. CRLF output is normalized to LF.
func formatGitStatus(branch, status string, truncated bool) string {
	var lines []string
	normalized := strings.ReplaceAll(status, "\r\n", "\n")
	if trimmed := strings.TrimRight(normalized, "\n"); trimmed != "" {
		for _, line := range strings.Split(trimmed, "\n") {
			line = strings.TrimSuffix(line, "\r")
			// The leading columns of a porcelain status line carry the
			// index/worktree state, so the line is capped without
			// collapsing its spaces.
			lines = append(lines, limit.Ellipsis(session.Redact(line), stateMaxEntry))
		}
	}

	statusBudget := stateMaxGitLines - 1
	if len(lines) > statusBudget || truncated {
		keep := statusBudget - 1
		if keep < 0 {
			keep = 0
		}
		if len(lines) > keep {
			marker := "… [more lines omitted]"
			if !truncated {
				marker = fmt.Sprintf("… [%d more lines]", len(lines)-keep)
			}
			lines = append(lines[:keep], marker)
		} else {
			lines = append(lines, "… [more lines omitted]")
		}
	}

	var b strings.Builder
	b.WriteString("branch: ")
	b.WriteString(limit.Ellipsis(oneLine(session.Redact(branch)), stateMaxEntry))
	if len(lines) > 0 {
		b.WriteString("\n")
		b.WriteString(strings.Join(lines, "\n"))
	}
	return b.String()
}

// cappedBuffer collects at most limit bytes and silently discards the rest,
// so a git command cannot make the session read an unbounded output.
type cappedBuffer struct {
	buf     bytes.Buffer
	limit   int
	dropped bool
}

// Write implements io.Writer.
func (c *cappedBuffer) Write(p []byte) (int, error) {
	if remaining := c.limit - c.buf.Len(); remaining > 0 {
		if len(p) <= remaining {
			c.buf.Write(p)
		} else {
			c.buf.Write(p[:remaining])
			c.dropped = true
		}
	} else if len(p) > 0 {
		c.dropped = true
	}
	return len(p), nil
}

// gitOutput runs one git command in the working directory under ctx. The
// boolean reports whether it produced output; the dropped boolean reports
// whether the output exceeded the memory cap.
func (l *Loop) gitOutput(ctx context.Context, args ...string) (text string, truncated, ok bool) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = l.workDir
	out := &cappedBuffer{limit: stateGitMaxOutput}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return "", false, false
	}
	return out.buf.String(), out.dropped, true
}
