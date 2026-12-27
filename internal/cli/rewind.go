// Rewind, undo and redo of a session.
//
// The live path serves the interactive interface: the tab calls Undo, Redo
// or RewindTo on the session, which restores files from the checkpoint
// store, appends the rewind event through the writer of the transcript and
// rebuilds the agent loop from the live fold. The offline path serves the
// `benett sessions undo|redo|rewind` verbs: the session must not be live,
// the event is appended by the store and the files are restored by a
// standalone checkpointer built for the session's recorded working
// directory.
//
// The honest limit is part of the contract: only files that write_file,
// edit_file and apply_patch changed are snapshotted. A file changed by a
// shell command is not restored.

package cli

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// LiveUserTurns counts the user prompts of the live conversation of a
// transcript. A compaction summary is not a prompt and does not count.
func LiveUserTurns(events []session.Event) int {
	count := 0
	for _, ev := range session.LiveEvents(events) {
		if ev.Type == session.EventUserMessage {
			count++
		}
	}
	return count
}

// ValidRewindScope reports whether a scope is one of the three rewind
// scopes.
func ValidRewindScope(scope string) bool {
	return scope == session.ScopeBoth || scope == session.ScopeConversation || scope == session.ScopeCode
}

// ScopeTouchesCode reports whether a scope restores files.
func ScopeTouchesCode(scope string) bool {
	return scope == session.ScopeBoth || scope == session.ScopeCode
}

// ScopeTouchesConversation reports whether a scope rolls back the
// conversation.
func ScopeTouchesConversation(scope string) bool {
	return scope == session.ScopeBoth || scope == session.ScopeConversation
}

// RewindTarget resolves the 1-based live user prompt into the last event
// sequence the rollback keeps and the text of the prompt.
//
// The rollback returns to before the prompt, so the prompt's user_message
// event is part of the hidden tail. A skill invocation is recorded just
// before the user message of its turn and belongs to that turn, so it is
// hidden with the prompt too. The target sequence is the last live event
// before the turn. The index is the same 1-based numbering the fork points
// and the rewind picker use.
func RewindTarget(live []session.Event, userIndex int) (targetSeq int, prompt string, err error) {
	index := 0
	for i, ev := range live {
		if ev.Type != session.EventUserMessage {
			continue
		}
		index++
		if index != userIndex {
			continue
		}
		start := i
		for start > 0 && live[start-1].Type == session.EventSkillInvocation {
			start--
		}
		// The target is the sequence just before the first event of the
		// turn. It is taken from the event itself and not from the live
		// list before it: a redo may have put the tail back behind a
		// session event, and the sequence numbers are the authority.
		if start < len(live) && live[start].Seq > 1 {
			targetSeq = live[start].Seq - 1
		}
		if ev.Message != nil && len(ev.Message.Blocks) > 0 {
			prompt = ev.Message.Blocks[0]
		}
		return targetSeq, prompt, nil
	}
	return 0, "", fmt.Errorf("no such prompt %d: the live session has %d prompt(s)", userIndex, index)
}

// RollbackFailedRewind restores the files from the redo checkpoint a failed
// rewind captured before it changed anything, and joins the error of that
// rollback with the error that caused it.
//
// Without the rollback a partial restore leaves the files half changed with
// no rewind event in the transcript, and a retry computes the same redo
// key and overwrites the checkpoint with the already-restored state. With
// it the files are back to the pre-rewind state and the retry captures that
// state again.
func RollbackFailedRewind(checkpointer *session.Checkpointer, key string, cause error) error {
	if _, _, err := checkpointer.RestoreRedo(key); err != nil {
		return errors.Join(cause, fmt.Errorf("roll back the files: %w", err))
	}
	return cause
}

// OfflineRewind rolls back a session that is not live and returns the
// prompt the rollback returned to before.
func OfflineRewind(store *session.Store, paths config.Paths, id string, userIndex int, scope string) (string, error) {
	if !ValidRewindScope(scope) {
		return "", fmt.Errorf("unknown rewind scope %q", scope)
	}
	if err := store.CheckNotLive(id); err != nil {
		return "", err
	}

	raw, err := store.Open(id)
	if err != nil {
		return "", err
	}
	live := session.LiveEvents(raw.Events)
	targetSeq, prompt, err := RewindTarget(live, userIndex)
	if err != nil {
		return "", fmt.Errorf("session %s: %w", id, err)
	}

	redoKey := ""
	var checkpointer *session.Checkpointer
	if ScopeTouchesCode(scope) {
		workDir := raw.WorkDir()
		if workDir == "" {
			return "", fmt.Errorf("session %s has no recorded working directory", id)
		}
		checkpointer = session.NewCheckpointer(paths.SnapshotsDir(), id, workDir)
		redoKey = strconv.Itoa(raw.LastSeq() + 1)
		affected, err := checkpointer.AffectedPaths(userIndex - 1)
		if err != nil {
			return "", err
		}
		if err := checkpointer.CaptureRedoState(affected, redoKey); err != nil {
			return "", fmt.Errorf("capture the redo state: %w", err)
		}
		if _, _, err := checkpointer.RestoreTo(userIndex - 1); err != nil {
			return "", RollbackFailedRewind(checkpointer, redoKey, fmt.Errorf("restore the files: %w", err))
		}
	}

	if err := store.AppendEvent(id, session.Event{
		Type: session.EventRewind,
		Rewind: &session.RewindInfo{
			TargetSeq:       targetSeq,
			TargetUserIndex: userIndex,
			Scope:           scope,
			RedoCheckpoint:  redoKey,
		},
	}); err != nil {
		if checkpointer != nil {
			return "", RollbackFailedRewind(checkpointer, redoKey, err)
		}
		return "", err
	}
	return prompt, nil
}

// OfflineRedo brings back the last rolled-back turn of a session that is
// not live.
func OfflineRedo(store *session.Store, paths config.Paths, id string) error {
	if err := store.CheckNotLive(id); err != nil {
		return err
	}

	raw, err := store.Open(id)
	if err != nil {
		return err
	}
	info, ok := session.CanRedo(raw.Events)
	if !ok {
		return fmt.Errorf("session %s: nothing to redo", id)
	}
	scope := info.Scope
	if !ValidRewindScope(scope) {
		scope = session.ScopeBoth
	}

	if ScopeTouchesCode(scope) {
		workDir := raw.WorkDir()
		if workDir == "" {
			return fmt.Errorf("session %s has no recorded working directory", id)
		}
		checkpointer := session.NewCheckpointer(paths.SnapshotsDir(), id, workDir)
		if _, _, err := checkpointer.RestoreRedo(info.RedoCheckpoint); err != nil {
			return fmt.Errorf("redo the files: %w", err)
		}
	}

	return store.AppendEvent(id, session.Event{
		Type: session.EventRewindRedo,
		Rewind: &session.RewindInfo{
			TargetSeq:       info.TargetSeq,
			TargetUserIndex: info.TargetUserIndex,
			Scope:           scope,
			RedoCheckpoint:  info.RedoCheckpoint,
		},
	})
}

// OfflineUndo rolls back the last live turn of a session that is not live
// and returns the prompt number it returned to before.
func OfflineUndo(store *session.Store, paths config.Paths, id string) (int, error) {
	if err := store.CheckNotLive(id); err != nil {
		return 0, err
	}
	raw, err := store.Open(id)
	if err != nil {
		return 0, err
	}
	count := LiveUserTurns(raw.Events)
	if count == 0 {
		return 0, fmt.Errorf("session %s: nothing to undo: the session has no live prompt", id)
	}
	if _, err := OfflineRewind(store, paths, id, count, session.ScopeBoth); err != nil {
		return 0, err
	}
	return count, nil
}
