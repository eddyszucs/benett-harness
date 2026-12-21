package session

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
	for _, id := range ids {
		summary, matched, err := scanTranscript(s.Path(id), opts.Query)
		if err != nil {
			// A transcript that cannot be read is skipped in a listing;
			// the single-session operations report its error.
			continue
		}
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
	file, err := os.Open(path)
	if err != nil {
		return Summary{}, false, fmt.Errorf("session: open the transcript %s: %w", path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return Summary{}, false, fmt.Errorf("session: stat the transcript %s: %w", path, err)
	}
	if info.Size() > maxTranscriptBytes {
		return Summary{}, false, fmt.Errorf(
			"session: the transcript %s is larger than the %d-byte read limit",
			path, maxTranscriptBytes)
	}

	var summary Summary
	summary.Updated = info.ModTime()

	needle := strings.ToLower(strings.TrimSpace(query))
	matched := needle == ""
	hasTitle := false

	reader := bufio.NewReaderSize(file, 64*1024)
	total := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		total += len(line)
		if total > maxTranscriptBytes {
			return Summary{}, false, fmt.Errorf(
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
				summary.Messages++
				if ev.Message == nil {
					break
				}
				if !hasTitle {
					hasTitle = true
					if len(ev.Message.Blocks) > 0 {
						summary.Title = truncateSummaryTitle(ev.Message.Blocks[0], summaryTitleRunes)
					}
				}
				if !matched {
					for _, block := range ev.Message.Blocks {
						if containsFold(block, needle) {
							matched = true
							break
						}
					}
				}

			case EventAssistantMessage:
				summary.Messages++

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
			return Summary{}, false, fmt.Errorf("session: read the transcript %s: %w", path, readErr)
		}
	}

	// The name is metadata and can be written after the messages, so it
	// is matched once the whole readable transcript has been scanned.
	if !matched {
		if summary.Name != "" && containsFold(summary.Name, needle) {
			matched = true
		} else if summary.Title != "" && containsFold(summary.Title, needle) {
			matched = true
		}
	}

	return summary, matched, nil
}

// containsFold reports whether s contains needle, both already compared in
// lower case.
func containsFold(s, needle string) bool {
	return needle != "" && strings.Contains(strings.ToLower(s), needle)
}

// truncateSummaryTitle cuts a title to at most limit runes, with an
// ellipsis when it was cut.
func truncateSummaryTitle(text string, limit int) string {
	if limit < 1 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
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
