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
	// EventPreToolUse fires before a tool runs. A hook that exits with a
	// non-zero status refuses the call.
	EventPreToolUse Event = "PreToolUse"
	// EventPostToolUse fires after a tool ran and succeeded.
	EventPostToolUse Event = "PostToolUse"
	// EventPostToolUseFailure fires after a tool ran and failed.
	EventPostToolUseFailure Event = "PostToolUseFailure"
	// EventStop fires when the agent has answered and waits.
	EventStop Event = "Stop"
)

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

// Hook is one command attached to an event.
type Hook struct {
	// Event is the moment the command runs at.
	Event Event
	// Matcher selects the tools the command runs for. An empty matcher
	// and "*" match every tool.
	Matcher string
	// Command is the command line the command runs.
	Command string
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
