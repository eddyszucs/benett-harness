package agent

// The sink facade a child loop reports through: what reaches the
// parent's stream. (The approver facade for background handles
// lives in subagent_background.go.)

import (
	"context"
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// childSink turns the events of a subagent into the life of the subagent.
//
// The text of the child never reaches the conversation of the parent: the
// parent gets the result of the child and nothing else. What the child
// does is reported as one line, so the user sees that the subagent works
// and what it works on.
type childSink struct {
	name string
	sink SubagentSink

	// notice forwards a remark of the child (the turn-limit wrap-up
	// notice, for example) to the session notice sink of the parent.
	notice func(string)
}

var (
	_ provider.EventSink = (*childSink)(nil)
	_ NoticeSink         = (*childSink)(nil)
)

// TextDelta implements provider.EventSink. The text of the child is
// dropped: it is the conversation of the child, and the parent does not
// get it.
func (s *childSink) TextDelta(string) {}

// ToolCallStarted implements provider.EventSink.
func (s *childSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *childSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *childSink) ToolCallCompleted(_ string, name string, args map[string]any) {
	if s.sink == nil {
		return
	}
	s.sink.SubagentActivity(s.name, activityOf(name, args))
}

// ToolResult implements provider.EventSink.
func (s *childSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *childSink) TokenUsage(provider.Usage) {}

// ThinkingBlock implements agent.ThinkingSink.
//
// The reasoning of the child is forwarded as-is and reaches the
// conversation as a thinking entry of its own: it may interleave with the
// entries of the parent while the subagent runs.
func (s *childSink) ThinkingBlock(text string) {
	if forward, ok := s.sink.(ThinkingSink); ok {
		forward.ThinkingBlock(text)
	}
}

// Notice implements NoticeSink.
//
// A remark of the child is a remark of the session, so it reaches the
// notice sink of the parent. A literal childSink built in a test without
// the forward still passes it to a sink that implements NoticeSink.
func (s *childSink) Notice(text string) {
	if s.notice != nil {
		s.notice(text)
		return
	}
	if forward, ok := s.sink.(NoticeSink); ok {
		forward.Notice(text)
	}
}

// Spawn runs a subagent and returns its result.
//
// The Loop is the spawner of the task tool: a subagent belongs to the
// session, and the session is what wires it.
func (l *Loop) Spawn(ctx context.Context, name, brief string) (string, error) {
	if l.runner == nil {
		return "", fmt.Errorf("task: no subagents are configured")
	}
	return l.runner.Spawn(ctx, name, brief)
}

// activityOf renders what a tool call of a subagent does, in one line.
//
// The path and the command are what the user would judge, so they come
// first. The rest of the arguments is left out: the line is a status and
// not a report.
func activityOf(name string, args map[string]any) string {
	for _, key := range []string{"path", "file_path", "file", "filename", "command", "cmd"} {
		if value, ok := args[key]; ok {
			return fmt.Sprintf("%s %v", name, value)
		}
	}
	return name
}
