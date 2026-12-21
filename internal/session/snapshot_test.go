package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const snapshotTestSession = "20261122-153000-a3f1"

// snapshotEnv returns a work directory and a snapshots directory.
func snapshotEnv(t *testing.T) (work, snaps string) {
	t.Helper()
	return t.TempDir(), t.TempDir()
}

// writeTestFile writes content to a file, creating the parent directory.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// readTestFile reads a file or fails the test.
func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// checkpointFile returns the checkpoint path of a turn.
func checkpointFile(snaps, sessionID string, turn int) string {
	return filepath.Join(snaps, snapshotSessionsDir, sessionID, checkpointPrefix+strconv.Itoa(turn)+checkpointSuffix)
}

// TestCheckpointerRoundTrips checks the restore of a modified, an added and
// a deleted file, the skipped oversize entry and the dedupe of the blobs.
func TestCheckpointerRoundTrips(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, work string) []string
		act   func(t *testing.T, work string)
		check func(t *testing.T, work string, restored, skipped []string)
	}{
		{
			name: "a modified file is restored",
			setup: func(t *testing.T, work string) []string {
				path := filepath.Join(work, "a.txt")
				writeTestFile(t, path, "one")
				return []string{path}
			},
			act: func(t *testing.T, work string) {
				writeTestFile(t, filepath.Join(work, "a.txt"), "two")
			},
			check: func(t *testing.T, work string, restored, skipped []string) {
				path := filepath.Join(work, "a.txt")
				if got := readTestFile(t, path); got != "one" {
					t.Errorf("a.txt = %q, want one", got)
				}
				if len(restored) != 1 || restored[0] != path {
					t.Errorf("restored = %v, want [%s]", restored, path)
				}
				if len(skipped) != 0 {
					t.Errorf("skipped = %v, want none", skipped)
				}
			},
		},
		{
			name: "an added file is removed",
			setup: func(t *testing.T, work string) []string {
				return []string{filepath.Join(work, "added.txt")}
			},
			act: func(t *testing.T, work string) {
				writeTestFile(t, filepath.Join(work, "added.txt"), "new")
			},
			check: func(t *testing.T, work string, restored, skipped []string) {
				if _, err := os.Stat(filepath.Join(work, "added.txt")); !os.IsNotExist(err) {
					t.Errorf("added.txt still exists: %v", err)
				}
			},
		},
		{
			name: "a deleted file is restored",
			setup: func(t *testing.T, work string) []string {
				path := filepath.Join(work, "gone.txt")
				writeTestFile(t, path, "keep")
				return []string{path}
			},
			act: func(t *testing.T, work string) {
				if err := os.Remove(filepath.Join(work, "gone.txt")); err != nil {
					t.Fatalf("remove: %v", err)
				}
			},
			check: func(t *testing.T, work string, restored, skipped []string) {
				if got := readTestFile(t, filepath.Join(work, "gone.txt")); got != "keep" {
					t.Errorf("gone.txt = %q, want keep", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work, snaps := snapshotEnv(t)
			cp := NewCheckpointer(snaps, snapshotTestSession, work)
			paths := tt.setup(t, work)

			cp.BeginTurn(1)
			if err := cp.SnapshotPaths(paths); err != nil {
				t.Fatalf("SnapshotPaths: %v", err)
			}
			cp.EndTurn()
			tt.act(t, work)

			restored, skipped, err := cp.RestoreTo(0)
			if err != nil {
				t.Fatalf("RestoreTo: %v", err)
			}
			tt.check(t, work, restored, skipped)
		})
	}
}

// TestCheckpointerSkipsOversizeFileAndReportsIt checks the 8 MiB cap.
func TestCheckpointerSkipsOversizeFileAndReportsIt(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)

	path := filepath.Join(work, "big.bin")
	big := strings.Repeat("x", maxSnapshotBytes+1)
	writeTestFile(t, path, big)

	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{path}); err != nil {
		t.Fatalf("SnapshotPaths: %v", err)
	}
	cp.EndTurn()

	data, err := os.ReadFile(checkpointFile(snaps, snapshotTestSession, 1))
	if err != nil {
		t.Fatalf("read checkpoint: %v", err)
	}
	var stored Checkpoint
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("parse checkpoint: %v", err)
	}
	if len(stored.Files) != 1 || !stored.Files[0].Skipped || stored.Files[0].Blob != "" {
		t.Fatalf("checkpoint = %+v, want one skipped entry without a blob", stored)
	}

	if err := os.WriteFile(path, []byte("changed"), 0o644); err != nil {
		t.Fatalf("modify: %v", err)
	}
	restored, skipped, err := cp.RestoreTo(0)
	if err != nil {
		t.Fatalf("RestoreTo: %v", err)
	}
	if len(restored) != 0 {
		t.Errorf("restored = %v, want none", restored)
	}
	if len(skipped) != 1 || skipped[0] != path {
		t.Errorf("skipped = %v, want [%s]", skipped, path)
	}
	if got := readTestFile(t, path); got != "changed" {
		t.Errorf("the skipped file was overwritten: %q", got)
	}
}

// TestCheckpointerDedupesBlobs checks that the same content in two turns
// stores one blob.
func TestCheckpointerDedupesBlobs(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	path := filepath.Join(work, "same.txt")
	writeTestFile(t, path, "same content")

	for turn := 1; turn <= 2; turn++ {
		cp.BeginTurn(turn)
		if err := cp.SnapshotPaths([]string{path}); err != nil {
			t.Fatalf("SnapshotPaths turn %d: %v", turn, err)
		}
		cp.EndTurn()
	}

	entries, err := os.ReadDir(filepath.Join(snaps, snapshotBlobDir))
	if err != nil {
		t.Fatalf("read blobs: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("the blob store holds %d blobs, want 1 (deduped by hash)", len(entries))
	}
}

// TestCheckpointerFirstSnapshotOfTurnWins checks that a second change in the
// same turn keeps the state before the first change.
func TestCheckpointerFirstSnapshotOfTurnWins(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	path := filepath.Join(work, "a.txt")
	writeTestFile(t, path, "v1")

	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{path}); err != nil {
		t.Fatalf("SnapshotPaths 1: %v", err)
	}
	writeTestFile(t, path, "v2")
	if err := cp.SnapshotPaths([]string{path}); err != nil {
		t.Fatalf("SnapshotPaths 2: %v", err)
	}
	cp.EndTurn()
	writeTestFile(t, path, "v3")

	if _, _, err := cp.RestoreTo(0); err != nil {
		t.Fatalf("RestoreTo: %v", err)
	}
	if got := readTestFile(t, path); got != "v1" {
		t.Errorf("a.txt = %q, want v1", got)
	}
}

// TestCheckpointerNestedTurnsRestoreInOrder checks the newest-first restore
// across two turns and a partial rollback.
func TestCheckpointerNestedTurnsRestoreInOrder(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	path := filepath.Join(work, "a.txt")
	writeTestFile(t, path, "v1")

	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{path}); err != nil {
		t.Fatalf("SnapshotPaths: %v", err)
	}
	cp.EndTurn()
	writeTestFile(t, path, "v2")

	cp.BeginTurn(2)
	if err := cp.SnapshotPaths([]string{path}); err != nil {
		t.Fatalf("SnapshotPaths: %v", err)
	}
	cp.EndTurn()
	writeTestFile(t, path, "v3")

	// Rewind to before prompt 2 restores the state before turn 2 (v2).
	if _, _, err := cp.RestoreTo(1); err != nil {
		t.Fatalf("RestoreTo(1): %v", err)
	}
	if got := readTestFile(t, path); got != "v2" {
		t.Errorf("a.txt after RestoreTo(1) = %q, want v2", got)
	}
	// Rewind to before prompt 1 restores v1.
	if _, _, err := cp.RestoreTo(0); err != nil {
		t.Fatalf("RestoreTo(0): %v", err)
	}
	if got := readTestFile(t, path); got != "v1" {
		t.Errorf("a.txt after RestoreTo(0) = %q, want v1", got)
	}
}

// TestCheckpointerPersistsIncrementally checks that a checkpoint written
// before EndTurn is readable by a fresh checkpointer, as after a crash.
func TestCheckpointerPersistsIncrementally(t *testing.T) {
	work, snaps := snapshotEnv(t)
	first := filepath.Join(work, "first.txt")
	second := filepath.Join(work, "second.txt")
	writeTestFile(t, first, "first")
	writeTestFile(t, second, "second")

	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{first}); err != nil {
		t.Fatalf("SnapshotPaths first: %v", err)
	}
	if err := cp.SnapshotPaths([]string{second}); err != nil {
		t.Fatalf("SnapshotPaths second: %v", err)
	}
	// No EndTurn: the session "crashed" here.

	writeTestFile(t, first, "changed")
	writeTestFile(t, second, "changed")

	fresh := NewCheckpointer(snaps, snapshotTestSession, work)
	restored, _, err := fresh.RestoreTo(0)
	if err != nil {
		t.Fatalf("RestoreTo: %v", err)
	}
	if len(restored) != 2 {
		t.Fatalf("restored = %v, want both files", restored)
	}
	if got := readTestFile(t, first); got != "first" {
		t.Errorf("first.txt = %q, want first", got)
	}
	if got := readTestFile(t, second); got != "second" {
		t.Errorf("second.txt = %q, want second", got)
	}
}

// TestCheckpointerEmptyTurnWritesNoCheckpoint checks that a turn without any
// snapshot leaves no file.
func TestCheckpointerEmptyTurnWritesNoCheckpoint(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	cp.BeginTurn(1)
	cp.EndTurn()

	if _, err := os.Stat(checkpointFile(snaps, snapshotTestSession, 1)); !os.IsNotExist(err) {
		t.Errorf("an empty turn left a checkpoint file: %v", err)
	}
}

// TestCheckpointerRefusesOutsideWorkDir checks that a snapshot of a path
// outside the working directory is skipped and a restore refuses it.
func TestCheckpointerRefusesOutsideWorkDir(t *testing.T) {
	work, snaps := snapshotEnv(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeTestFile(t, outside, "secret")
	cp := NewCheckpointer(snaps, snapshotTestSession, work)

	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{outside}); err != nil {
		t.Fatalf("SnapshotPaths: %v", err)
	}
	cp.EndTurn()
	if _, err := os.Stat(checkpointFile(snaps, snapshotTestSession, 1)); !os.IsNotExist(err) {
		t.Fatalf("a path outside the working directory was snapshotted: %v", err)
	}

	// A hand-written checkpoint that names a path outside the working
	// directory is refused at restore time and reported as skipped.
	cpPath := checkpointFile(snaps, snapshotTestSession, 1)
	if err := os.MkdirAll(filepath.Dir(cpPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	data, err := json.Marshal(Checkpoint{Turn: 1, Files: []SnapshotEntry{{Path: outside, Existed: true}}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(cpPath, data, 0o644); err != nil {
		t.Fatalf("write checkpoint: %v", err)
	}

	restored, skipped, err := cp.RestoreTo(0)
	if err != nil {
		t.Fatalf("RestoreTo: %v", err)
	}
	if len(restored) != 0 {
		t.Errorf("restored = %v, want none", restored)
	}
	if len(skipped) != 1 || skipped[0] != outside {
		t.Errorf("skipped = %v, want [%s]", skipped, outside)
	}
	if got := readTestFile(t, outside); got != "secret" {
		t.Errorf("the file outside the working directory was touched: %q", got)
	}
}

// TestCheckpointerMissingBlobIsReportedAndOthersContinue checks that one
// missing blob is an error naming the path and the other files still restore.
func TestCheckpointerMissingBlobIsReportedAndOthersContinue(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	broken := filepath.Join(work, "broken.txt")
	ok := filepath.Join(work, "ok.txt")
	writeTestFile(t, broken, "broken")
	writeTestFile(t, ok, "ok")

	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{broken, ok}); err != nil {
		t.Fatalf("SnapshotPaths: %v", err)
	}
	cp.EndTurn()

	// Remove the blob of broken.txt from the store.
	data, err := os.ReadFile(checkpointFile(snaps, snapshotTestSession, 1))
	if err != nil {
		t.Fatalf("read checkpoint: %v", err)
	}
	var stored Checkpoint
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("parse checkpoint: %v", err)
	}
	for _, entry := range stored.Files {
		if entry.Path == broken && entry.Blob != "" {
			if err := os.Remove(filepath.Join(snaps, snapshotBlobDir, entry.Blob)); err != nil {
				t.Fatalf("remove blob: %v", err)
			}
		}
	}

	writeTestFile(t, broken, "changed")
	writeTestFile(t, ok, "changed")

	restored, _, err := cp.RestoreTo(0)
	if err == nil {
		t.Fatal("RestoreTo returned no error although a blob is missing")
	}
	if !strings.Contains(err.Error(), broken) {
		t.Errorf("the error = %q, want it to name %s", err, broken)
	}
	if len(restored) != 1 || restored[0] != ok {
		t.Errorf("restored = %v, want [%s]", restored, ok)
	}
	if got := readTestFile(t, ok); got != "ok" {
		t.Errorf("ok.txt = %q, want ok", got)
	}
}

// TestCheckpointerRedoCaptureAndRestore checks the redo checkpoint round trip.
func TestCheckpointerRedoCaptureAndRestore(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	path := filepath.Join(work, "a.txt")
	writeTestFile(t, path, "v1")

	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{path}); err != nil {
		t.Fatalf("SnapshotPaths: %v", err)
	}
	cp.EndTurn()
	writeTestFile(t, path, "v2")

	// The redo captures the current state (v2) before the restore.
	if err := cp.CaptureRedoState([]string{path}, "7"); err != nil {
		t.Fatalf("CaptureRedoState: %v", err)
	}
	if _, _, err := cp.RestoreTo(0); err != nil {
		t.Fatalf("RestoreTo: %v", err)
	}
	if got := readTestFile(t, path); got != "v1" {
		t.Fatalf("a.txt after RestoreTo = %q, want v1", got)
	}

	restored, skipped, err := cp.RestoreRedo("7")
	if err != nil {
		t.Fatalf("RestoreRedo: %v", err)
	}
	if len(skipped) != 0 {
		t.Errorf("skipped = %v, want none", skipped)
	}
	if len(restored) != 1 || restored[0] != path {
		t.Errorf("restored = %v, want [%s]", restored, path)
	}
	if got := readTestFile(t, path); got != "v2" {
		t.Errorf("a.txt after RestoreRedo = %q, want v2", got)
	}

	if _, _, err := cp.RestoreRedo("missing"); err == nil {
		t.Error("RestoreRedo of an unknown key returned no error")
	}
	if err := cp.CaptureRedoState(nil, "../escape"); err == nil {
		t.Error("CaptureRedoState accepted an unsafe key")
	}
}

// TestCheckpointerPruneAndBlobGC checks the retention limit and the blob GC.
func TestCheckpointerPruneAndBlobGC(t *testing.T) {
	work, snaps := snapshotEnv(t)
	cp := NewCheckpointer(snaps, snapshotTestSession, work)
	path := filepath.Join(work, "a.txt")

	// Five turns, each with distinct content, so each turn has its own blob.
	for turn := 1; turn <= 5; turn++ {
		writeTestFile(t, path, "state-"+strconv.Itoa(turn))
		cp.BeginTurn(turn)
		if err := cp.SnapshotPaths([]string{path}); err != nil {
			t.Fatalf("SnapshotPaths: %v", err)
		}
		cp.EndTurn()
	}

	// Another session refers to the blob of turn 1: the GC of this session
	// must keep it.
	otherDir := filepath.Join(snaps, snapshotSessionsDir, "20261122-153001-b2c2")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatalf("mkdir other: %v", err)
	}
	turn1, err := os.ReadFile(checkpointFile(snaps, snapshotTestSession, 1))
	if err != nil {
		t.Fatalf("read turn 1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, checkpointPrefix+"1"+checkpointSuffix), turn1, 0o644); err != nil {
		t.Fatalf("write other checkpoint: %v", err)
	}
	var parsed Checkpoint
	if err := json.Unmarshal(turn1, &parsed); err != nil {
		t.Fatalf("parse turn 1: %v", err)
	}
	turn1Blob := parsed.Files[0].Blob

	if err := cp.PruneCheckpoints(2); err != nil {
		t.Fatalf("PruneCheckpoints: %v", err)
	}

	// The newest two checkpoints remain: turns 4 and 5.
	for turn := 1; turn <= 5; turn++ {
		_, err := os.Stat(checkpointFile(snaps, snapshotTestSession, turn))
		exists := err == nil
		want := turn >= 4
		if exists != want {
			t.Errorf("checkpoint of turn %d exists = %v, want %v", turn, exists, want)
		}
	}

	// The blob of turn 1 survives (another session references it); the
	// blobs of turns 2 and 3 are gone; the blobs of turns 4 and 5 remain.
	blobs, err := os.ReadDir(filepath.Join(snaps, snapshotBlobDir))
	if err != nil {
		t.Fatalf("read blobs: %v", err)
	}
	var names []string
	for _, blob := range blobs {
		names = append(names, blob.Name())
	}
	if len(names) != 3 {
		t.Fatalf("the blob store holds %d blobs (%v), want 3 (turns 1, 4 and 5)", len(names), names)
	}
	if !contains(names, turn1Blob) {
		t.Errorf("the blob of turn 1, referenced by another session, was collected")
	}
}

// contains reports whether values holds want.
func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
