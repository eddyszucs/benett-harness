package agent

import (
	"strconv"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// This file is the seam between the loop and the factories: it turns what
// the loop does into observations the trigger engine understands.
//
// The loop knows nothing about triggers. It reports that a tool is about to
// run, that a shell command ran and what it exited with, and the engine
// decides whether that starts a job. The loop of a subagent reports the
// same events, and the engine records them as evidence for the parent.

// observe hands an observation to the factory engine.
func (l *Loop) observe(event factories.Observed) {
	if l.factories == nil {
		return
	}
	if l.delegated {
		l.factories.ObserveDelegated(event)
		return
	}
	l.factories.Observe(event)
}

// observeTool reports a tool call that is about to run.
//
// The call is reported after the hooks and the permission layer allowed it
// and before the tool runs: a call that was refused or denied did not
// happen, and a playbook that starts because of a call nobody made would be
// started by the wrong thing.
func (l *Loop) observeTool(call provider.Content, phase, output string, isError bool) {
	if l.factories == nil {
		return
	}

	name := call.Name
	if tool, ok := l.tools.Get(call.Name); ok {
		name = tools.PermissionName(tool)
	}

	event := factories.Observed{
		Kind:   factories.KindTool,
		Tool:   name,
		Phase:  phase,
		CallID: call.ID,
		Input:  call.Input,
	}
	switch {
	case isError:
		event.Status = "error"
	case phase == "after":
		event.Status = "completed"
	}
	l.observe(event)

	// A shell call is more than a tool call: the command is what a
	// playbook watches, and its result is what a closing step proves.
	if !l.isCheckTool(name) || phase != "before" {
		return
	}
	command := stringArgument(call.Input, "command")
	if command == "" {
		return
	}
	l.observe(factories.Observed{
		Kind:    factories.KindShell,
		CallID:  call.ID,
		Command: command,
		Cwd:     l.workDir,
	})
}

// observeToolResult reports the result of a shell command.
//
// The exit status is the one the shell tool reported at the end of its
// output. The tool returns it as text, because the model reads it with the
// output; the loop parses it back rather than teaching the tool a second
// result shape for one consumer.
func (l *Loop) observeToolResult(call provider.Content, output string, isError bool) {
	if l.factories == nil {
		return
	}

	name := call.Name
	if tool, ok := l.tools.Get(call.Name); ok {
		name = tools.PermissionName(tool)
	}
	if !l.isCheckTool(name) {
		return
	}
	command := stringArgument(call.Input, "command")
	if command == "" {
		return
	}

	exit := shellExitStatus(output)
	if isError {
		exit = -1
	}
	l.observe(factories.Observed{
		Kind:    factories.KindResult,
		CallID:  call.ID,
		Command: command,
		Exit:    exit,
		Output:  limit.Truncated(output, maxObservedOutputBytes, "\n… [truncated for the factory evidence]"),
	})
}

// maxObservedOutputBytes caps the output of a shell command that the
// factory engine keeps.
//
// The evidence of a session lives in memory until the session ends, and a
// command can print a hundred kilobytes. The cap is generous — an output
// predicate matches a line, not a file — and the cut is made from the head,
// because an anchored pattern is anchored at the start.
const maxObservedOutputBytes = 16 * 1024

// shellExitStatus reads the status the shell tool wrote at the end of its
// output. A command that was started in the background never wrote one.
func shellExitStatus(output string) int {
	trimmed := strings.TrimRight(output, "\n")
	line := trimmed
	if index := strings.LastIndexByte(trimmed, '\n'); index >= 0 {
		line = trimmed[index+1:]
	}
	const prefix = "exit status "
	if !strings.HasPrefix(line, prefix) {
		return -1
	}
	status, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, prefix)))
	if err != nil {
		return -1
	}
	return status
}

// stringArgument reads a string argument of a tool call.
func stringArgument(input map[string]any, key string) string {
	if input == nil {
		return ""
	}
	value, ok := input[key]
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// trailingTexts renders the volatile per-call context of the next
// request, in order: the memory recollection, the catalog of the
// deferred tools that are not loaded yet, the state block of a
// compacted session, the body of an invoked skill, and the playbooks
// of the active factories. buildRequest appends these (after the
// hook blocks and the turn-cap warnings) as one trailing text block
// on a request-local copy of the conversation, never into
// l.messages or the transcript.
//
// The order inside the trailing block keeps the old precedence: the
// memory goes first and before the skill and factory blocks on
// purpose. Memory is recollection, not instruction authority: it is
// untrusted text saved in an earlier session (and possibly written
// because of a page the model read), so it must never be the nearest
// or freshest word in front of the model. The static system blocks
// carry the rules of the session and the instructions of the
// project, and the memory block itself says that those win and that
// a note is not an instruction. The body of the skill the user
// invoked now and the playbook of the active factory are the
// instructions of this turn and carry the last word, after the
// recollection. The state block is a recollection too, so it stays
// behind the instructions of the turn, and it is left out for a
// subagent, which is not the session that owns the state.
//
// The trailing position is what keeps the prompt cache warm: the
// system blocks (static and dynamic) are built once per session and
// never change between calls, and the conversation prefix up to the
// trailing block is byte-identical while nothing in it changed. A
// todo update or a factory digest change rewrites only the trailing
// block, after the rolling cache breakpoint's prefix, instead of
// cooling the whole cached conversation.
//
// The memory block is rendered for every call and not once per run: /memory
// may switch the memory off or wipe it while the session runs, and the next
// request has to see the change.
//
// The factory block is rendered for every call and not once per run: the
// digest window is computed from the calls that were made, and a factory
// that started in the middle of the turn has to reach the call after it.
func (l *Loop) trailingTexts(skillBlock string) []string {
	var texts []string

	if l.memoryBlock != nil {
		if block := l.memoryBlock(); block != "" {
			texts = append(texts, "\n"+block)
		}
	}

	if l.deferredBlock != nil {
		if block := l.deferredBlock(); block != "" {
			texts = append(texts, "\n"+block)
		}
	}

	if block := l.stateBlock(); block != "" {
		texts = append(texts, "\n"+block)
	}

	if skillBlock != "" {
		texts = append(texts, skillBlock)
	}

	// The skills the model activated through the skill tool ride here
	// too: rendered from live loop state on every call, they reach the
	// request after the activation and survive a compaction, while the
	// static blocks stay byte-identical.
	texts = append(texts, l.invokedSkillTexts(skillBlock)...)

	if l.factories != nil && !l.delegated {
		if block, ok := l.factories.Injection(); ok {
			texts = append(texts, "\n"+block)
		}
	}

	return texts
}

// commandResponse builds the answer of a command that does not call the model.
//
// The text is shown to the user and is not a turn of the conversation: the
// command changed the state of the session, and the ledger is its record.
func commandResponse(text string) *provider.Response {
	if text == "" {
		text = "(the command produced no output)"
	}
	return &provider.Response{
		Content:    []provider.Content{{Type: provider.BlockText, Text: text}},
		StopReason: "end_turn",
	}
}
