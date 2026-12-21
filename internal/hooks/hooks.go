// Package hooks runs the shell commands that surround the lifecycle of the
// agent.
//
// A hook is a command attached to an event of the lifecycle. The commands
// live in a hooks.json:
//
//	{
//	  "hooks": {
//	    "PreToolUse": [
//	      { "matcher": "shell", "command": "$CLAUDE_PROJECT_DIR/scripts/check.sh" }
//	    ],
//	    "SessionStart": [],
//	    "PostToolUse": [],
//	    "PostToolUseFailure": [],
//	    "Stop": []
//	  }
//	}
//
// The events are SessionStart, PreToolUse, PostToolUse, PostToolUseFailure
// and Stop. Only PreToolUse may block a tool, by exiting with a non-zero
// status.
//
// The command runs in the platform shell, with the directory of the session
// in CLAUDE_PROJECT_DIR and the id of the session in BENNETT_SESSION_ID. The
// arguments of the tool reach the command on its standard input, as JSON.
//
// A hook of the user and a hook of the project are the configuration of the
// user, and they may refuse a tool. A hook of a plugin is a third party: it
// may not refuse a tool, it may only ask that the user decides.
package hooks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Event is a moment of the lifecycle of the agent.
type Event string

const (
	// EventSessionStart fires when the session starts, before the first
	// request.
	EventSessionStart Event = "SessionStart"
	// EventUserPromptSubmit fires when a user prompt is submitted, before
	// the model sees it. A hook of the user or of the project that exits
	// with a non-zero status refuses the prompt.
	EventUserPromptSubmit Event = "UserPromptSubmit"
	// EventPreToolUse fires before a tool runs. A hook that exits with a
	// non-zero status refuses the call.
	EventPreToolUse Event = "PreToolUse"
	// EventPostToolUse fires after a tool ran and succeeded.
	EventPostToolUse Event = "PostToolUse"
	// EventPostToolUseFailure fires after a tool ran and failed.
	EventPostToolUseFailure Event = "PostToolUseFailure"
	// EventStop fires when the agent has answered and waits.
	EventStop Event = "Stop"
	// EventSessionEnd fires when the session closes.
	EventSessionEnd Event = "SessionEnd"
	// EventNotification fires when the session raises a notification:
	// an approval is about to be asked, a plan is presented, or a
	// background tab's run finished.
	EventNotification Event = "Notification"
	// EventSubagentStart fires before a subagent runs. A hook of the
	// user or of the project that exits with a non-zero status aborts
	// the spawn.
	EventSubagentStart Event = "SubagentStart"
	// EventSubagentStop fires after a subagent returned or failed.
	EventSubagentStop Event = "SubagentStop"
	// EventPreCompact fires before a compaction summarizes the
	// conversation. A hook of the user or of the project that exits
	// with a non-zero status skips the compaction.
	EventPreCompact Event = "PreCompact"
	// EventPostCompact fires after a compaction succeeded.
	EventPostCompact Event = "PostCompact"
	// EventPermissionRequest fires when a call is about to ask the user.
	// A hook of the user or of the project may answer with a JSON
	// decision on its standard output.
	EventPermissionRequest Event = "PermissionRequest"
	// EventPermissionDenied fires after the permission layer denied a
	// call.
	EventPermissionDenied Event = "PermissionDenied"
	// EventTaskCreated fires when the todo tool added a task.
	EventTaskCreated Event = "TaskCreated"
	// EventTaskCompleted fires when the todo tool marked a task as done.
	EventTaskCompleted Event = "TaskCompleted"
)

// Events returns every event the harness knows, in a stable order.
func Events() []Event {
	return []Event{
		EventSessionStart,
		EventUserPromptSubmit,
		EventPreToolUse,
		EventPostToolUse,
		EventPostToolUseFailure,
		EventStop,
		EventSessionEnd,
		EventNotification,
		EventSubagentStart,
		EventSubagentStop,
		EventPreCompact,
		EventPostCompact,
		EventPermissionRequest,
		EventPermissionDenied,
		EventTaskCreated,
		EventTaskCompleted,
	}
}

// BlockingCapable reports whether a refusal on the event can stop or skip
// the moment it surrounds.
//
// On these events a hook of the user or of the project may refuse, and an
// async hook runs synchronously: a decision cannot be taken after the fact.
func BlockingCapable(event Event) bool {
	switch event {
	case EventPreToolUse, EventUserPromptSubmit, EventSubagentStart, EventPreCompact, EventPermissionRequest:
		return true
	default:
		return false
	}
}

// Source says who wrote a hook.
type Source string

const (
	// SourceUser is a hook of the user: the hooks.json of the user
	// directory. It is the configuration of the user, and it may refuse
	// a tool.
	SourceUser Source = "user"
	// SourceProject is a hook of the project: the hooks.json of the
	// working directory. It belongs to the project the user opened, and
	// it may refuse a tool.
	SourceProject Source = "project"
	// SourcePlugin is a hook of a plugin: a third party. It may not
	// refuse a tool.
	SourcePlugin Source = "plugin"
)

// Hook is one handler attached to an event.
type Hook struct {
	// Event is the moment the command runs at.
	Event Event
	// Matcher selects the calls the command runs for. An empty matcher
	// and "*" match every tool. For SubagentStart and SubagentStop it
	// matches the agent name.
	Matcher string
	// Command is the command line the command runs. It is empty when the
	// handler calls an MCP tool instead.
	Command string
	// MCP is the "server/tool" name of an MCP tool to call instead of a
	// command. It is empty for a shell handler.
	MCP string
	// Async runs a hook in the background on the events that cannot
	// block. It is ignored on a blocking-capable event, where the hook
	// runs synchronously so its decision is known before the moment.
	Async bool
	// Timeout is how long the command may run. A timeout of zero or less
	// means the default of the executor.
	Timeout time.Duration
	// Source says who wrote the hook.
	Source Source
	// Plugin is the name of the plugin the hook comes from. It is empty
	// for a hook of the user or of the project.
	Plugin string
	// Path is the file the hook was read from.
	Path string
}

// canonicalEntry is the shape a hook is hashed in.
//
// The hash covers what the hook does — its event, matcher, handler, timeout
// and async flag — and not where it was read from. Approving a hook of a
// project approves those bytes, and an edit to any of them changes the hash
// and needs approval again.
type canonicalEntry struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitempty"`
	Command string `json:"command,omitempty"`
	MCP     string `json:"mcp,omitempty"`
	Timeout int64  `json:"timeout,omitempty"`
	Async   bool   `json:"async,omitempty"`
}

// Hash returns the SHA-256 hex digest of the canonical entry of the hook.
//
// A project hook is pinned by this hash: trust of the project decides
// whether its hooks are read at all, and the hash decides whether the entry
// that is there now is the one the user approved.
func (h Hook) Hash() string {
	entry := canonicalEntry{
		Event:   string(h.Event),
		Matcher: h.Matcher,
		Command: h.Command,
		MCP:     h.MCP,
		Timeout: int64(h.Timeout / time.Second),
		Async:   h.Async,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		// The shape is plain strings, integers and a bool: marshal
		// cannot fail.
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Describe names the origin of the hook in a sentence a model reads.
func (h Hook) Describe() string {
	switch h.Source {
	case SourcePlugin:
		return fmt.Sprintf("the plugin %q", h.Plugin)
	case SourceProject:
		return "the project"
	default:
		return "the user"
	}
}

// Matches reports whether the hook runs for a tool.
//
// The matcher is a regular expression matched against the whole name of the
// tool: "shell" matches the tool "shell" and not "my_shell", and "read_.*"
// matches "read_file". An empty matcher and "*" match every tool.
func (h Hook) Matches(tool string) bool {
	pattern, err := compileMatcher(h.Matcher)
	if err != nil {
		return false
	}
	return matchTool(pattern, tool)
}

// Request is what a hook is told about the call it runs for.
type Request struct {
	// Event is the moment the hook runs at.
	Event Event
	// ToolName is the name of the tool the call is for. It is empty for
	// the events that are not about a call.
	ToolName string
	// ToolInput are the arguments of the call.
	ToolInput map[string]any
	// ToolOutput is what the tool returned. It is empty for the events
	// that run before the call.
	ToolOutput string
	// SessionID is the id of the session.
	SessionID string
	// WorkDir is the directory the session runs in.
	WorkDir string

	// Prompt is the text of the user prompt (UserPromptSubmit).
	Prompt string
	// AgentName is the name of the subagent (SubagentStart/Stop).
	AgentName string
	// Brief is the brief of the subagent (SubagentStart/Stop).
	Brief string
	// Category is the permission category of the call
	// (PermissionRequest/PermissionDenied).
	Category string
	// Reason is the permission reason that prompted or denied the call.
	Reason string
	// Trigger says what started a compaction ("auto").
	Trigger string
	// Kind is the kind of notification (approval, plan,
	// background-finished).
	Kind string
	// Result is what a subagent returned or the error it failed with
	// (SubagentStop).
	Result string
}

// Decision is what a PermissionRequest hook answers on its standard output.
type Decision struct {
	// Decision is "approve" or "deny".
	Decision string `json:"decision"`
	// Reason is an optional explanation.
	Reason string `json:"reason"`
}

// Decision values a PermissionRequest hook may answer.
const (
	DecisionApprove = "approve"
	DecisionDeny    = "deny"
)

// ParseDecision reads the JSON decision of a PermissionRequest hook.
//
// An output that is not a JSON object with a known decision is not a
// decision: the hook said nothing the harness understands, and the human
// decides.
func ParseDecision(output string) (Decision, bool) {
	text := strings.TrimSpace(output)
	if text == "" {
		return Decision{}, false
	}
	var decision Decision
	if err := json.Unmarshal([]byte(text), &decision); err != nil {
		return Decision{}, false
	}
	if decision.Decision != DecisionApprove && decision.Decision != DecisionDeny {
		return Decision{}, false
	}
	return decision, true
}

// Outcome is what one hook produced.
type Outcome struct {
	// Hook is the hook that ran.
	Hook Hook
	// ExitCode is the status the command exited with. A command that
	// could not run at all has the status -1.
	ExitCode int
	// Output is what the command wrote on its standard output and its
	// standard error.
	Output string
	// TimedOut reports whether the command was killed because it took
	// too long.
	TimedOut bool
	// Err is the failure of the command itself, when it could not run.
	Err error
}

// Refused reports whether the hook refused the call.
//
// A command that could not run refused it too: a check that did not happen
// is not a check that passed.
func (o Outcome) Refused() bool {
	return o.Err != nil || o.TimedOut || o.ExitCode != 0
}

// Blocking reports whether the refusal stops the call.
//
// The refusal of a hook of the user or of the project is a decision of the
// user, and it stops the call. The refusal of a hook of a plugin is a
// request of a third party, and it does not stop the call: the call is
// turned into a call the user has to approve.
func (o Outcome) Blocking() bool {
	return o.Hook.Source != SourcePlugin
}

// compileMatcher turns the matcher of a hook into a pattern.
//
// A nil pattern matches every tool.
func compileMatcher(matcher string) (*regexp.Regexp, error) {
	m := strings.TrimSpace(matcher)
	if m == "" || m == "*" {
		return nil, nil
	}
	return regexp.Compile("^(?:" + m + ")$")
}

// matchTool reports whether the pattern matches the tool.
func matchTool(pattern *regexp.Regexp, tool string) bool {
	if pattern == nil {
		return true
	}
	return pattern.MatchString(tool)
}
