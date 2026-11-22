package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// transcriptSuffix is the extension of a transcript file.
const transcriptSuffix = ".jsonl"

// lastSessionFile names the file that remembers the session that was
// opened last.
//
// The file system cannot always tell two transcripts apart: two sessions
// started in the same second can carry the same timestamp, and the
// answer would be a coin flip. The store knows which session it opened,
// so it writes the answer down.
const lastSessionFile = "last-session"

// Store is the directory that holds the transcripts.
//
// The store is the only writer of a transcript, and it is the only place
// where the redaction happens: everything that reaches a file goes through
// it.
type Store struct {
	dir string
}

// NewStore returns a store over a directory.
//
// The directory is created when it is missing, so a first run on a clean
// machine does not fail on a missing ~/.benett.
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

// Dir returns the directory of the store.
func (s *Store) Dir() string {
	return s.dir
}

// Path returns the path of the transcript of a session.
func (s *Store) Path(id string) string {
	return filepath.Join(s.dir, id+transcriptSuffix)
}

// ErrSessionExists says the transcript of a session is already there.
//
// It is returned when a new session is given an identifier that is taken:
// two sessions must never share a transcript.
var ErrSessionExists = errors.New("session: the transcript already exists")

// createAttempts is how many times a new session draws an identifier
// before it gives up.
//
// The identifier carries four hex characters of randomness, so two
// sessions started in the same second collide once in a while. Drawing
// again is cheaper than a longer identifier.
const createAttempts = 10

// Create starts a new session and returns the writer of its transcript.
//
// The file is created with the session_start event, so a transcript is
// never empty: a session that dies before anything else happened still
// says that it existed.
func (s *Store) Create(id string, info SessionInfo) (*Writer, error) {
	if id == "" {
		return nil, fmt.Errorf("session: the id of a new session is empty")
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, fmt.Errorf("session: create the sessions directory: %w", err)
	}

	info.ID = id
	file, err := os.OpenFile(s.Path(id), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("session %s: %w", id, ErrSessionExists)
		}
		return nil, fmt.Errorf("session: create the transcript %s: %w", id, err)
	}

	w := &Writer{file: file, encoder: json.NewEncoder(file)}
	if err := w.Record(Event{Type: EventSessionStart, Session: &info}); err != nil {
		file.Close()
		return nil, err
	}

	// A new session is the one that was opened last.
	if err := s.Remember(id); err != nil {
		file.Close()
		return nil, err
	}

	return w, nil
}

// Remember writes down the session that was opened last.
//
// The file is small and it is written once per session: it is the answer
// to "which session was I working on", which the timestamps of the
// transcripts cannot always give.
func (s *Store) Remember(id string) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("session: create the sessions directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(s.dir, lastSessionFile), []byte(id+"\n"), 0o600); err != nil {
		return fmt.Errorf("session: remember the last session: %w", err)
	}
	return nil
}

// remembered returns the session the store opened last.
func (s *Store) remembered() string {
	data, err := os.ReadFile(filepath.Join(s.dir, lastSessionFile))
	if err != nil {
		return ""
	}

	id := strings.TrimSpace(string(data))
	if id == "" {
		return ""
	}
	if _, err := os.Stat(s.Path(id)); err != nil {
		// The session it names is gone: the answer is stale.
		return ""
	}
	return id
}

// CreateNew starts a session with a fresh identifier.
//
// The identifier is drawn again when it is taken, so a session never
// overwrites the transcript of another one.
func (s *Store) CreateNew(info SessionInfo) (*Writer, string, error) {
	for attempt := 0; attempt < createAttempts; attempt++ {
		id := NewID(time.Now())
		writer, err := s.Create(id, info)
		if err == nil {
			return writer, id, nil
		}
		if !errors.Is(err, ErrSessionExists) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("session: no free identifier after %d attempts", createAttempts)
}

// Reopen continues the transcript of an existing session.
//
// The session keeps its identity: the history of a conversation stays in
// one file, and the events of the resumed part follow the events of the
// part before.
func (s *Store) Reopen(id string, info SessionInfo) (*Writer, error) {
	if id == "" {
		return nil, fmt.Errorf("session: the id of the session to resume is empty")
	}

	transcript, err := s.Open(id)
	if err != nil {
		return nil, err
	}

	file, err := os.OpenFile(s.Path(id), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("session: open the transcript %s for writing: %w", id, err)
	}

	info.ID = id
	info.Resumed = true

	w := &Writer{file: file, encoder: json.NewEncoder(file), seq: transcript.LastSeq()}
	if err := w.Record(Event{Type: EventSessionStart, Session: &info}); err != nil {
		file.Close()
		return nil, err
	}

	// The session that continues is the one that was opened last.
	if err := s.Remember(id); err != nil {
		file.Close()
		return nil, err
	}

	return w, nil
}

// Open reads the transcript of a session.
//
// A transcript that was cut short by a crash is read up to the last complete
// event: the partial line at the end is dropped and the session is marked
// as truncated. A line in the middle that does not parse is corruption, and
// it is an error: a transcript with a hole in it is not a transcript.
func (s *Store) Open(id string) (*Transcript, error) {
	if id == "" {
		return nil, fmt.Errorf("session: the id of the session to open is empty")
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

	events, truncated, dropped, err := readEvents(path, file)
	if err != nil {
		return nil, err
	}

	return &Transcript{
		ID:        id,
		Events:    events,
		Truncated: truncated,
		Dropped:   dropped,
	}, nil
}

// List returns the identifiers of the stored sessions, oldest first.
//
// The identifiers carry their timestamp, so the order of the file names is
// the order of the sessions.
func (s *Store) List() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("session: list the sessions in %s: %w", s.dir, err)
	}

	var ids []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, transcriptSuffix) {
			continue
		}
		ids = append(ids, strings.TrimSuffix(name, transcriptSuffix))
	}

	sort.Strings(ids)
	return ids, nil
}

// Prune removes the transcripts that are beyond the number that is kept.
//
// The oldest transcripts go first, and the session that is open is never
// one of them: a running session cannot be pruned under its own feet.
//
// A count of zero or less keeps every transcript. The memory of a
// session belongs to the user, and the harness does not delete it
// unless it was told how much of it to keep.
func (s *Store) Prune(keep int, protect string) (int, error) {
	if keep <= 0 {
		return 0, nil
	}

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("session: list the sessions in %s: %w", s.dir, err)
	}

	type transcript struct {
		id      string
		modTime time.Time
	}

	var list []transcript
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, transcriptSuffix) {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}
		list = append(list, transcript{
			id:      strings.TrimSuffix(name, transcriptSuffix),
			modTime: info.ModTime(),
		})
	}

	if len(list) <= keep {
		return 0, nil
	}

	// The oldest first: the session that was written last is the one
	// that was worked on last. The identifier breaks the tie, because
	// two transcripts can carry the same timestamp and the order has to
	// be the same every time.
	sort.Slice(list, func(i, j int) bool {
		if list[i].modTime.Equal(list[j].modTime) {
			return list[i].id < list[j].id
		}
		return list[i].modTime.Before(list[j].modTime)
	})

	removed := 0
	for i := 0; i < len(list)-keep; i++ {
		if list[i].id == protect {
			continue
		}
		if err := os.Remove(s.Path(list[i].id)); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, fmt.Errorf("session: remove the transcript %s: %w", list[i].id, err)
		}
		removed++
	}

	return removed, nil
}

// Latest returns the identifier of the most recent session.
//
// It is what a bare --resume means: continue where the last session
// stopped. The store remembers the session it opened last, so the answer
// is exact even when two sessions were started in the same second and
// their transcripts carry the same timestamp. The newest transcript is
// the fallback for a store that remembers nothing.
func (s *Store) Latest() (string, error) {
	if id := s.remembered(); id != "" {
		return id, nil
	}

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("session: no session to resume in %s", s.dir)
		}
		return "", fmt.Errorf("session: list the sessions in %s: %w", s.dir, err)
	}

	var (
		latest  string
		modTime time.Time
	)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, transcriptSuffix) {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}
		if latest == "" || info.ModTime().After(modTime) {
			latest = strings.TrimSuffix(name, transcriptSuffix)
			modTime = info.ModTime()
		}
	}

	if latest == "" {
		return "", fmt.Errorf("session: no session to resume in %s", s.dir)
	}
	return latest, nil
}

// readEvents parses the events of a transcript.
//
// The returned flag says the file ended in the middle of a line, and the
// number says how many bytes were lost with it.
func readEvents(path string, file *os.File) (events []Event, truncated bool, dropped int, err error) {
	reader := bufio.NewReaderSize(file, 64*1024)

	var lines [][]byte
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			lines = append(lines, line)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, false, 0, fmt.Errorf("session: read the transcript %s: %w", path, readErr)
		}
	}

	for i, line := range lines {
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			continue
		}

		var ev Event
		if unmarshalErr := json.Unmarshal([]byte(trimmed), &ev); unmarshalErr != nil {
			last := i == len(lines)-1
			if last && !strings.HasSuffix(string(line), "\n") {
				// The session died in the middle of a line. The
				// events before it are intact, and the partial
				// line is work that never finished.
				truncated = true
				dropped = len(line)
				break
			}
			return nil, false, 0, fmt.Errorf("session: the transcript %s is corrupt at line %d: %w", path, i+1, unmarshalErr)
		}

		events = append(events, ev)
	}

	return events, truncated, dropped, nil
}

// Writer appends events to a transcript.
//
// The file is synced after every event: a session that is killed has to
// keep the events that came before the kill, because those events are the
// work that was done.
type Writer struct {
	mu      sync.Mutex
	file    *os.File
	encoder *json.Encoder
	seq     int
	closed  bool
}

// Record appends an event to the transcript.
//
// The event is redacted on the way in: a credential never reaches the
// file, whatever the caller passed.
func (w *Writer) Record(ev Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return fmt.Errorf("session: the transcript is closed")
	}

	w.seq++
	ev.Seq = w.seq
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	redactEvent(&ev)

	if err := w.encoder.Encode(&ev); err != nil {
		return fmt.Errorf("session: write the transcript: %w", err)
	}
	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("session: flush the transcript: %w", err)
	}
	return nil
}

// Close ends the session and closes the transcript.
//
// The session_end event says how the session ended, so a transcript that is
// read later tells an unfinished session from a finished one.
func (w *Writer) Close(reason string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true

	info := &SessionInfo{Reason: reason}
	w.seq++
	ev := Event{Type: EventSessionEnd, Seq: w.seq, Time: time.Now().UTC(), Session: info}
	redactEvent(&ev)

	if err := w.encoder.Encode(&ev); err != nil {
		w.file.Close()
		return fmt.Errorf("session: write the transcript: %w", err)
	}
	if err := w.file.Sync(); err != nil {
		w.file.Close()
		return fmt.Errorf("session: flush the transcript: %w", err)
	}
	return w.file.Close()
}
