package session

import (
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// Transcript is the recorded history of a session.
type Transcript struct {
	// ID is the identifier of the session.
	ID string

	// Events are the events of the session, in the order they were
	// written.
	Events []Event

	// Truncated says the transcript was cut short by a crash and that
	// the last line was lost.
	Truncated bool

	// Dropped is the number of bytes that were lost with the truncated
	// line.
	Dropped int
}

// liveEvents returns the events of the transcript after the rewind fold.
func (t *Transcript) liveEvents() []Event {
	return LiveEvents(t.Events)
}

// Messages rebuilds the conversation of the transcript.
//
// The rebuild is exact: the message list of a resumed session is the
// message list the live session had, message for message and block for
// block. The tool calls and their results are part of it, because they
// are part of what the model saw. The events hidden by a rewind are not
// part of it: the conversation is rebuilt over LiveEvents.
//
// Two rules shape the rebuild:
//
//   - The assistant turn is one message. Its text comes first and its
//     tool calls follow, which is the order the live conversation uses.
//   - The tail of a session that died mid-turn is dropped. A tool call
//     without its result, or a result without its call, is a half
//     exchange the model never saw, and sending it back would be a
//     request the API rejects.
func (t *Transcript) Messages() []provider.Message {
	var (
		messages []provider.Message
		group    []provider.Content
	)

	flush := func() {
		if len(group) == 0 {
			return
		}
		messages = append(messages, provider.Message{
			Role:    provider.RoleAssistant,
			Content: group,
		})
		group = nil
	}

	for _, ev := range t.liveEvents() {
		switch ev.Type {
		case EventUserMessage:
			flush()
			if ev.Message == nil {
				continue
			}
			messages = append(messages, provider.Message{
				Role:    provider.RoleUser,
				Content: textBlocks(ev.Message.Blocks),
			})

		case EventAssistantMessage:
			if ev.Message == nil {
				continue
			}
			if ev.Message.ReasoningContent != "" {
				group = append(group, provider.Content{
					Type:             provider.BlockOpaque,
					ReasoningContent: ev.Message.ReasoningContent,
				})
			}
			group = append(group, textBlocks(ev.Message.Blocks)...)

		case EventToolCall:
			if ev.Tool == nil {
				continue
			}
			input := ev.Tool.Input
			if input == nil {
				input = map[string]any{}
			}
			group = append(group, provider.Content{
				Type:         provider.BlockToolUse,
				ID:           ev.Tool.ID,
				Name:         ev.Tool.Name,
				Input:        input,
				ExtraContent: ev.Tool.ExtraContent,
			})

		case EventToolResult:
			flush()
			if ev.Tool == nil {
				continue
			}
			messages = append(messages, provider.Message{
				Role: provider.RoleTool,
				Content: []provider.Content{{
					Type:      provider.BlockToolResult,
					ToolUseID: ev.Tool.ID,
					Text:      ev.Tool.Output,
					IsError:   ev.Tool.IsError,
				}},
			})

		case EventCompaction:
			flush()
			if ev.Compaction == nil {
				continue
			}
			// The compaction replaced the head of the conversation
			// with the summary. The tail it kept is still in the
			// list, because it was written before the compaction.
			kept := ev.Compaction.Kept
			if kept < 0 {
				kept = 0
			}
			if kept > len(messages) {
				kept = len(messages)
			}
			tail := messages[len(messages)-kept:]
			summary := provider.Message{
				Role:    provider.RoleUser,
				Content: []provider.Content{{Type: provider.BlockText, Text: ev.Compaction.Summary}},
			}
			messages = append([]provider.Message{summary}, tail...)
		}
	}

	flush()

	return sanitize(messages)
}

// Usage returns the token accounting of the session.
//
// It is the sum of the accounting of every call the session made, so a
// resumed session knows what the session cost so far. The summarization
// call of a compaction is a call and it is paid for.
//
// The transcript stores the total input of a call in Usage.Input and the
// cached shares beside it; the returned provider.Usage follows the runtime
// convention: InputTokens is the uncached input and the cache counters are
// kept apart, so TotalInputTokens is the whole input of the session.
func (t *Transcript) Usage() provider.Usage {
	var total provider.Usage

	for _, ev := range t.liveEvents() {
		var usage *Usage
		switch ev.Type {
		case EventAssistantMessage:
			if ev.Message != nil {
				usage = ev.Message.Usage
			}
		case EventCompaction:
			if ev.Compaction != nil {
				usage = ev.Compaction.Usage
			}
		}

		if usage == nil {
			continue
		}
		uncached := usage.Input - usage.CacheRead - usage.CacheCreation
		if uncached < 0 {
			uncached = 0
		}
		total.InputTokens += uncached
		total.OutputTokens += usage.Output
		total.CacheReadTokens += usage.CacheRead
		total.CacheCreationTokens += usage.CacheCreation
	}
	return total
}

// UsageByModel returns the token accounting of the session grouped by the
// qualified model that served each call.
//
// A call records its own model; a call recorded before the field existed
// falls back to the model the session was using at that point: the last
// model_switch event before it, or the model of the session_start event.
// A session that never names a model is grouped under "unknown".
//
// The transcript stores the total input of a call in Usage.Input and the
// cached share beside it, so the uncached input is reconstructed here: the
// result's TotalInputTokens is the total of the call, and the cache split is
// kept for display.
func (t *Transcript) UsageByModel() map[string]provider.Usage {
	out := map[string]provider.Usage{}
	current := ""
	for _, ev := range t.liveEvents() {
		switch ev.Type {
		case EventSessionStart:
			if ev.Session != nil && ev.Session.Model != "" {
				current = ev.Session.Model
			}
		case EventModelSwitch:
			if ev.ModelSwitch != nil && ev.ModelSwitch.Model != "" {
				current = ev.ModelSwitch.Model
			}
		}

		var usage *Usage
		switch ev.Type {
		case EventAssistantMessage:
			if ev.Message != nil {
				usage = ev.Message.Usage
			}
		case EventCompaction:
			if ev.Compaction != nil {
				usage = ev.Compaction.Usage
			}
		}
		if usage == nil {
			continue
		}

		model := usage.Model
		if model == "" {
			model = current
		}
		if model == "" {
			model = "unknown"
		}

		uncached := usage.Input - usage.CacheRead - usage.CacheCreation
		if uncached < 0 {
			uncached = 0
		}
		sum := out[model]
		sum.InputTokens += uncached
		sum.OutputTokens += usage.Output
		sum.CacheReadTokens += usage.CacheRead
		sum.CacheCreationTokens += usage.CacheCreation
		out[model] = sum
	}
	return out
}

// WorkDir returns the working directory recorded by the session.
func (t *Transcript) WorkDir() string {
	events := t.liveEvents()
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.Type == EventSessionStart && ev.Session != nil && ev.Session.WorkDir != "" {
			return ev.Session.WorkDir
		}
	}
	return ""
}

// ContextTokens returns the measured size of the context of the session.
//
// A compaction replaces the conversation with a summary and a tail, so the
// usage before it no longer describes the context. If the last event is a
// compaction with no later call, the size is unknown and the next call must
// measure it.
func (t *Transcript) ContextTokens() int {
	last := 0
	for _, ev := range t.liveEvents() {
		switch ev.Type {
		case EventAssistantMessage:
			if ev.Message != nil && ev.Message.Usage != nil {
				last = ev.Message.Usage.Input
			}
		case EventCompaction:
			last = 0
		}
	}
	return last
}

// LastModelSwitch returns the model and effort recorded by the last
// model_switch event of the live transcript, or nil when there is none.
func (t *Transcript) LastModelSwitch() *ModelSwitchInfo {
	var last *ModelSwitchInfo
	for _, ev := range t.liveEvents() {
		if ev.Type != EventModelSwitch || ev.ModelSwitch == nil {
			continue
		}
		info := *ev.ModelSwitch
		last = &info
	}
	return last
}

// LastSeq returns the number of the last event of the transcript.
//
// A session that is continued numbers its events from there.
func (t *Transcript) LastSeq() int {
	if len(t.Events) == 0 {
		return 0
	}
	return t.Events[len(t.Events)-1].Seq
}

// InvokedSkills returns the names of the skills that were invoked.
//
// The transcript holds the conversation and not the system prompt, and the
// body of a skill is part of the system prompt of the turn it was invoked
// in. A resumed session knows what the user asked and what the skill
// answered, but not what the skill said.
//
// The names are what a resumed session keeps, and they are enough: the
// session says which skills it lost the body of, and the model may invoke
// a skill again.
//
// The names are in the order the skills were invoked, and a skill that was
// invoked twice is named once: the session lost the body, not the number
// of the times it was used.
func (t *Transcript) InvokedSkills() []string {
	var names []string
	seen := map[string]bool{}

	for _, ev := range t.liveEvents() {
		if ev.Type != EventSkillInvocation || ev.Skill == nil {
			continue
		}
		name := ev.Skill.Name
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}

	return names
}

// InvokedSkillDetails returns the invoked skills with the door that
// invoked them, in first-invocation order. A skill invoked through both
// doors is named once, with the tool door winning: the restriction of a
// model-invoked skill is the stronger statement and must survive a resume
// that a name-only invocation would not impose.
func (t *Transcript) InvokedSkillDetails() []SkillInfo {
	var out []SkillInfo
	seen := map[string]int{}

	for _, ev := range t.liveEvents() {
		if ev.Type != EventSkillInvocation || ev.Skill == nil {
			continue
		}
		name := ev.Skill.Name
		if name == "" {
			continue
		}
		if idx, dup := seen[name]; dup {
			if ev.Skill.Via == "tool" {
				out[idx].Via = "tool"
			}
			continue
		}
		seen[name] = len(out)
		out = append(out, SkillInfo{Name: name, Via: ev.Skill.Via})
	}

	return out
}

// TodoCalls returns the arguments of the calls of the task list tool.
// The list of the model lives in the memory of the session, and the calls
// of the tool are recorded in the transcript. A resumed session therefore
// knows its list: the arguments are in the order the calls happened, and
// the last one wins, because a call carries the whole list.
//
// The name of the tool is the argument, because the session package knows
// nothing about the tools: the caller says which calls it wants.
func (t *Transcript) TodoCalls(tool string) []map[string]any {
	var calls []map[string]any

	for _, ev := range t.liveEvents() {
		if ev.Type != EventToolCall || ev.Tool == nil {
			continue
		}
		if ev.Tool.Name != tool || ev.Tool.Input == nil {
			continue
		}
		calls = append(calls, ev.Tool.Input)
	}

	return calls
}

// textBlocks turns the text blocks of a message into content blocks.
//
// An empty message has no content block: a block with no text is a block
// the model would read as an empty turn.
func textBlocks(blocks []string) []provider.Content {
	out := make([]provider.Content, 0, len(blocks))
	for _, text := range blocks {
		if text == "" {
			continue
		}
		out = append(out, provider.Content{Type: provider.BlockText, Text: text})
	}
	return out
}

// sanitize drops the half exchanges of a session that died mid-turn.
//
// A tool call without its result and a result without its call are both
// dropped: the model never saw them, and a conversation that carries them
// is a request the API rejects.
func sanitize(messages []provider.Message) []provider.Message {
	called := make(map[string]bool)
	resulted := make(map[string]bool)

	for _, msg := range messages {
		for _, c := range msg.Content {
			switch c.Type {
			case provider.BlockToolUse:
				called[c.ID] = true
			case provider.BlockToolResult:
				resulted[c.ToolUseID] = true
			}
		}
	}

	out := make([]provider.Message, 0, len(messages))
	for _, msg := range messages {
		kept := make([]provider.Content, 0, len(msg.Content))

		for _, c := range msg.Content {
			switch c.Type {
			case provider.BlockToolUse:
				if !resulted[c.ID] {
					continue
				}
			case provider.BlockToolResult:
				if !called[c.ToolUseID] {
					continue
				}
			}
			kept = append(kept, c)
		}

		if len(kept) == 0 {
			continue
		}
		out = append(out, provider.Message{Role: msg.Role, Content: kept})
	}

	return out
}
