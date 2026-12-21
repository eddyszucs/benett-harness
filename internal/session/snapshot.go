package session

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// Snapshot storage.
//
// Before an edit tool changes a file, the harness copies the bytes of the
// file into a content-addressed blob. A checkpoint names, for one turn of
// the conversation, the files the turn was about to change and the blob of
// each one as it was before the turn. The layout under the snapshots
// directory is:
//
//	<dir>/blobs/<sha256hex>              the content of a file, once per hash
//	<dir>/sessions/<sessionID>/cp-<turn>.json    one checkpoint per turn
//	<dir>/sessions/<sessionID>/redo-<key>.json   the state before a restore
//
// The checkpoint is updated on every snapshot call, so a crash in the
// middle of a turn keeps a partial but honest checkpoint: the files whose
// bytes were captured before the crash still roll back, and the ones that
// were never captured are unknown and untouched.
//
// The honest limit of the mechanism is part of the contract: only files
// that benett's own edit tools (write_file, edit_file, apply_patch) change
// are snapshotted. A file changed by a shell command is invisible here and
// a rewind does not restore it.
const (
	// maxSnapshotBytes bounds one snapshotted file. A larger file is
	// recorded as skipped: the restore reports it and leaves it alone.
	maxSnapshotBytes = 8 << 20

	// DefaultKeepCheckpoints is how many numbered checkpoints a session
	// keeps. The older ones are pruned and the blobs no remaining
	// checkpoint refers to are removed.
	DefaultKeepCheckpoints = 100

	snapshotBlobDir     = "blobs"
	snapshotSessionsDir = "sessions"
	checkpointPrefix    = "cp-"
	checkpointSuffix    = ".json"
	redoPrefix          = "redo-"
)

// SnapshotEntry is one file of a checkpoint.
type SnapshotEntry struct {
	// Path is the absolute path of the file.
	Path string `json:"path"`

	// Existed reports whether the file existed when it was snapshotted.
	// A restore of an entry that did not exist removes the file.
	Existed bool `json:"existed"`

	// Blob is the SHA-256 of the content, empty when Existed is false or
	// Skipped is true.
	Blob string `json:"blob,omitempty"`

	// Skipped marks a file that was not captured (too large, or not a
	// regular file). A restore reports it and leaves it alone.
	Skipped bool `json:"skipped,omitempty"`

	// Mode is the permission bits the file had when it was captured. A
	// restore writes the file back with this mode. It is zero for an entry
	// written by a build before the mode was recorded, and the restore
	// falls back to 0o644 for it.
	Mode uint32 `json:"mode,omitempty"`
}

// Checkpoint is the captured state of the files one turn was about to
// change, or the captured state before a restore (a redo checkpoint).
type Checkpoint struct {
	// Turn is the 1-based user prompt the checkpoint belongs to. It is
	// zero for a redo checkpoint.
	Turn int `json:"turn"`

	// Files are the snapshotted files.
	Files []SnapshotEntry `json:"files"`
}

// Checkpointer snapshots the files edit tools are about to change and
// restores them.
//
// A Checkpointer is bound to one session and its working directory. It is
// safe for concurrent use: a subagent runs on its own goroutine while the
// tool call of the parent is waiting for it, and its tools call the same
// hook with the turn of the parent current.
type Checkpointer struct {
	mu        sync.Mutex
	dir       string
	sessionID string
	workDir   string

	turn     int
	lastTurn int
	active   bool
	implicit bool
	files    map[string]SnapshotEntry
	order    []string
}

// NewCheckpointer returns a checkpointer over a snapshots directory, bound
// to a session and its working directory.
//
// The working directory is canonicalized through the symlinks of its
// existing ancestors. The edit tools hand over paths the workspace resolver
// has already resolved, so a workdir kept in a symlinked or junctioned
// spelling would fail the confinement of every canonical path and the
// snapshots would silently vanish.
func NewCheckpointer(snapshotsDir, sessionID, workDir string) *Checkpointer {
	canonical := ""
	if workDir != "" {
		canonical = resolveAncestors(workDir)
	}
	return &Checkpointer{
		dir:       snapshotsDir,
		sessionID: sessionID,
		workDir:   canonical,
	}
}

// BeginTurn starts a new turn: snapshots are attached to this 1-based user
// prompt until EndTurn.
//
// A real turn that starts with the number of an implicit turn opened by an
// edit between turns adopts the captures of that implicit turn: the state
// before the background edit is the state before this turn, so rewinding
// to before the turn restores it too.
func (c *Checkpointer) BeginTurn(turn int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if turn > c.lastTurn {
		c.lastTurn = turn
	}
	if c.implicit && c.active && c.turn == turn {
		c.implicit = false
		return
	}
	c.turn = turn
	c.active = true
	c.implicit = false
	c.files = map[string]SnapshotEntry{}
	c.order = nil
}

// EndTurn closes the current turn and prunes the checkpoints beyond the
// retention limit when the turn wrote one.
func (c *Checkpointer) EndTurn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	written := len(c.order) > 0
	c.active = false
	c.implicit = false
	c.turn = 0
	c.files = nil
	c.order = nil
	if written {
		_ = c.pruneLocked(DefaultKeepCheckpoints)
	}
}

// SnapshotPaths captures the current state of the files in the current
// turn.
//
// Each path is resolved and confined to the working directory: a path
// outside it is skipped silently, because the tools confine writes to the
// working directory and have nothing to restore outside it. The first
// snapshot of a path in a turn wins: the bytes are the state before the
// first change of the turn. The checkpoint file is rewritten after every
// call, so a crash mid-turn keeps what was captured so far.
//
// A call made between turns — when no turn is active — opens an implicit
// turn numbered one past the last real turn, so an edit a background agent
// makes after the parent turn ended is not dropped. Edits between turns are
// attributed to the next turn: a real turn that starts with the same number
// adopts the captures as its own instead of resetting them. The implicit
// checkpoint is numbered like any other, so a rewind to before it restores
// the state it captured.
func (c *Checkpointer) SnapshotPaths(paths []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.active {
		if len(paths) == 0 {
			return nil
		}
		c.turn = c.lastTurn + 1
		c.active = true
		c.implicit = true
		c.files = map[string]SnapshotEntry{}
		c.order = nil
	}

	changed := false
	for _, path := range paths {
		abs, ok := c.confine(path)
		if !ok {
			continue
		}
		if _, seen := c.files[abs]; seen {
			continue
		}
		entry, err := c.capture(abs)
		if err != nil {
			return fmt.Errorf("snapshot %s: %w", abs, err)
		}
		c.files[abs] = entry
		c.order = append(c.order, abs)
		changed = true
	}
	if !changed || len(c.order) == 0 {
		return nil
	}
	return c.persistCheckpointLocked(Checkpoint{
		Turn:  c.turn,
		Files: c.entriesLocked(),
	})
}

// AffectedPaths returns the files of the checkpoints newer than targetTurn
// (Turn > targetTurn): the files a restore to targetTurn would touch.
func (c *Checkpointer) AffectedPaths(targetTurn int) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	checkpoints, err := c.checkpointsLocked()
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var paths []string
	for _, cp := range checkpoints {
		if cp.Turn <= targetTurn {
			continue
		}
		for _, entry := range cp.Files {
			if entry.Skipped {
				continue
			}
			if _, ok := c.confine(entry.Path); !ok {
				continue
			}
			if seen[entry.Path] {
				continue
			}
			seen[entry.Path] = true
			paths = append(paths, entry.Path)
		}
	}
	return paths, nil
}

// RestoreTo restores the files of every checkpoint newer than targetTurn
// (Turn > targetTurn), newest checkpoint first.
//
// A file that did not exist when it was snapshotted is removed; one that
// did is written back from its blob with the mode it had when captured
// (0o644 for an entry written before the mode was recorded). A path outside
// the working directory — including one whose ancestors were replaced by a
// symlink pointing outside after the capture — and a skipped entry are
// reported and left alone. A missing blob is an error naming the path; the
// other entries still restore, and the errors are joined.
func (c *Checkpointer) RestoreTo(targetTurn int) (restored, skipped []string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	checkpoints, err := c.checkpointsLocked()
	if err != nil {
		return nil, nil, err
	}

	// Newest first: for a path snapshotted in several turns, the oldest
	// turn is applied last, so the file ends in the state before the
	// earliest restored turn.
	sort.SliceStable(checkpoints, func(i, j int) bool {
		return checkpoints[i].Turn > checkpoints[j].Turn
	})

	var errs []error
	for _, cp := range checkpoints {
		if cp.Turn <= targetTurn {
			continue
		}
		c.restoreEntriesLocked(cp.Files, &restored, &skipped, &errs)
	}
	return dedupeStrings(restored), dedupeStrings(skipped), errors.Join(errs...)
}

// CaptureRedoState snapshots the current state of the paths into the redo
// checkpoint named by key. It is called before a code restore so that a
// redo can put the files back.
//
// The key is the sequence number the rewind event will carry; it is chosen
// by the caller before the event is appended. The file is written even when
// paths is empty, so a redo of a rollback that changed no files is a
// harmless no-op.
func (c *Checkpointer) CaptureRedoState(paths []string, key string) error {
	if !validRedoKey(key) {
		return fmt.Errorf("snapshot: invalid redo checkpoint key %q", key)
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	cp := Checkpoint{Turn: 0, Files: make([]SnapshotEntry, 0, len(paths))}
	seen := map[string]bool{}
	for _, path := range paths {
		abs, ok := c.confine(path)
		if !ok || seen[abs] {
			continue
		}
		seen[abs] = true
		entry, err := c.capture(abs)
		if err != nil {
			return fmt.Errorf("snapshot %s: %w", abs, err)
		}
		cp.Files = append(cp.Files, entry)
	}
	return c.writeJSONLocked(c.redoPathLocked(key), cp)
}

// RestoreRedo restores the files of the redo checkpoint of key.
func (c *Checkpointer) RestoreRedo(key string) (restored, skipped []string, err error) {
	if !validRedoKey(key) {
		return nil, nil, fmt.Errorf("snapshot: invalid redo checkpoint key %q", key)
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	path := c.redoPathLocked(key)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf("snapshot: no redo checkpoint %q for session %s", key, c.sessionID)
		}
		return nil, nil, fmt.Errorf("snapshot: read the redo checkpoint %s: %w", path, err)
	}
	var cp Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return nil, nil, fmt.Errorf("snapshot: the redo checkpoint %s is corrupt: %w", path, err)
	}

	var errs []error
	c.restoreEntriesLocked(cp.Files, &restored, &skipped, &errs)
	return dedupeStrings(restored), dedupeStrings(skipped), errors.Join(errs...)
}

// LatestCheckpoint returns the newest numbered checkpoint of the session:
// the one with the highest turn number. A session that has no checkpoint
// yet has none and no error.
func (c *Checkpointer) LatestCheckpoint() (*Checkpoint, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	checkpoints, err := c.checkpointsLocked()
	if err != nil {
		return nil, err
	}
	if len(checkpoints) == 0 {
		return nil, nil
	}
	newest := checkpoints[0]
	for _, cp := range checkpoints[1:] {
		if cp.Turn > newest.Turn {
			newest = cp
		}
	}
	return &newest, nil
}

// ReadBlob returns the content of a snapshot blob by its SHA-256 hash.
func (c *Checkpointer) ReadBlob(hash string) ([]byte, error) {
	if !validBlobHash(hash) {
		return nil, fmt.Errorf("snapshot: invalid blob hash %q", hash)
	}
	data, err := os.ReadFile(filepath.Join(c.dir, snapshotBlobDir, hash))
	if err != nil {
		return nil, fmt.Errorf("snapshot: read the blob %s: %w", hash, err)
	}
	return data, nil
}

// validBlobHash reports whether a string is a SHA-256 hash: 64 lower-case
// hex digits, nothing else, so it cannot leave the blob directory.
func validBlobHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for _, r := range hash {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}

// PruneCheckpoints keeps the newest keep numbered checkpoints of the
// session and removes the older ones, then removes the blobs that no
// remaining checkpoint of this session — and of any other session in the
// same snapshots directory — refers to.
func (c *Checkpointer) PruneCheckpoints(keep int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pruneLocked(keep)
}

// pruneLocked implements PruneCheckpoints with the lock held.
func (c *Checkpointer) pruneLocked(keep int) error {
	if keep <= 0 {
		return nil
	}
	checkpoints, err := c.checkpointsLocked()
	if err != nil {
		return err
	}
	sort.SliceStable(checkpoints, func(i, j int) bool {
		return checkpoints[i].Turn > checkpoints[j].Turn
	})
	if len(checkpoints) > keep {
		for _, cp := range checkpoints[keep:] {
			path := c.checkpointPathLocked(cp.Turn)
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("snapshot: remove the checkpoint %s: %w", path, err)
			}
		}
	}
	if err := c.pruneRedoLocked(keep); err != nil {
		return err
	}
	return c.garbageCollectBlobsLocked()
}

// pruneRedoLocked keeps the newest keep redo checkpoints of the session and
// removes the older ones. The caller holds the lock.
//
// A redo checkpoint is named by a sequence number, so the keys are ordered
// numerically when they parse as integers and lexically otherwise; the
// order only has to be stable and prefer newer keys, because a redo key is
// the sequence of the rewind event that wrote it.
func (c *Checkpointer) pruneRedoLocked(keep int) error {
	dir, err := c.sessionDirLocked()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("snapshot: list the redo checkpoints of %s: %w", c.sessionID, err)
	}
	var keys []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, redoPrefix) || !strings.HasSuffix(name, checkpointSuffix) {
			continue
		}
		keys = append(keys, strings.TrimSuffix(strings.TrimPrefix(name, redoPrefix), checkpointSuffix))
	}
	if len(keys) <= keep {
		return nil
	}
	sort.SliceStable(keys, func(i, j int) bool {
		ai, aErr := strconv.Atoi(keys[i])
		aj, bErr := strconv.Atoi(keys[j])
		switch {
		case aErr == nil && bErr == nil:
			return ai > aj
		case aErr == nil:
			return true
		case bErr == nil:
			return false
		default:
			return keys[i] > keys[j]
		}
	})
	for _, key := range keys[keep:] {
		path := c.redoPathLocked(key)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("snapshot: remove the redo checkpoint %s: %w", path, err)
		}
	}
	return nil
}

// garbageCollectBlobsLocked removes the blobs no checkpoint refers to.
//
// The blob store is shared by every session under the snapshots directory,
// so a blob is kept when any session still refers to it: deleting a blob
// another session's checkpoint needs would break that session's rewind.
func (c *Checkpointer) garbageCollectBlobsLocked() error {
	referenced := map[string]bool{}
	sessionsDir := filepath.Join(c.dir, snapshotSessionsDir)
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("snapshot: list the snapshot sessions: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(sessionsDir, entry.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			name := file.Name()
			if !strings.HasSuffix(name, checkpointSuffix) {
				continue
			}
			if !strings.HasPrefix(name, checkpointPrefix) && !strings.HasPrefix(name, redoPrefix) {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			var cp Checkpoint
			if err := json.Unmarshal(data, &cp); err != nil {
				continue
			}
			for _, e := range cp.Files {
				if e.Blob != "" {
					referenced[e.Blob] = true
				}
			}
		}
	}

	blobDir := filepath.Join(c.dir, snapshotBlobDir)
	blobs, err := os.ReadDir(blobDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("snapshot: list the snapshot blobs: %w", err)
	}
	for _, blob := range blobs {
		if blob.IsDir() || referenced[blob.Name()] {
			continue
		}
		if err := os.Remove(filepath.Join(blobDir, blob.Name())); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("snapshot: remove the blob %s: %w", blob.Name(), err)
		}
	}
	return nil
}

// capture snapshots one absolute path. The caller holds the lock.
func (c *Checkpointer) capture(abs string) (SnapshotEntry, error) {
	entry := SnapshotEntry{Path: abs}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return entry, nil
		}
		return SnapshotEntry{}, err
	}
	entry.Existed = true
	if !info.Mode().IsRegular() || info.Size() > maxSnapshotBytes {
		entry.Skipped = true
		return entry, nil
	}
	entry.Mode = uint32(info.Mode().Perm())
	data, err := os.ReadFile(abs)
	if err != nil {
		if os.IsNotExist(err) {
			entry.Existed = false
			return entry, nil
		}
		return SnapshotEntry{}, err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if err := c.writeBlobLocked(hash, data); err != nil {
		return SnapshotEntry{}, err
	}
	entry.Blob = hash
	return entry, nil
}

// writeBlobLocked stores the content of a blob under its hash. The caller
// holds the lock.
func (c *Checkpointer) writeBlobLocked(hash string, data []byte) error {
	blobDir := filepath.Join(c.dir, snapshotBlobDir)
	path := filepath.Join(blobDir, hash)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	// The blobs hold the content of files that may be private (a 0600
	// credential) and are shared by every session of the snapshots
	// directory, so they are kept owner-only.
	if err := os.MkdirAll(blobDir, 0o700); err != nil {
		return fmt.Errorf("create the blob directory: %w", err)
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("write the blob %s: %w", hash, err)
	}
	return nil
}

// restoreEntriesLocked applies the entries of one checkpoint. The caller
// holds the lock.
func (c *Checkpointer) restoreEntriesLocked(files []SnapshotEntry, restored, skipped *[]string, errs *[]error) {
	for _, entry := range files {
		abs, ok := c.confine(entry.Path)
		if !ok {
			*skipped = append(*skipped, entry.Path)
			continue
		}
		if entry.Skipped {
			*skipped = append(*skipped, abs)
			continue
		}
		// The lexical confinement above is not enough: a directory on the
		// path may have been swapped for a symlink pointing outside the
		// working directory after the capture, and os.Remove, MkdirAll and
		// writeFileAtomic would follow it. Resolve the deepest existing
		// ancestor and refuse the entry when the target has left the
		// working directory. The final component itself is not resolved:
		// a symlink there is replaced or removed as a link, never followed.
		if !c.ancestorConfined(abs) {
			*skipped = append(*skipped, abs)
			*errs = append(*errs, fmt.Errorf("snapshot: %s resolves outside the working directory", abs))
			continue
		}
		if !entry.Existed {
			if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
				*errs = append(*errs, fmt.Errorf("snapshot: remove %s: %w", abs, err))
				continue
			}
			*restored = append(*restored, abs)
			continue
		}
		if entry.Blob == "" {
			*errs = append(*errs, fmt.Errorf("snapshot: %s has no blob", abs))
			continue
		}
		data, err := os.ReadFile(filepath.Join(c.dir, snapshotBlobDir, entry.Blob))
		if err != nil {
			*errs = append(*errs, fmt.Errorf("snapshot: the blob of %s is missing: %w", abs, err))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			*errs = append(*errs, fmt.Errorf("snapshot: create the directory of %s: %w", abs, err))
			continue
		}
		mode := fs.FileMode(entry.Mode).Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := writeFileAtomic(abs, data, mode); err != nil {
			*errs = append(*errs, fmt.Errorf("snapshot: restore %s: %w", abs, err))
			continue
		}
		*restored = append(*restored, abs)
	}
}

// checkpointsLocked returns the numbered checkpoints of the session. The
// caller holds the lock.
func (c *Checkpointer) checkpointsLocked() ([]Checkpoint, error) {
	dir, err := c.sessionDirLocked()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("snapshot: list the checkpoints of %s: %w", c.sessionID, err)
	}
	var checkpoints []Checkpoint
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, checkpointPrefix) || !strings.HasSuffix(name, checkpointSuffix) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("snapshot: read the checkpoint %s: %w", name, err)
		}
		var cp Checkpoint
		if err := json.Unmarshal(data, &cp); err != nil {
			return nil, fmt.Errorf("snapshot: the checkpoint %s is corrupt: %w", name, err)
		}
		checkpoints = append(checkpoints, cp)
	}
	return checkpoints, nil
}

// persistCheckpointLocked writes the checkpoint of the current turn. The
// caller holds the lock.
func (c *Checkpointer) persistCheckpointLocked(cp Checkpoint) error {
	return c.writeJSONLocked(c.checkpointPathLocked(cp.Turn), cp)
}

// writeJSONLocked writes a checkpoint document atomically. The caller holds
// the lock.
func (c *Checkpointer) writeJSONLocked(path string, cp Checkpoint) error {
	if cp.Files == nil {
		cp.Files = []SnapshotEntry{}
	}
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return fmt.Errorf("snapshot: encode the checkpoint: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("snapshot: create the snapshot directory: %w", err)
	}
	if err := writeFileAtomic(path, data, 0o644); err != nil {
		return fmt.Errorf("snapshot: write the checkpoint: %w", err)
	}
	return nil
}

// entriesLocked returns the accumulated entries of the turn in the order
// the paths were first snapshotted. The caller holds the lock.
func (c *Checkpointer) entriesLocked() []SnapshotEntry {
	files := make([]SnapshotEntry, 0, len(c.order))
	for _, path := range c.order {
		files = append(files, c.files[path])
	}
	return files
}

// sessionDirLocked returns the directory of the session's checkpoints. The
// caller holds the lock.
func (c *Checkpointer) sessionDirLocked() (string, error) {
	if c.dir == "" || c.sessionID == "" {
		return "", fmt.Errorf("snapshot: the snapshots directory or the session id is empty")
	}
	if filepath.Base(c.sessionID) != c.sessionID || c.sessionID == "." || c.sessionID == ".." {
		return "", fmt.Errorf("snapshot: invalid session id %q", c.sessionID)
	}
	return filepath.Join(c.dir, snapshotSessionsDir, c.sessionID), nil
}

// checkpointPathLocked returns the file of a numbered checkpoint.
func (c *Checkpointer) checkpointPathLocked(turn int) string {
	return filepath.Join(c.dir, snapshotSessionsDir, c.sessionID,
		checkpointPrefix+strconv.Itoa(turn)+checkpointSuffix)
}

// redoPathLocked returns the file of a redo checkpoint.
func (c *Checkpointer) redoPathLocked(key string) string {
	return filepath.Join(c.dir, snapshotSessionsDir, c.sessionID, redoPrefix+key+checkpointSuffix)
}

// confine resolves a path and reports whether it lies inside the working
// directory of the session.
func (c *Checkpointer) confine(path string) (string, bool) {
	if c.workDir == "" || path == "" {
		return "", false
	}
	abs := path
	if !filepath.IsAbs(abs) {
		resolved, err := filepath.Abs(abs)
		if err != nil {
			return "", false
		}
		abs = resolved
	}
	abs = filepath.Clean(abs)
	rel, err := filepath.Rel(c.workDir, abs)
	if err != nil {
		return "", false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return abs, true
}

// ancestorConfined reports whether path is still inside the working
// directory after the symlinks of its existing ancestors are resolved. The
// final component is not resolved, so a symlink at the path itself is not
// treated as an escape: removing or replacing it touches only the link.
func (c *Checkpointer) ancestorConfined(path string) bool {
	resolved := filepath.Join(resolveAncestors(filepath.Dir(path)), filepath.Base(path))
	_, ok := c.confine(resolved)
	return ok
}

// resolveAncestors returns an absolute, cleaned path with the deepest
// existing ancestor resolved through the workspace resolver, and the
// segments below it re-joined lexically. It falls back to the absolute
// cleaned path when no ancestor can be resolved.
//
// The workspace resolver and not filepath.EvalSymlinks is the authority
// because on Windows EvalSymlinks leaves a directory junction alone, and a
// junctioned workdir is the same case as a symlinked one.
func resolveAncestors(path string) string {
	if path == "" {
		return ""
	}
	abs := path
	if !filepath.IsAbs(abs) {
		if resolved, err := filepath.Abs(abs); err == nil {
			abs = resolved
		}
	}
	abs = filepath.Clean(abs)

	current := abs
	var suffix []string
	for {
		if resolver, err := workspace.New(current, nil); err == nil {
			resolved := resolver.Root()
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

// validRedoKey reports whether a redo key is safe to use as a file name.
func validRedoKey(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r == '-' || r == '_':
		default:
			return false
		}
	}
	return true
}

// dedupeStrings removes duplicates while keeping the first occurrence.
func dedupeStrings(values []string) []string {
	if len(values) <= 1 {
		return values
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// writeFileAtomic writes a file through a temporary file in the same
// directory and renames it into place, so a reader never sees a half
// written checkpoint or blob.
func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".benett-snapshot-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer func() { _ = os.Remove(name) }()

	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
