package session

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// The live fold of a transcript.
//
// A transcript is append-only and never rewritten, so a rewind is an event
// of its own. Every projection of the conversation — Messages, Usage,
// ContextTokens, InvokedSkills, the library summary, the fork points, the
// export — is computed over LiveEvents, and LiveEvents is the one fold that
// decides what a rewind hides:
//
//   - A rewind with scope both or conversation hides the conversation
//     events after TargetSeq. A rewind with scope code hides nothing.
//   - A redo of a conversation scope puts the hidden tail back, but only
//     when it directly follows the rewind: a conversation event appended
//     after the rewind makes the redo stale and the fold ignores it. A
//     transcript is a file a user can edit, so a stale redo is ignored
//     quietly instead of corrupting the conversation.
//   - Metadata and session events apply regardless of where a rewind
//     points: a name survives a rollback of the conversation, and a
//     session_start is never hidden.
//   - The rewind and redo events themselves are control events: they are
//     not part of the live list.

// isConversationEvent reports whether an event is part of the conversation
// the model saw. A conversation event appended after a rewind makes the redo
// of that rewind stale.
func isConversationEvent(t EventType) bool {
	switch t {
	case EventUserMessage, EventAssistantMessage, EventToolCall,
		EventToolResult, EventCompaction, EventSkillInvocation, EventCommandInvocation:
		return true
	}
	return false
}

// LiveEvents returns the events that are live after folding every rewind and
// redo of the transcript.
//
// A transcript without rewind events is returned unchanged (the same events,
// in the same order). The returned slice is a fresh one; the events are
// copies of the input values.
func LiveEvents(events []Event) []Event {
	live := make([]Event, 0, len(events))
	var pendingTail []Event
	pendingValid := false

	for _, ev := range events {
		switch ev.Type {
		case EventRewind:
			// Any rewind replaces the redo of the rewind before it.
			pendingTail = nil
			pendingValid = false
			if ev.Rewind == nil || ev.Rewind.Scope == ScopeCode {
				continue
			}
			kept := make([]Event, 0, len(live))
			var tail []Event
			for _, keptEv := range live {
				if isConversationEvent(keptEv.Type) && keptEv.Seq > ev.Rewind.TargetSeq {
					tail = append(tail, keptEv)
					continue
				}
				kept = append(kept, keptEv)
			}
			live = kept
			pendingTail = tail
			pendingValid = true

		case EventRewindRedo:
			if ev.Rewind != nil && ev.Rewind.Scope != ScopeCode && pendingValid {
				live = append(live, pendingTail...)
			}
			pendingTail = nil
			pendingValid = false

		case EventSessionStart, EventSessionEnd, EventSessionMetadata:
			// Metadata and session events apply regardless of a rewind.
			live = append(live, ev)

		default:
			if isConversationEvent(ev.Type) {
				pendingTail = nil
				pendingValid = false
			}
			live = append(live, ev)
		}
	}

	return live
}

// CanRedo reports whether the last rewind of a transcript can be undone and
// returns its details.
//
// A redo is available when the last rewind is not followed by a conversation
// event and has not already been redone. Metadata, session events and a
// session that was only reopened do not use up the redo.
func CanRedo(events []Event) (*RewindInfo, bool) {
	var last *RewindInfo
	pending := false

	for i := range events {
		ev := &events[i]
		switch ev.Type {
		case EventUserMessage, EventAssistantMessage, EventToolCall,
			EventToolResult, EventCompaction, EventSkillInvocation, EventCommandInvocation:
			pending = false
			last = nil
		case EventRewind:
			if ev.Rewind == nil {
				pending = false
				last = nil
				continue
			}
			pending = true
			last = ev.Rewind
		case EventRewindRedo:
			pending = false
			last = nil
		}
	}

	if !pending || last == nil {
		return nil, false
	}
	info := *last
	return &info, true
}

// LiveUserMessages returns the user_message events that are live after the
// fold, in order.
func LiveUserMessages(events []Event) []Event {
	live := LiveEvents(events)
	var users []Event
	for _, ev := range live {
		if ev.Type == EventUserMessage {
			users = append(users, ev)
		}
	}
	return users
}

// CheckNotLive refuses a session that cannot be changed in place: an
// invalid identifier, a transcript that does not exist, or a session whose
// writer still holds the lock. The offline rewind uses it before it restores
// files, so a live session is refused before anything on disk changes.
func (s *Store) CheckNotLive(id string) error {
	return s.checkMutable(id)
}

// AppendEvent appends one event to an existing transcript that is not open
// in a live session.
//
// It is the offline path of a rewind: the transcript is checked for a live
// writer (the lock file), the next sequence number is the last one plus one,
// and the event is redacted and synced before the call returns. The
// transcript is never rewritten.
func (s *Store) AppendEvent(id string, ev Event) error {
	if err := s.checkMutable(id); err != nil {
		return err
	}

	transcript, err := s.Open(id)
	if err != nil {
		return err
	}

	ev.Seq = transcript.LastSeq() + 1
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	redactEvent(&ev)

	line, err := json.Marshal(&ev)
	if err != nil {
		return fmt.Errorf("session: encode the event of %s: %w", id, err)
	}
	line = append(line, '\n')

	file, err := os.OpenFile(s.Path(id), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("session: open the transcript %s for writing: %w", id, err)
	}
	if _, err := file.Write(line); err != nil {
		_ = file.Close()
		return fmt.Errorf("session: write the event of %s: %w", id, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("session: flush the event of %s: %w", id, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("session: close the transcript %s: %w", id, err)
	}
	return nil
}
