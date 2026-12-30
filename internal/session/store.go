package session

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// transcriptSuffix is the extension of a transcript file.
const transcriptSuffix = ".jsonl"

// maxTranscriptBytes bounds one transcript read. A transcript larger than
// this is refused loudly rather than loaded until the process runs out of
// memory.
const maxTranscriptBytes = 64 << 20

// sessionIDPattern is the shape NewID produces and the shape a file name
// under the sessions directory may have. It excludes separators, traversal
// and arbitrary file names.
var sessionIDPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{4}$`)

// ValidID reports whether an identifier can safely become a transcript file
// name.
func ValidID(id string) bool {
	return sessionIDPattern.MatchString(id)
}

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

	// summaryMu guards summaryCache, the ListSummaries scan cache
	// (see library.go).
	summaryMu    sync.Mutex
	summaryCache map[string]summaryCacheEntry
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
	if !ValidID(id) {
		return nil, fmt.Errorf("session: invalid session id %q", id)
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, fmt.Errorf("session: create the sessions directory: %w", err)
	}

	lock, err := s.acquireLock(id)
	if err != nil {
		return nil, err
	}

	info.ID = id
	file, err := os.OpenFile(s.Path(id), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		releaseLock(lock)
		if os.IsExist(err) {
			return nil, fmt.Errorf("session %s: %w", id, ErrSessionExists)
		}
		return nil, fmt.Errorf("session: create the transcript %s: %w", id, err)
	}

	w := &Writer{file: file, encoder: json.NewEncoder(file), lockPath: lock}
	if err := w.Record(Event{Type: EventSessionStart, Session: &info}); err != nil {
		_ = w.Close("failed")
		return nil, err
	}

	// A new session is the one that was opened last, both globally and for
	// this working directory.
	if err := s.Remember(id); err != nil {
		_ = w.Close("failed")
		return nil, err
	}
	if info.WorkDir != "" {
		if err := s.RememberFor(info.WorkDir, id); err != nil {
			_ = w.Close("failed")
			return nil, err
		}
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
	if id == "" || !ValidID(id) {
		return ""
	}
	if _, err := os.Stat(s.Path(id)); err != nil {
		// The session it names is gone: the answer is stale.
		return ""
	}
	return id
}

// RememberFor writes down the session last opened in a working directory.
//
// The global last-session marker is kept for older stores, but a bare
// --resume in a project should prefer that project's session.
func (s *Store) RememberFor(workDir, id string) error {
	if workDir == "" {
		return nil
	}
	path := s.lastSessionFor(workDir)
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("session: create the sessions directory: %w", err)
	}
	if err := os.WriteFile(path, []byte(id+"\n"), 0o600); err != nil {
		return fmt.Errorf("session: remember the last session: %w", err)
	}
	return nil
}

// LatestFor returns the most recent session for a working directory, then
// falls back to the global marker for stores created before per-directory
// markers existed.
func (s *Store) LatestFor(workDir string) (string, error) {
	if workDir != "" {
		if id := s.rememberedAt(s.lastSessionFor(workDir)); id != "" {
			return id, nil
		}
	}
	return s.Latest()
}

// lastSessionFor returns the marker path for a working directory.
func (s *Store) lastSessionFor(workDir string) string {
	canonical := workDir
	if abs, err := filepath.Abs(workDir); err == nil {
		canonical = abs
	}
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = resolved
	}
	sum := sha256.Sum256([]byte(filepath.Clean(canonical)))
	return filepath.Join(s.dir, "last-session-"+hex.EncodeToString(sum[:6]))
}

// rememberedAt reads one marker file.
func (s *Store) rememberedAt(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(data))
	if id == "" || !ValidID(id) {
		return ""
	}
	if _, err := os.Stat(s.Path(id)); err != nil {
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
	if !ValidID(id) {
		return nil, fmt.Errorf("session: invalid session id %q", id)
	}

	transcript, err := s.Open(id)
	if err != nil {
		return nil, err
	}

	lock, err := s.acquireLock(id)
	if err != nil {
		return nil, err
	}

	file, err := os.OpenFile(s.Path(id), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		releaseLock(lock)
		return nil, fmt.Errorf("session: open the transcript %s for writing: %w", id, err)
	}

	info.ID = id
	info.Resumed = true

	w := &Writer{file: file, encoder: json.NewEncoder(file), seq: transcript.LastSeq(), lockPath: lock}
	if err := w.Record(Event{Type: EventSessionStart, Session: &info}); err != nil {
		_ = w.Close("failed")
		return nil, err
	}

	// The session that continues is the one that was opened last, both
	// globally and for this working directory.
	if err := s.Remember(id); err != nil {
		_ = w.Close("failed")
		return nil, err
	}
	if info.WorkDir != "" {
		if err := s.RememberFor(info.WorkDir, id); err != nil {
			_ = w.Close("failed")
			return nil, err
		}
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
		id := strings.TrimSuffix(name, transcriptSuffix)
		if !ValidID(id) {
			continue
		}
		ids = append(ids, id)
	}

	sort.Strings(ids)
	return ids, nil
}

// Prune removes the transcripts that are beyond the number that is kept.
//
// The oldest transcripts go first, and the session that is open is never
// one of them: a running session cannot be pruned under its own feet.
//
// Archived and pinned sessions are exempt. They are not removed and they
// do not take one of the slots that keep counts: the library promises that
// archiving hides work without deleting it, and an automatic prune that
// quietly removed an archived transcript would break that promise.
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

	// Count before scanning: the pruning candidates are a subset of
	// the transcripts, so when there are no more transcripts than
	// the keep count nothing can be removed — and no transcript
	// needs reading to learn that. This runs at every session
	// start; a full scan of every transcript to discover an
	// under-limit library was most of startup's file reading.
	transcripts := 0
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), transcriptSuffix) {
			transcripts++
		}
	}
	if transcripts <= keep {
		return 0, nil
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
		id := strings.TrimSuffix(name, transcriptSuffix)

		// The library state of the transcript decides whether it is a
		// pruning candidate at all. A transcript that cannot be scanned
		// is not deleted either: the difference between broken and
		// forgotten is not the store's to guess.
		summary, _, scanErr := scanTranscript(s.Path(id), "")
		if scanErr != nil || summary.Archived || summary.Pinned {
			continue
		}

		list = append(list, transcript{
			id:      id,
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
		if _, lockErr := os.Stat(s.Path(list[i].id) + ".lock"); lockErr == nil {
			// Another live session owns this transcript.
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
		id := strings.TrimSuffix(name, transcriptSuffix)
		if !ValidID(id) {
			continue
		}
		if latest == "" || info.ModTime().After(modTime) {
			latest = id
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

	total := 0
	lineNo := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		total += len(line)
		if total > maxTranscriptBytes {
			return nil, false, 0, fmt.Errorf(
				"session: the transcript %s is larger than the %d-byte read limit",
				path, maxTranscriptBytes)
		}
		if len(line) > 0 {
			lineNo++
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				var ev Event
				if unmarshalErr := json.Unmarshal([]byte(trimmed), &ev); unmarshalErr != nil {
					lastPartial := readErr != nil &&
						errors.Is(readErr, io.EOF) &&
						!strings.HasSuffix(string(line), "\n")
					if lastPartial {
						// The session died in the middle of a line. The
						// events before it are intact, and the partial
						// line is work that never finished.
						truncated = true
						dropped = len(line)
						break
					}
					return nil, false, 0, fmt.Errorf(
						"session: the transcript %s is corrupt at line %d: %w",
						path, lineNo, unmarshalErr)
				}
				events = append(events, ev)
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, false, 0, fmt.Errorf("session: read the transcript %s: %w", path, readErr)
		}
	}

	return events, truncated, dropped, nil
}

// Writer appends events to a transcript.
//
// Every event is written to the file as it happens, so a session
// that is killed keeps the events that came before the kill. The
// file is synced at most once per writerSyncInterval while events
// keep arriving (and always on Close or an explicit flush): a sync
// per event put a disk flush in the middle of every step of the
// agent loop, while the writes themselves already survive a process
// death — the bounded sync only governs power loss, where the
// events of the current interval may be lost.
type Writer struct {
	mu       sync.Mutex
	file     *os.File
	encoder  *json.Encoder
	seq      int
	closed   bool
	lockPath string
	lastSync time.Time
	dirty    bool
}

// writerSyncInterval is the longest a written-but-unsynced stretch
// of transcript may grow before Record syncs it.
const writerSyncInterval = 100 * time.Millisecond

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
	w.dirty = true
	if w.lastSync.IsZero() || time.Since(w.lastSync) >= writerSyncInterval {
		if err := w.file.Sync(); err != nil {
			return fmt.Errorf("session: flush the transcript: %w", err)
		}
		w.lastSync = time.Now()
		w.dirty = false
	}
	return nil
}

// flush syncs the transcript if events were written since the
// last sync. The fork/import copy path writes through a Writer
// without a Close of its own and flushes before closing the file.
func (w *Writer) flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || !w.dirty {
		return nil
	}
	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("session: flush the transcript: %w", err)
	}
	w.lastSync = time.Now()
	w.dirty = false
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
		_ = w.file.Close()
		releaseLock(w.lockPath)
		return fmt.Errorf("session: write the transcript: %w", err)
	}
	if err := w.file.Sync(); err != nil {
		_ = w.file.Close()
		releaseLock(w.lockPath)
		return fmt.Errorf("session: flush the transcript: %w", err)
	}
	err := w.file.Close()
	releaseLock(w.lockPath)
	return err
}

// acquireLock creates the per-session lock file.
func (s *Store) acquireLock(id string) (string, error) {
	path := s.Path(id) + ".lock"
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return "", fmt.Errorf("session %s: the transcript is open in another process; remove %s if that process is gone", id, path)
		}
		return "", fmt.Errorf("session: create the lock for %s: %w", id, err)
	}
	_, _ = fmt.Fprintf(file, "%d\n", os.Getpid())
	_ = file.Close()
	return path, nil
}

// releaseLock removes a lock file. A missing lock is not an error.
func releaseLock(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
}
