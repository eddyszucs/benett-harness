package session

// This file stays above the 800-line target on purpose (2026-12-30):
// the library operations — listing, scanning, summaries, metadata
// writes and import/export — are one cohesive concern over the
// transcript format, and every operation reads through the same
// scan. The separable pieces already live elsewhere: the listing
// scan cache in summary_cache.go, the transcript store and writer
// in store.go, rewind in rewind.go.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	limitpkg "github.com/eddyszucs/benett-harness/internal/limit"
)

// maxSessionNameRunes is the longest name a session may carry.
const maxSessionNameRunes = 200

// summaryTitleRunes is the length a summary title is cut to.
const summaryTitleRunes = 80

// MetadataInfo is a change to the library entry of a session: its name,
// whether it is archived and whether it is pinned.
//
// Every field is a pointer, because unset and empty are different facts: a
// rename to "" clears the name, and a metadata event that pins a session
// must not clear the name it does not mention.
//
// The metadata is an EventSessionMetadata event in the transcript itself,
// so the transcript stays one file and stays append-only. Readers that
// rebuild the conversation ignore the event: it changes how the library
// shows the session and not what the model saw.
type MetadataInfo struct {
	// Name is the name of the session. An empty string clears it.
	Name *string `json:"name,omitempty"`

	// Archived hides the session from the default listing without
	// deleting its transcript.
	Archived *bool `json:"archived,omitempty"`

	// Pinned marks the session as one to keep. A pinned session is never
	// pruned and moves to the top of what matters to the user.
	Pinned *bool `json:"pinned,omitempty"`
}

// Summary is one entry of the session library: what the picker and
// `benett sessions` show about a session without opening its transcript.
type Summary struct {
	// ID is the identifier of the session.
	ID string `json:"id"`

	// Name is the effective name of the session, empty when it has none.
	Name string `json:"name"`

	// Title is the first block of the first user message, truncated to
	// 80 runes with an ellipsis.
	Title string `json:"title"`

	// WorkDir is the working directory the session last recorded.
	WorkDir string `json:"workdir"`

	// Model is the model the last session_start event that carries one
	// names.
	Model string `json:"model"`

	// Updated is the modification time of the transcript.
	Updated time.Time `json:"updated"`

	// Messages is the number of user and assistant message events.
	Messages int `json:"messages"`

	// Archived reports that the session is hidden from the default
	// listing.
	Archived bool `json:"archived"`

	// Pinned reports that the session is pinned.
	Pinned bool `json:"pinned"`
}

// ListOptions configures ListSummaries.
type ListOptions struct {
	// Query filters the sessions: a case-insensitive substring matched
	// against the name, the title and every block of every user message.
	// Empty matches every session.
	Query string

	// IncludeArchived includes the archived sessions in the result.
	IncludeArchived bool
}

// ListSummaries returns the library entries of the stored sessions,
// newest first.
//
// A transcript that cannot be opened or read is skipped: one broken file
// must not hide the rest of the library. An operation on that one session
// reports the error instead. Archived sessions are excluded unless
// IncludeArchived is set. The order is the modification time of the
// transcript, newest first, with the identifier as the tiebreak so two
// transcripts written in the same moment keep a stable order.
func (s *Store) ListSummaries(opts ListOptions) ([]Summary, error) {
	ids, err := s.List()
	if err != nil {
		return nil, err
	}

	needle := strings.ToLower(strings.TrimSpace(opts.Query))
	out := make([]Summary, 0, len(ids))
	listed := make(map[string]bool, len(ids))
	for _, id := range ids {
		summary, matched, err := s.scanForList(id, opts.Query)
		if err != nil {
			// A transcript that cannot be read is skipped in a listing;
			// the single-session operations report its error.
			continue
		}
		listed[s.Path(id)] = true
		summary.ID = id
		if summary.Archived && !opts.IncludeArchived {
			continue
		}
		if needle != "" && !matched {
			continue
		}
		out = append(out, summary)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Updated.Equal(out[j].Updated) {
			return out[i].Updated.After(out[j].Updated)
		}
		return out[i].ID > out[j].ID
	})

	// Forget the scans of transcripts that are gone, so a long
	// session's cache tracks the library it lists.
	s.summaryMu.Lock()
	for path := range s.summaryCache {
		if !listed[path] {
			delete(s.summaryCache, path)
		}
	}
	s.summaryMu.Unlock()

	return out, nil
}

// GetSummary returns the library entry of one session.
//
// Unlike the listing, a transcript that cannot be read is an error here: the
// caller asked for that session by name.
func (s *Store) GetSummary(id string) (Summary, error) {
	if id == "" {
		return Summary{}, fmt.Errorf("session: the id of the session is empty")
	}
	if !ValidID(id) {
		return Summary{}, fmt.Errorf("session: invalid session id %q", id)
	}
	if _, err := os.Stat(s.Path(id)); err != nil {
		if os.IsNotExist(err) {
			return Summary{}, fmt.Errorf("session: no session %q in %s", id, s.dir)
		}
		return Summary{}, fmt.Errorf("session: stat the transcript %s: %w", id, err)
	}

	summary, _, err := scanTranscript(s.Path(id), "")
	if err != nil {
		return Summary{}, err
	}
	summary.ID = id
	return summary, nil
}

// scanTranscript reads a transcript once and collects its library entry.
//
// The scan is streaming: a long transcript is not loaded into memory. A
// line that does not parse stops the scan and keeps what was read before
// it, the same tolerance a crash-truncated transcript gets: the metadata of
// a transcript that died mid-write is still the metadata of its readable
// prefix. A file that cannot be opened or read is an error.
//
// query is matched case-insensitively against the name, the title and
// every block of every user message. An empty query matches everything.
func scanTranscript(path, query string) (Summary, bool, error) {
	summary, matched, _, _, err := scanTranscriptBlocks(path, query)
	return summary, matched, err
}

// maxCachedSearchBytes caps the lowercased search blocks a cached
// summary retains for query filtering: past it the entry keeps the
// summary but reports itself incomplete, and queries scan fresh.
const maxCachedSearchBytes = 256 * 1024

// scanEntry is one folded conversation entry of a transcript scan:
// a user message (with its blocks) or another event, kept so a
// rewind can hide the entries after its target.
type scanEntry struct {
	seq    int
	user   bool
	blocks []string
}

// scanTranscriptBlocks is scanTranscript plus the lowercased texts
// the query matched against (the live user blocks, the name, the
// title), so ListSummaries can cache a scan and answer later
// queries from memory. The fourth result reports whether the blocks
// are complete (not cut by maxCachedSearchBytes).
func scanTranscriptBlocks(path, query string) (Summary, bool, []string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return Summary{}, false, nil, false, fmt.Errorf("session: open the transcript %s: %w", path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return Summary{}, false, nil, false, fmt.Errorf("session: stat the transcript %s: %w", path, err)
	}
	if info.Size() > maxTranscriptBytes {
		return Summary{}, false, nil, false, fmt.Errorf(
			"session: the transcript %s is larger than the %d-byte read limit",
			path, maxTranscriptBytes)
	}

	var summary Summary
	summary.Updated = info.ModTime()

	needle := strings.ToLower(strings.TrimSpace(query))

	// The conversation of the summary is folded like LiveEvents: a rewind
	// hides the entries after its target and a redo brings them back. The
	// metadata and the session info are applied over the raw stream, so a
	// name survives a rollback of the conversation.
	var (
		live         []scanEntry
		pendingTail  []scanEntry
		pendingValid bool
	)
	truncate := func(targetSeq int) {
		kept := make([]scanEntry, 0, len(live))
		var tail []scanEntry
		for _, e := range live {
			if e.seq > targetSeq {
				tail = append(tail, e)
				continue
			}
			kept = append(kept, e)
		}
		live = kept
		pendingTail = tail
		pendingValid = true
	}

	reader := bufio.NewReaderSize(file, 64*1024)
	total := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		total += len(line)
		if total > maxTranscriptBytes {
			return Summary{}, false, nil, false, fmt.Errorf(
				"session: the transcript %s is larger than the %d-byte read limit",
				path, maxTranscriptBytes)
		}

		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			var ev Event
			if unmarshalErr := json.Unmarshal([]byte(trimmed), &ev); unmarshalErr != nil {
				// A partial line at the end of a transcript cut short by
				// a crash, or a corrupt tail: the events before it were
				// read completely and are kept.
				break
			}

			switch ev.Type {
			case EventUserMessage:
				pendingTail, pendingValid = nil, false
				entry := scanEntry{seq: ev.Seq, user: true}
				if ev.Message != nil {
					entry.blocks = append([]string(nil), ev.Message.Blocks...)
				}
				live = append(live, entry)

			case EventAssistantMessage:
				pendingTail, pendingValid = nil, false
				live = append(live, scanEntry{seq: ev.Seq})

			case EventToolCall, EventToolResult, EventCompaction, EventSkillInvocation, EventCommandInvocation:
				pendingTail, pendingValid = nil, false

			case EventRewind:
				pendingTail, pendingValid = nil, false
				if ev.Rewind != nil && ev.Rewind.Scope != ScopeCode {
					truncate(ev.Rewind.TargetSeq)
				}

			case EventRewindRedo:
				if ev.Rewind != nil && ev.Rewind.Scope != ScopeCode && pendingValid {
					live = append(live, pendingTail...)
				}
				pendingTail, pendingValid = nil, false

			case EventSessionStart:
				if ev.Session != nil {
					if ev.Session.Model != "" {
						summary.Model = ev.Session.Model
					}
					if ev.Session.WorkDir != "" {
						summary.WorkDir = ev.Session.WorkDir
					}
				}

			case EventSessionMetadata:
				if ev.Metadata != nil {
					if ev.Metadata.Name != nil {
						summary.Name = *ev.Metadata.Name
					}
					if ev.Metadata.Archived != nil {
						summary.Archived = *ev.Metadata.Archived
					}
					if ev.Metadata.Pinned != nil {
						summary.Pinned = *ev.Metadata.Pinned
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return Summary{}, false, nil, false, fmt.Errorf("session: read the transcript %s: %w", path, readErr)
		}
	}

	summary, matched, blocks, complete := finishTranscriptScan(live, needle, summary)
	return summary, matched, blocks, complete, nil
}

// finishTranscriptScan folds the scanned entries into the summary's
// message count and title, evaluates the query against the live
// user blocks, the name and the title, and collects the lowercased
// search texts (complete=false past maxCachedSearchBytes).
func finishTranscriptScan(live []scanEntry, needle string, summary Summary) (Summary, bool, []string, bool) {
	matched := needle == ""
	summary.Messages = len(live)
	hasTitle := false
	var blocks []string
	searchBytes := 0
	complete := true
	addBlock := func(text string) {
		if !complete {
			return
		}
		lower := strings.ToLower(text)
		searchBytes += len(lower)
		if searchBytes > maxCachedSearchBytes {
			complete = false
			blocks = nil
			return
		}
		blocks = append(blocks, lower)
	}
	for _, entry := range live {
		if !entry.user {
			continue
		}
		if !hasTitle {
			hasTitle = true
			if len(entry.blocks) > 0 {
				summary.Title = truncateSummaryTitle(entry.blocks[0], summaryTitleRunes)
			}
		}
		for _, block := range entry.blocks {
			addBlock(block)
			if !matched && containsFold(block, needle) {
				matched = true
			}
		}
	}

	// The name is metadata and can be written after the messages, so it
	// is matched once the whole readable transcript has been scanned.
	if summary.Name != "" {
		addBlock(summary.Name)
		if !matched && containsFold(summary.Name, needle) {
			matched = true
		}
	}
	if summary.Title != "" {
		addBlock(summary.Title)
		if !matched && containsFold(summary.Title, needle) {
			matched = true
		}
	}

	return summary, matched, blocks, complete
}

// containsFold reports whether s contains needle, both already compared in
// lower case.
func containsFold(s, needle string) bool {
	return needle != "" && strings.Contains(strings.ToLower(s), needle)
}

// truncateSummaryTitle cuts a title to at most limit runes, with an
// ellipsis when it was cut.
func truncateSummaryTitle(text string, limit int) string {
	return limitpkg.RuneEllipsis(text, limit)
}

// checkMutable refuses a session that cannot be changed in place: an
// invalid identifier, a transcript that does not exist, and a session that
// is live in another process (or in this one, through its open writer).
//
// The live guard is the lock file the writer holds for as long as the
// transcript is open: appending a metadata event beside a running writer
// would race with it on the sequence numbers and the file position.
func (s *Store) checkMutable(id string) error {
	if !ValidID(id) {
		return fmt.Errorf("session: invalid session id %q", id)
	}
	if _, err := os.Stat(s.Path(id)); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("session: no session %q in %s", id, s.dir)
		}
		return fmt.Errorf("session: stat the transcript %s: %w", id, err)
	}
	lock := s.Path(id) + ".lock"
	if _, err := os.Stat(lock); err == nil {
		return fmt.Errorf("session %s is live: the transcript is open in another process; remove %s if that process is gone", id, lock)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("session: check the lock of %s: %w", id, err)
	}
	return nil
}

// appendMetadata appends one metadata event to a transcript.
//
// The transcript is never rewritten: the event is added at the end with
// the next sequence number, and the file is synced before the call
// returns. The metadata is redacted on the way in, like every other event.
func (s *Store) appendMetadata(id string, meta MetadataInfo) error {
	if err := s.checkMutable(id); err != nil {
		return err
	}

	transcript, err := s.Open(id)
	if err != nil {
		return err
	}

	ev := Event{
		Type:     EventSessionMetadata,
		Time:     time.Now().UTC(),
		Seq:      transcript.LastSeq() + 1,
		Metadata: &meta,
	}
	redactEvent(&ev)

	line, err := json.Marshal(&ev)
	if err != nil {
		return fmt.Errorf("session: encode the metadata of %s: %w", id, err)
	}
	line = append(line, '\n')

	file, err := os.OpenFile(s.Path(id), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("session: open the transcript %s for writing: %w", id, err)
	}
	if _, err := file.Write(line); err != nil {
		_ = file.Close()
		return fmt.Errorf("session: write the metadata of %s: %w", id, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("session: flush the metadata of %s: %w", id, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("session: close the transcript %s: %w", id, err)
	}
	return nil
}

// Rename sets the name of a session. An empty name clears it.
//
// The name is trimmed, limited to 200 runes, refused when it carries a
// control character (a name is one line of text), and redacted before it
// is written.
func (s *Store) Rename(id, name string) error {
	trimmed := strings.TrimSpace(name)
	if err := validateSessionName(trimmed); err != nil {
		return err
	}
	redacted := Redact(trimmed)
	return s.appendMetadata(id, MetadataInfo{Name: &redacted})
}

// validateSessionName checks the name a user asked for.
func validateSessionName(name string) error {
	if runes := []rune(name); len(runes) > maxSessionNameRunes {
		return fmt.Errorf("session: the name is %d characters long, the limit is %d", len(runes), maxSessionNameRunes)
	}
	for _, r := range name {
		if r == '\u2028' || r == '\u2029' || unicode.IsControl(r) {
			return fmt.Errorf("session: the name contains a control character")
		}
	}
	return nil
}

// SetArchived hides or shows a session in the default listing.
//
// An archived session is not deleted: its transcript stays, it is never
// pruned, and it can be unarchived or resumed at any time.
func (s *Store) SetArchived(id string, archived bool) error {
	return s.appendMetadata(id, MetadataInfo{Archived: &archived})
}

// SetPinned pins or unpins a session. A pinned session is never pruned.
func (s *Store) SetPinned(id string, pinned bool) error {
	return s.appendMetadata(id, MetadataInfo{Pinned: &pinned})
}

// Delete removes the transcript of a session for good.
//
// A live session cannot be deleted: the lock file refuses it. The
// remembered markers (last-session and per-directory) are not cleaned up
// here: remembered and rememberedAt check that the transcript still exists
// and treat a missing one as stale, so a marker heals itself.
func (s *Store) Delete(id string) error {
	if err := s.checkMutable(id); err != nil {
		return err
	}
	if err := os.Remove(s.Path(id)); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("session: no session %q in %s", id, s.dir)
		}
		return fmt.Errorf("session: remove the transcript %s: %w", id, err)
	}
	return nil
}

// FindByNameOrID resolves a session reference: an identifier, or a name
// matched case-insensitively against the names of the sessions, archived
// ones included.
//
// A name that matches no session is a not-found error, and a name that
// matches more than one is an ambiguous error that names the count and
// the identifiers: guessing between two sessions is worse than asking.
func (s *Store) FindByNameOrID(nameOrID string) (string, error) {
	ref := strings.TrimSpace(nameOrID)
	if ref == "" {
		return "", fmt.Errorf("session: the session to find is empty")
	}
	if ValidID(ref) {
		if _, err := os.Stat(s.Path(ref)); err == nil {
			return ref, nil
		}
	}

	summaries, err := s.ListSummaries(ListOptions{IncludeArchived: true})
	if err != nil {
		return "", err
	}

	var matches []string
	for _, summary := range summaries {
		if summary.Name != "" && strings.EqualFold(summary.Name, ref) {
			matches = append(matches, summary.ID)
		}
	}

	switch len(matches) {
	case 0:
		return "", fmt.Errorf("session: no session named %q", ref)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("session: %d sessions are named %q (%s); pass the id instead",
			len(matches), ref, strings.Join(matches, ", "))
	}
}

// ForkPoint is one place a session can be forked: the prompt at a 1-based
// user-message index.
type ForkPoint struct {
	// Index is the 1-based user-message number this point forks before:
	// the message itself is not part of the fork.
	Index int `json:"index"`

	// Seq is the sequence number of the user_message event.
	Seq int `json:"seq"`

	// Text is the first block of the message, truncated to 80 runes with
	// an ellipsis, the same way a summary title is.
	Text string `json:"text"`

	// Time is when the user message was recorded.
	Time time.Time `json:"time"`
}

// ForkPoints returns the user messages of a session as fork points, in
// chronological order.
//
// The scan is streaming and read-only, so a live session can be listed too;
// a transcript cut short by a crash keeps its readable prefix, the same
// tolerance the library scan has. The first block of each message is what
// the picker shows, truncated like a summary title.
func (s *Store) ForkPoints(id string) ([]ForkPoint, error) {
	if id == "" {
		return nil, fmt.Errorf("session: the id of the session to list fork points of is empty")
	}
	if !ValidID(id) {
		return nil, fmt.Errorf("session: invalid session id %q", id)
	}

	path := s.Path(id)
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("session: no session %q in %s", id, s.dir)
		}
		return nil, fmt.Errorf("session: open the transcript %s: %w", id, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("session: stat the transcript %s: %w", path, err)
	}
	if info.Size() > maxTranscriptBytes {
		return nil, fmt.Errorf(
			"session: the transcript %s is larger than the %d-byte read limit",
			path, maxTranscriptBytes)
	}

	// The points are folded like LiveEvents: a prompt hidden by a rewind
	// disappears from the picker, and a redo brings it back. The indices
	// are renumbered over the live prompts, so they stay 1..N.
	var (
		live         []Event
		pendingTail  []Event
		pendingValid bool
	)
	total := 0
	reader := bufio.NewReaderSize(file, 64*1024)
	for {
		line, readErr := reader.ReadBytes('\n')
		total += len(line)
		if total > maxTranscriptBytes {
			return nil, fmt.Errorf(
				"session: the transcript %s is larger than the %d-byte read limit",
				path, maxTranscriptBytes)
		}

		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			var ev Event
			if unmarshalErr := json.Unmarshal([]byte(trimmed), &ev); unmarshalErr != nil {
				// A partial line at the end of a transcript cut short by
				// a crash: the events before it were read completely.
				break
			}
			switch ev.Type {
			case EventUserMessage:
				pendingTail, pendingValid = nil, false
				live = append(live, ev)
			case EventAssistantMessage, EventToolCall, EventToolResult,
				EventCompaction, EventSkillInvocation, EventCommandInvocation:
				pendingTail, pendingValid = nil, false
			case EventRewind:
				pendingTail, pendingValid = nil, false
				if ev.Rewind != nil && ev.Rewind.Scope != ScopeCode {
					kept := make([]Event, 0, len(live))
					var tail []Event
					for _, keptEv := range live {
						if keptEv.Seq > ev.Rewind.TargetSeq {
							tail = append(tail, keptEv)
							continue
						}
						kept = append(kept, keptEv)
					}
					live = kept
					pendingTail = tail
					pendingValid = true
				}
			case EventRewindRedo:
				if ev.Rewind != nil && ev.Rewind.Scope != ScopeCode && pendingValid {
					live = append(live, pendingTail...)
				}
				pendingTail, pendingValid = nil, false
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("session: read the transcript %s: %w", path, readErr)
		}
	}

	points := make([]ForkPoint, 0, len(live))
	for _, ev := range live {
		text := ""
		if ev.Message != nil && len(ev.Message.Blocks) > 0 {
			text = truncateSummaryTitle(ev.Message.Blocks[0], summaryTitleRunes)
		}
		points = append(points, ForkPoint{
			Index: len(points) + 1,
			Seq:   ev.Seq,
			Text:  text,
			Time:  ev.Time,
		})
	}

	return points, nil
}

// Fork copies the conversation of a session up to a branch point into a
// new session and returns the identifier of the new session.
//
// atUserMessage is the 1-based index of the first user message the fork
// does not include: everything before it is copied. Zero means the end of
// the session, copying every event, and the recorded ForkedAtUserMessage is
// then the source's user-message count plus one. A negative index and an
// index past the last user message are errors.
//
// The boundary is the start of a user message, so it never splits a tool
// call from its result in a healthy transcript: a user prompt is written
// only after the turn before it finished. A source that was cut short by a
// crash is read with the same tolerance as a resume, and a half exchange it
// carried is dropped by the sanitize step when the fork is rebuilt. The
// source is only read: it is opened read-only, and a live session is fine to
// fork.
//
// The fork starts with its own session_start event (sequence 1) carrying
// the source's model, working directory and version, plus the source id and
// the branch point. The copied events are renumbered from 2. The source's
// session_start, session_end and session_metadata events are left behind:
// the fork has its own start and begins unnamed, unarchived and unpinned, so
// a name lookup stays unambiguous. Every copied event was redacted when it
// was written, and re-encoding goes through the writer that redacts again:
// nothing new is exposed. A failure while writing removes the partial
// transcript and releases the new lock; the source is never modified.
func (s *Store) Fork(id string, atUserMessage int) (string, error) {
	if atUserMessage < 0 {
		return "", fmt.Errorf("session: cannot fork at user message %d: the index starts at 1", atUserMessage)
	}
	if id == "" {
		return "", fmt.Errorf("session: the id of the session to fork is empty")
	}
	if !ValidID(id) {
		return "", fmt.Errorf("session: invalid session id %q", id)
	}

	source, err := s.Open(id)
	if err != nil {
		return "", err
	}

	// A fork copies the live conversation: the events hidden by a rewind
	// are not part of it, and a redo brings them back into the live list.
	live := LiveEvents(source.Events)

	// Find the boundary: the index of the at-th user_message event, or
	// the end of the live conversation for a fork from the end.
	userCount := 0
	cut := len(live)
	for i, ev := range live {
		if ev.Type != EventUserMessage {
			continue
		}
		userCount++
		if atUserMessage > 0 && userCount == atUserMessage {
			cut = i
			break
		}
	}
	if atUserMessage > 0 && cut == len(live) && userCount < atUserMessage {
		return "", fmt.Errorf("session %s: cannot fork at user message %d: the session has %d user messages",
			id, atUserMessage, userCount)
	}
	forkedAt := atUserMessage
	if forkedAt == 0 {
		forkedAt = userCount + 1
	}

	// The fork carries the identity of the source's first non-empty
	// session_start: its model, working directory and version.
	var sourceInfo SessionInfo
	for _, ev := range live {
		if ev.Type != EventSessionStart || ev.Session == nil {
			continue
		}
		if ev.Session.Model == "" && ev.Session.WorkDir == "" && ev.Session.Version == "" {
			continue
		}
		sourceInfo = *ev.Session
		break
	}

	copied := make([]Event, 0, cut)
	for i := 0; i < cut; i++ {
		ev := live[i]
		switch ev.Type {
		case EventSessionStart, EventSessionEnd, EventSessionMetadata,
			EventRewind, EventRewindRedo:
			continue
		}
		copied = append(copied, ev)
	}

	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return "", fmt.Errorf("session: create the sessions directory: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < createAttempts; attempt++ {
		newID := NewID(time.Now())
		info := SessionInfo{
			ID:                  newID,
			Model:               sourceInfo.Model,
			WorkDir:             sourceInfo.WorkDir,
			Version:             sourceInfo.Version,
			ForkedFrom:          id,
			ForkedAtUserMessage: forkedAt,
		}
		if err := s.writeTranscript(newID, info, copied); err != nil {
			if errors.Is(err, ErrSessionExists) {
				lastErr = err
				continue
			}
			return "", err
		}

		// The fork is the session that was opened last, both globally and
		// for the working directory it records, the same way Create
		// remembers a new session.
		if err := s.Remember(newID); err != nil {
			_ = os.Remove(s.Path(newID))
			return "", err
		}
		if info.WorkDir != "" {
			if err := s.RememberFor(info.WorkDir, newID); err != nil {
				_ = os.Remove(s.Path(newID))
				return "", err
			}
		}
		return newID, nil
	}
	return "", fmt.Errorf("session: no free identifier for the fork after %d attempts: %w", createAttempts, lastErr)
}

// writeTranscript writes the transcript of a new session (a fork or an
// import) and releases its lock before returning.
//
// Any failure removes the partial file: the session is either the whole
// list of events or it does not exist.
func (s *Store) writeTranscript(id string, info SessionInfo, events []Event) error {
	if _, err := os.Stat(s.Path(id)); err == nil {
		return fmt.Errorf("session %s: %w", id, ErrSessionExists)
	}

	lock, err := s.acquireLock(id)
	if err != nil {
		if _, statErr := os.Stat(s.Path(id) + ".lock"); statErr == nil {
			// Another writer is creating the same identifier: draw again.
			return fmt.Errorf("session %s: %w", id, ErrSessionExists)
		}
		return err
	}

	file, err := os.OpenFile(s.Path(id), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		releaseLock(lock)
		if os.IsExist(err) {
			return fmt.Errorf("session %s: %w", id, ErrSessionExists)
		}
		return fmt.Errorf("session: create the transcript %s: %w", id, err)
	}

	cleanup := func() {
		_ = file.Close()
		releaseLock(lock)
		_ = os.Remove(s.Path(id))
	}

	w := &Writer{file: file, encoder: json.NewEncoder(file), lockPath: lock}
	if err := w.Record(Event{Type: EventSessionStart, Session: &info}); err != nil {
		cleanup()
		return err
	}
	for _, ev := range events {
		// Record renumbers the sequence from 1 and redacts the event on
		// the way in: the copied events keep their type, time and payload.
		if err := w.Record(ev); err != nil {
			cleanup()
			return err
		}
	}
	// The copy bypasses Writer.Close, so flush the interval-batched
	// sync here: the copied transcript must be durable when it lands.
	if err := w.flush(); err != nil {
		cleanup()
		return err
	}

	if err := file.Close(); err != nil {
		releaseLock(lock)
		_ = os.Remove(s.Path(id))
		return fmt.Errorf("session: close the transcript %s: %w", id, err)
	}
	releaseLock(lock)
	return nil
}
