// Package session persists the conversations of benett.
//
// A session is a JSONL transcript: one file per session, one JSON object
// per line. The transcript is appended and flushed after every event, so a
// session that dies keeps the work that came before the crash.
//
// The transcript is the memory of the harness. A session that is resumed is
// rebuilt from it, message for message, so the model sees the conversation
// it left — including the tool calls and their results, which are part of
// the context and not decoration.
//
// Two rules hold for everything written here:
//
//   - The transcript never stores a credential. Tool arguments are recorded,
//     and an argument can carry a key, so every string is redacted before it
//     reaches the file.
//   - The transcript is append-only. A session that is resumed continues its
//     own file instead of starting a new one, so the history of a
//     conversation stays in one place.
package session

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"
)

// EventType is the kind of an event.
type EventType string

const (
	// EventSessionStart opens a session. A resumed session writes one
	// too: it says that the session continues.
	EventSessionStart EventType = "session_start"

	// EventUserMessage is a message written by the human.
	EventUserMessage EventType = "user_message"

	// EventAssistantMessage is one assistant turn. It carries the text of
	// the turn and the token accounting of the call that produced it.
	EventAssistantMessage EventType = "assistant_message"

	// EventToolCall is a tool the model asked for.
	EventToolCall EventType = "tool_call"

	// EventToolResult is the outcome of a tool call.
	EventToolResult EventType = "tool_result"

	// EventCompaction records a compaction: the messages that were
	// summarized and the summary that replaced them.
	EventCompaction EventType = "compaction"

	// EventSkillInvocation records the invocation of a skill.
	//
	// The transcript holds the conversation and not the system prompt, and
	// the body of a skill is part of the system prompt of the turn it was
	// invoked in. The name of the skill is what a resumed session keeps,
	// so it knows what the session lost.
	EventSkillInvocation EventType = "skill_invocation"

	// EventCommandInvocation records the invocation of a custom command.
	//
	// The transcript holds what the model saw: the expanded text of the
	// command is the user_message that follows. This event keeps the
	// name of the command that produced it, like a skill invocation keeps
	// the name of the skill whose body is not in the transcript.
	EventCommandInvocation EventType = "command_invocation"

	// EventSessionEnd closes a session.
	EventSessionEnd EventType = "session_end"

	// EventSessionMetadata records a change to the library entry of a
	// session: its name, whether it is archived and whether it is pinned.
	//
	// The metadata is an event and not a header of the file, because the
	// transcript is append-only and a session that is resumed keeps its
	// file. A reader that rebuilds the conversation (Transcript.Messages,
	// Transcript.Usage) ignores the event: it changes how the library
	// lists the session and not what the model saw.
	EventSessionMetadata EventType = "session_metadata"

	// EventRewind records a rollback to an earlier prompt: the
	// conversation after TargetSeq is hidden and the files benett's own
	// edit tools changed are restored from their checkpoints.
	//
	// The transcript stays append-only: the rewind is an event of its own
	// and the projections rebuild what is live by folding the events
	// through LiveEvents.
	EventRewind EventType = "rewind"

	// EventRewindRedo records that the most recent rewind was undone: the
	// hidden tail of the conversation becomes live again and the files
	// restore from the redo checkpoint the rewind captured.
	EventRewindRedo EventType = "rewind_redo"

	// EventPermissionReview records a decision of the auto-review
	// subsystem ("approve for me"): the tool that was asked about, its
	// category, whether the reviewer allowed, denied or escalated it,
	// and why.
	//
	// The record is the audit trail of the feature. It is adjacent to
	// the conversation, not part of it: the model never sees it, a
	// resume ignores it, the summary counts do not move, and the live
	// fold keeps it.
	EventPermissionReview EventType = "permission_review"

	// EventModelSwitch records a mid-session change of the model or of
	// the reasoning effort.
	//
	// It is adjacent to the conversation, not part of it: the
	// conversation projections ignore it, the live fold keeps it, and a
	// resumed session uses the last one to restore the model and effort
	// the session was using.
	EventModelSwitch EventType = "model_switch"
)

// The scopes of a rewind: what a rollback touches.
const (
	// ScopeBoth rolls back the conversation and the files.
	ScopeBoth = "both"

	// ScopeConversation rolls back the conversation and leaves the files
	// as they are.
	ScopeConversation = "conversation"

	// ScopeCode restores the files and leaves the conversation as it is.
	ScopeCode = "code"
)

// Event is one line of a transcript.
//
// The payload is split by kind instead of being one flat struct: an event
// that carries fields of another kind is a sign that the writer and the
// reader disagree about the format.
type Event struct {
	// Type is the kind of the event.
	Type EventType `json:"type"`

	// Time is when the event was written.
	Time time.Time `json:"time"`

	// Seq is the position of the event in the transcript, starting at 1.
	Seq int `json:"seq"`

	// Session carries the metadata of a session_start or a session_end
	// event.
	Session *SessionInfo `json:"session,omitempty"`

	// Message carries the text of a user or an assistant message.
	Message *MessageInfo `json:"message,omitempty"`

	// Tool carries the details of a tool call or of a tool result.
	Tool *ToolInfo `json:"tool,omitempty"`

	// Compaction carries the summary of a compaction.
	Compaction *CompactionInfo `json:"compaction,omitempty"`

	// Skill carries the name of a skill that was invoked.
	Skill *SkillInfo `json:"skill,omitempty"`

	// Command carries the name of a custom command that was invoked.
	Command *CommandInfo `json:"command,omitempty"`

	// Metadata carries a change to the library entry of the session: its
	// name, whether it is archived and whether it is pinned.
	Metadata *MetadataInfo `json:"metadata,omitempty"`

	// Rewind carries the details of a rewind or of a redo.
	Rewind *RewindInfo `json:"rewind,omitempty"`

	// PermissionReview carries the audit record of an auto-review
	// decision.
	PermissionReview *PermReviewInfo `json:"permission_review,omitempty"`

	// ModelSwitch carries the model and effort in use after a
	// mid-session switch.
	ModelSwitch *ModelSwitchInfo `json:"model_switch,omitempty"`
}

// ModelSwitchInfo is the payload of a model_switch event.
type ModelSwitchInfo struct {
	// Model is the model in use, as "provider/model".
	Model string `json:"model,omitempty"`

	// Effort is the reasoning effort level in use: "none", "minimal",
	// "low", "medium", "high", "xhigh", "max", or empty when it is off.
	Effort string `json:"effort,omitempty"`

	// ContextWindow is the session-only context-window override in
	// tokens; 0 means no override (auto: config > catalog > provider
	// resolution). Additive: transcripts written before this field
	// existed read as 0 = no override.
	ContextWindow int `json:"context_window,omitempty"`
}

// PermReviewInfo is the payload of a permission_review event.
type PermReviewInfo struct {
	// Tool is the tool the permission question was about.
	Tool string `json:"tool"`

	// Category is the auto-review category of the call.
	Category string `json:"category"`

	// Outcome is what the auto-review subsystem decided: "allowed",
	// "denied" or "escalated" (the human decides).
	Outcome string `json:"outcome"`

	// Reason is why: the category policy that decided it or the
	// reviewer's one-sentence reason.
	Reason string `json:"reason"`
}

// RewindInfo is the payload of a rewind or a redo event.
//
// TargetSeq is the last sequence number the live conversation keeps: the
// events after it are hidden until a redo restores them. Rewind to before
// prompt N sets it to the sequence of the prompt's user_message event minus
// one, so the prompt itself is part of the hidden tail.
type RewindInfo struct {
	// TargetSeq is the last sequence number kept by the rollback.
	TargetSeq int `json:"target_seq"`

	// TargetUserIndex is the 1-based index of the user prompt the
	// rollback returns to before.
	TargetUserIndex int `json:"target_user_index,omitempty"`

	// Scope is what the rollback touches: both, conversation or code.
	Scope string `json:"scope"`

	// RedoCheckpoint is the key of the redo checkpoint captured before
	// the files were restored. It is empty for a conversation-only
	// rollback, which has no files to put back.
	RedoCheckpoint string `json:"redo_checkpoint,omitempty"`
}

// SkillInfo is the name of a skill that was invoked.
type SkillInfo struct {
	// Name is the name of the skill.
	Name string `json:"name"`

	// Via records which door invoked the skill: "name" for a user-typed
	// /name, "tool" for the model-callable skill tool. Empty in older
	// transcripts, where only the name was kept. The doors differ in
	// precedence and in whether allowed-tools binds, so a resume keeps
	// the distinction.
	Via string `json:"via,omitempty"`
}

// CommandInfo is the name of a custom command that was invoked.
type CommandInfo struct {
	// Name is the name of the command.
	Name string `json:"name"`
}

// SessionInfo is the metadata of a session.
//
// It is written at the start and at the end of a session. A session that is
// resumed writes a second session_start event with Resumed set: the session
// continues, it does not begin again.
type SessionInfo struct {
	// ID is the identifier of the session.
	ID string `json:"id"`

	// Model is the model the session talks to.
	Model string `json:"model,omitempty"`

	// WorkDir is the directory the session runs in.
	WorkDir string `json:"workdir,omitempty"`

	// Version is the version of the harness that wrote the event.
	Version string `json:"version,omitempty"`

	// Resumed marks a session_start event that continues an earlier
	// session rather than opening one.
	Resumed bool `json:"resumed,omitempty"`

	// Reason says how a session ended. It is only written on
	// session_end.
	Reason string `json:"reason,omitempty"`

	// ForkedFrom is the identifier of the session this session was forked
	// from. It is written on the session_start event of a fork.
	ForkedFrom string `json:"forked_from,omitempty"`

	// ForkedAtUserMessage is the 1-based index of the first user message
	// the fork does not include: the fork holds everything before it. For
	// a fork from the end of the session it is the source's user-message
	// count plus one. It is zero on a session that is not a fork.
	ForkedAtUserMessage int `json:"forked_at_user_message,omitempty"`
}

// MessageInfo is a message of the conversation.
//
// A message is a list of text blocks rather than one string, because an
// assistant turn can produce more than one and the order of the blocks is
// part of the conversation. A user message always has exactly one.
type MessageInfo struct {
	// Blocks are the text blocks of the message, in order.
	Blocks []string `json:"blocks"`

	// ReasoningContent is the reasoning text of this assistant turn from
	// an OpenAI-compatible provider. It is replayed on resume, because
	// providers such as DeepSeek require it when tools are present. It is
	// only set on an assistant message.
	ReasoningContent string `json:"reasoning_content,omitempty"`

	// Usage is the token accounting of the call that produced the
	// message. It is only set on an assistant message.
	Usage *Usage `json:"usage,omitempty"`
}

// ToolInfo is a tool call or a tool result.
type ToolInfo struct {
	// ID is the identifier the model gave the call.
	ID string `json:"id"`

	// Name is the tool that was called.
	Name string `json:"name"`

	// Input is the arguments of the call. It is empty for a result.
	Input map[string]any `json:"input,omitempty"`

	// Output is what the tool returned. It is empty for a call.
	Output string `json:"output,omitempty"`

	// IsError marks a call that failed.
	IsError bool `json:"is_error,omitempty"`

	// ExtraContent is the provider extension object of this tool call (for
	// example Gemini's thought_signature). It is resent on resume. It is
	// only set on a tool call.
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

// Usage is the token accounting of one call.
type Usage struct {
	// Input is the size of the whole input of the call: the tokens
	// that were not cached, the ones that were read from the cache and
	// the ones that were written to it.
	Input int `json:"input"`

	// Output is the number of tokens the model produced.
	Output int `json:"output"`

	// CacheRead is the number of input tokens that were served from
	// the cache.
	CacheRead int `json:"cache_read,omitempty"`

	// CacheCreation is the number of input tokens that were written to
	// the cache.
	CacheCreation int `json:"cache_creation,omitempty"`

	// Model is the qualified model id that served the call, as
	// "provider/model". An empty value marks a call recorded before the
	// field existed; a reader falls back to the model the session
	// declared.
	Model string `json:"model,omitempty"`
}

// CompactionInfo records a compaction.
type CompactionInfo struct {
	// Summary is the text that replaced the summarized messages.
	Summary string `json:"summary"`

	// Replaced is the number of messages the summary replaced.
	Replaced int `json:"replaced"`

	// Kept is the number of messages that were kept verbatim.
	Kept int `json:"kept"`

	// Usage is the token accounting of the summarization call. The
	// summary is a call of its own, and it is paid for.
	Usage *Usage `json:"usage,omitempty"`
}

// NewID returns the identifier of a new session.
//
// The id is sortable and readable: the timestamp of the session, then a
// short random suffix so two sessions started in the same second do not
// collide. The suffix is hex, so the id is safe in a file name and in a
// command line.
func NewID(now time.Time) string {
	return fmt.Sprintf("%s-%s", now.Format("20060102-150405"), randomSuffix())
}

// randomSuffix returns four hex characters.
func randomSuffix() string {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail in practice. A counter keeps the id
		// unique enough to be found again rather than panicking in the
		// middle of a session.
		return fmt.Sprintf("%04x", time.Now().UnixNano()&0xffff)
	}
	return fmt.Sprintf("%04x", binary.BigEndian.Uint16(b[:]))
}
