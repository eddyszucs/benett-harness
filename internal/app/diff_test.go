package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// needGit skips a test that needs git when git is not on the path.
func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}
}

// gitTest runs one git command in a directory and fails the test when it
// fails. The identity is given to the command, not to the machine.
func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.name=benett test",
		"-c", "user.email=benett@example.invalid",
		"-c", "commit.gpgsign=false",
		"-c", "core.autocrlf=false",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// initDiffRepo makes a repository with one empty commit on main.
func initDiffRepo(t *testing.T, dir string) {
	t.Helper()
	needGit(t)
	init := exec.Command("git", "-c", "init.defaultBranch=main", "init", dir)
	if out, err := init.CombinedOutput(); err != nil {
		t.Skipf("git init failed: %v: %s", err, out)
	}
	gitTest(t, dir, "commit", "--allow-empty", "-q", "-m", "initial")
}

// writeDiffFile writes a file of the working directory.
func writeDiffFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// findFile returns the file entry of a view by path.
func findFile(t *testing.T, view *DiffView, path string) FileDiff {
	t.Helper()
	for _, file := range view.Files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("the view has no file %q; files: %v", path, filePaths(view))
	return FileDiff{}
}

// filePaths lists the paths of a view for failure messages.
func filePaths(view *DiffView) []string {
	paths := make([]string, 0, len(view.Files))
	for _, file := range view.Files {
		paths = append(paths, file.Path)
	}
	return paths
}

// hunkText joins the lines of the hunks of a file with their prefixes.
func hunkText(file FileDiff) string {
	var b strings.Builder
	for _, hunk := range file.Hunks {
		for _, line := range hunk.Lines {
			b.WriteByte(line.Kind)
			b.WriteString(line.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// TestParseDiff checks the unified diff parser on the shapes git prints.
func TestParseDiff(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		wantFiles  int
		wantPath   string
		wantStatus string
		wantHunks  int
		wantBinary bool
	}{
		{
			name: "modified with two hunks",
			text: "diff --git a/a.txt b/a.txt\n" +
				"index 1111111..2222222 100644\n" +
				"--- a/a.txt\n" +
				"+++ b/a.txt\n" +
				"@@ -1,3 +1,3 @@\n" +
				" one\n" +
				"-two\n" +
				"+TWO\n" +
				" three\n" +
				"@@ -10,2 +10,3 @@\n" +
				" ten\n" +
				"+eleven\n",
			wantFiles: 1, wantPath: "a.txt", wantStatus: "modified", wantHunks: 2,
		},
		{
			name: "added file",
			text: "diff --git a/new.txt b/new.txt\n" +
				"new file mode 100644\n" +
				"index 0000000..e69de29\n" +
				"--- /dev/null\n" +
				"+++ b/new.txt\n" +
				"@@ -0,0 +1,2 @@\n" +
				"+hello\n" +
				"+world\n",
			wantFiles: 1, wantPath: "new.txt", wantStatus: "added", wantHunks: 1,
		},
		{
			name: "deleted file",
			text: "diff --git a/old.txt b/old.txt\n" +
				"deleted file mode 100644\n" +
				"index e69de29..0000000\n" +
				"--- a/old.txt\n" +
				"+++ /dev/null\n" +
				"@@ -1 +0,0 @@\n" +
				"-bye\n",
			wantFiles: 1, wantPath: "old.txt", wantStatus: "deleted", wantHunks: 1,
		},
		{
			name: "binary file",
			text: "diff --git a/img.png b/img.png\n" +
				"index 1..2 100644\n" +
				"Binary files a/img.png and b/img.png differ\n",
			wantFiles: 1, wantPath: "img.png", wantStatus: "modified", wantBinary: true,
		},
		{
			name: "binary file added",
			text: "diff --git a/x.bin b/x.bin\n" +
				"new file mode 100644\n" +
				"Binary files /dev/null and b/x.bin differ\n",
			wantFiles: 1, wantPath: "x.bin", wantStatus: "added", wantBinary: true,
		},
		{
			name: "no newline at end of file",
			text: "diff --git a/a.txt b/a.txt\n" +
				"--- a/a.txt\n" +
				"+++ b/a.txt\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"\\ No newline at end of file\n" +
				"+new\n",
			wantFiles: 1, wantPath: "a.txt", wantStatus: "modified", wantHunks: 1,
		},
		{
			name: "bare unified diff without a git header",
			text: "--- a/a.txt\n" +
				"+++ b/a.txt\n" +
				"@@ -1 +1 @@\n" +
				"-a\n" +
				"+b\n",
			wantFiles: 1, wantPath: "a.txt", wantStatus: "modified", wantHunks: 1,
		},
		{
			name: "two files",
			text: "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-a\n+b\n" +
				"diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n@@ -1 +1 @@\n-c\n+d\n",
			wantFiles: 2, wantPath: "a.txt", wantStatus: "modified", wantHunks: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			view := parseDiff(tt.text)
			if len(view.Files) != tt.wantFiles {
				t.Fatalf("files = %d, want %d: %v", len(view.Files), tt.wantFiles, filePaths(view))
			}
			file := view.Files[0]
			if file.Path != tt.wantPath {
				t.Errorf("path = %q, want %q", file.Path, tt.wantPath)
			}
			if file.Status != tt.wantStatus {
				t.Errorf("status = %q, want %q", file.Status, tt.wantStatus)
			}
			if len(file.Hunks) != tt.wantHunks {
				t.Errorf("hunks = %d, want %d", len(file.Hunks), tt.wantHunks)
			}
			if file.Binary != tt.wantBinary {
				t.Errorf("binary = %v, want %v", file.Binary, tt.wantBinary)
			}
		})
	}

	t.Run("the hunk lines keep their order and the marker", func(t *testing.T) {
		view := parseDiff("diff --git a/a.txt b/a.txt\n" +
			"--- a/a.txt\n" +
			"+++ b/a.txt\n" +
			"@@ -1,3 +1,3 @@\n" +
			" one\n" +
			"-old\n" +
			"\\ No newline at end of file\n" +
			"+new\n")
		file := view.Files[0]
		if file.Hunks[0].Header != "@@ -1,3 +1,3 @@" {
			t.Errorf("header = %q", file.Hunks[0].Header)
		}
		lines := file.Hunks[0].Lines
		if len(lines) != 4 {
			t.Fatalf("lines = %d, want 4: %+v", len(lines), lines)
		}
		if lines[0].Kind != ' ' || lines[0].Text != "one" {
			t.Errorf("line 0 = %+v", lines[0])
		}
		if lines[1].Kind != '-' || lines[1].Text != "old" {
			t.Errorf("line 1 = %+v", lines[1])
		}
		if lines[2].Kind != '\\' || lines[2].Text != "No newline at end of file" {
			t.Errorf("line 2 = %+v", lines[2])
		}
		if lines[3].Kind != '+' || lines[3].Text != "new" {
			t.Errorf("line 3 = %+v", lines[3])
		}
	})
}

// TestParseDiffCaps checks the truncation contract of the parser: a cap
// stops adding lines or files and says how much was left out.
func TestParseDiffCaps(t *testing.T) {
	t.Run("per-file line cap counts the dropped lines", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("diff --git a/big.txt b/big.txt\n--- a/big.txt\n+++ b/big.txt\n@@ -1,451 +1,451 @@\n")
		for i := 0; i < 450; i++ {
			b.WriteString(" line\n")
		}
		view := parseDiff(b.String())
		if view.Truncated {
			t.Error("the view is marked truncated for a per-file cap")
		}
		file := view.Files[0]
		if !file.Truncated {
			t.Fatal("the file is not marked truncated")
		}
		shown := 0
		for _, hunk := range file.Hunks {
			shown += len(hunk.Lines)
		}
		shown++ // the hunk header counts as a line too
		if shown != maxDiffLinesPerFile {
			t.Errorf("shown lines = %d, want %d", shown, maxDiffLinesPerFile)
		}
		if got := shown + file.LinesDropped; got != 451 {
			t.Errorf("shown + dropped = %d, want 451", got)
		}
	})

	t.Run("file count cap marks the view truncated", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < maxDiffFiles+5; i++ {
			b.WriteString("diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n@@ -1 +1 @@\n-a\n+b\n")
		}
		view := parseDiff(b.String())
		if len(view.Files) != maxDiffFiles {
			t.Errorf("files = %d, want %d", len(view.Files), maxDiffFiles)
		}
		if !view.Truncated {
			t.Error("the view is not marked truncated at the file cap")
		}
	})

	t.Run("byte budget marks the view truncated and stops", func(t *testing.T) {
		line := " " + strings.Repeat("x", 2000) + "\n"
		var b strings.Builder
		b.WriteString("diff --git a/big.txt b/big.txt\n--- a/big.txt\n+++ b/big.txt\n@@ -1,400 +1,400 @@\n")
		for i := 0; i < 399; i++ {
			b.WriteString(line)
		}
		view := parseDiff(b.String())
		if !view.Truncated {
			t.Error("the view is not marked truncated at the byte budget")
		}
		file := view.Files[0]
		if !file.Truncated || file.LinesDropped == 0 {
			t.Errorf("file truncated = %v, dropped = %d; want the file cut too", file.Truncated, file.LinesDropped)
		}
		shown := len(file.Hunks[0].Lines) + 1
		if shown >= maxDiffLinesPerFile {
			t.Errorf("shown lines = %d, want fewer than the per-file cap (the byte budget hit first)", shown)
		}
		if shown+file.LinesDropped != 400 {
			t.Errorf("shown + dropped = %d, want 400", shown+file.LinesDropped)
		}
	})
}

// TestComputeDiffNotGit checks that a directory that is not a repository
// is a fact of the view, not an error.
func TestComputeDiffNotGit(t *testing.T) {
	needGit(t)
	dir := t.TempDir()

	view, err := computeDiff(t.Context(), dir, "", "", DiffScopeUncommitted)
	if err != nil {
		t.Fatalf("computeDiff: %v", err)
	}
	if !view.NotGit {
		t.Error("the view does not say the directory is not a repository")
	}
	if len(view.Files) != 0 {
		t.Errorf("files = %v, want none", filePaths(view))
	}
}

// TestComputeDiffUncommitted checks the uncommitted scope: tracked
// changes plus the untracked files, binary and oversized placeholders.
func TestComputeDiffUncommitted(t *testing.T) {
	work := t.TempDir()
	initDiffRepo(t, work)
	writeDiffFile(t, work, "a.txt", "one\n")
	gitTest(t, work, "add", "a.txt")
	gitTest(t, work, "commit", "-q", "-m", "add a.txt")

	writeDiffFile(t, work, "a.txt", "two\n")
	writeDiffFile(t, work, "new.txt", "hi\n")
	writeDiffFile(t, work, "bin.dat", "\x00\x01\x02binary")
	writeDiffFile(t, work, "big.dat", strings.Repeat("x", maxDiffUntrackedBytes+1))

	view, err := computeDiff(t.Context(), work, "", "", DiffScopeUncommitted)
	if err != nil {
		t.Fatalf("computeDiff: %v", err)
	}
	if view.NotGit {
		t.Fatal("a repository was taken for a non-repository")
	}

	modified := findFile(t, view, "a.txt")
	if modified.Status != "modified" {
		t.Errorf("a.txt status = %q, want modified", modified.Status)
	}
	if got := hunkText(modified); !strings.Contains(got, "-one") || !strings.Contains(got, "+two") {
		t.Errorf("a.txt hunks = %q, want -one and +two", got)
	}

	untracked := findFile(t, view, "new.txt")
	if untracked.Status != "untracked" {
		t.Errorf("new.txt status = %q, want untracked", untracked.Status)
	}
	if got := hunkText(untracked); !strings.Contains(got, "+hi") {
		t.Errorf("new.txt hunks = %q, want +hi", got)
	}

	binary := findFile(t, view, "bin.dat")
	if !binary.Binary || binary.Status != "untracked" {
		t.Errorf("bin.dat = status %q binary %v, want untracked binary", binary.Status, binary.Binary)
	}
	if len(binary.Hunks) != 0 {
		t.Errorf("bin.dat has %d hunks, want none for a binary file", len(binary.Hunks))
	}

	big := findFile(t, view, "big.dat")
	if !big.UntrackedTooLarge || big.Status != "untracked" {
		t.Errorf("big.dat = tooLarge %v status %q, want an untracked placeholder", big.UntrackedTooLarge, big.Status)
	}
}

// TestComputeDiffCommittedBaseAndAll checks the distinction between the
// three git scopes on a feature branch: committed is base..HEAD, base is
// merge-base..worktree without untracked files, all is base plus untracked
// files.
func TestComputeDiffCommittedBaseAndAll(t *testing.T) {
	work := t.TempDir()
	initDiffRepo(t, work)
	writeDiffFile(t, work, "a.txt", "base\n")
	gitTest(t, work, "add", "a.txt")
	gitTest(t, work, "commit", "-q", "-m", "base")

	gitTest(t, work, "checkout", "-q", "-b", "feat")
	writeDiffFile(t, work, "a.txt", "committed\n")
	gitTest(t, work, "add", "a.txt")
	gitTest(t, work, "commit", "-q", "-m", "feat change")

	writeDiffFile(t, work, "a.txt", "uncommitted\n")
	writeDiffFile(t, work, "u.txt", "untracked\n")

	t.Run("committed is base..HEAD", func(t *testing.T) {
		view, err := computeDiff(t.Context(), work, "", "", DiffScopeCommitted)
		if err != nil {
			t.Fatalf("computeDiff: %v", err)
		}
		if view.Base != "main" {
			t.Errorf("base = %q, want main", view.Base)
		}
		if len(view.Files) != 1 {
			t.Fatalf("files = %v, want only a.txt", filePaths(view))
		}
		got := hunkText(findFile(t, view, "a.txt"))
		if !strings.Contains(got, "-base") || !strings.Contains(got, "+committed") {
			t.Errorf("committed diff = %q, want -base +committed", got)
		}
		if strings.Contains(got, "uncommitted") {
			t.Errorf("committed diff includes the working tree: %q", got)
		}
	})

	t.Run("base is merge-base..worktree without untracked files", func(t *testing.T) {
		view, err := computeDiff(t.Context(), work, "", "", DiffScopeBase)
		if err != nil {
			t.Fatalf("computeDiff: %v", err)
		}
		if view.Base != "main" {
			t.Errorf("base = %q, want main", view.Base)
		}
		if len(view.Files) != 1 {
			t.Fatalf("files = %v, want only a.txt", filePaths(view))
		}
		got := hunkText(findFile(t, view, "a.txt"))
		if !strings.Contains(got, "-base") || !strings.Contains(got, "+uncommitted") {
			t.Errorf("base diff = %q, want -base +uncommitted", got)
		}
	})

	t.Run("all is base plus untracked files", func(t *testing.T) {
		view, err := computeDiff(t.Context(), work, "", "", DiffScopeAll)
		if err != nil {
			t.Fatalf("computeDiff: %v", err)
		}
		got := hunkText(findFile(t, view, "a.txt"))
		if !strings.Contains(got, "+uncommitted") {
			t.Errorf("all diff of a.txt = %q, want +uncommitted", got)
		}
		untracked := findFile(t, view, "u.txt")
		if untracked.Status != "untracked" {
			t.Errorf("u.txt status = %q, want untracked", untracked.Status)
		}
	})

	t.Run("no base branch names what it tried", func(t *testing.T) {
		work := t.TempDir()
		needGit(t)
		if out, err := exec.Command("git", "-c", "init.defaultBranch=trunk", "init", work).CombinedOutput(); err != nil {
			t.Skipf("git init failed: %v: %s", err, out)
		}
		gitTest(t, work, "commit", "--allow-empty", "-q", "-m", "initial")

		_, err := computeDiff(t.Context(), work, "", "", DiffScopeCommitted)
		if err == nil {
			t.Fatal("computeDiff found a base branch in a repository with only trunk")
		}
		for _, want := range []string{"upstream", "origin/HEAD", "main", "master"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to name %q", err, want)
			}
		}
	})
}

// TestComputeDiffLastTurn checks the last-turn scope: the latest
// checkpoint's before state against the files on disk now.
func TestComputeDiffLastTurn(t *testing.T) {
	work := t.TempDir()
	initDiffRepo(t, work)
	snaps := t.TempDir()
	id := "20261122-153000-a3f1"

	writeDiffFile(t, work, "ed.txt", "one\n")
	writeDiffFile(t, work, "del.txt", "bye\n")
	writeDiffFile(t, work, "skip.txt", "kept\n")

	cp := session.NewCheckpointer(snaps, id, work)
	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{
		filepath.Join(work, "ed.txt"),
		filepath.Join(work, "del.txt"),
		filepath.Join(work, "new.txt"),
	}); err != nil {
		t.Fatalf("SnapshotPaths: %v", err)
	}
	cp.EndTurn()

	// Add a skipped entry to the checkpoint: a file too large to snapshot.
	cpPath := filepath.Join(snaps, "sessions", id, "cp-1.json")
	data, err := os.ReadFile(cpPath)
	if err != nil {
		t.Fatalf("read the checkpoint: %v", err)
	}
	var checkpoint session.Checkpoint
	if err := json.Unmarshal(data, &checkpoint); err != nil {
		t.Fatalf("parse the checkpoint: %v", err)
	}
	checkpoint.Files = append(checkpoint.Files, session.SnapshotEntry{
		Path:    filepath.Join(work, "skip.txt"),
		Existed: true,
		Skipped: true,
	})
	data, err = json.MarshalIndent(checkpoint, "", "  ")
	if err != nil {
		t.Fatalf("encode the checkpoint: %v", err)
	}
	if err := os.WriteFile(cpPath, append(data, '\n'), 0o644); err != nil {
		t.Fatalf("write the checkpoint: %v", err)
	}

	// Now apply the changes the turn made.
	writeDiffFile(t, work, "ed.txt", "two\n")
	if err := os.Remove(filepath.Join(work, "del.txt")); err != nil {
		t.Fatalf("remove del.txt: %v", err)
	}
	writeDiffFile(t, work, "new.txt", "born\n")

	view, err := computeDiff(t.Context(), work, id, snaps, DiffScopeLastTurn)
	if err != nil {
		t.Fatalf("computeDiff: %v", err)
	}
	if view.NoCheckpoint {
		t.Fatal("the view says there is no checkpoint")
	}

	edited := findFile(t, view, "ed.txt")
	if edited.Status != "modified" {
		t.Errorf("ed.txt status = %q, want modified", edited.Status)
	}
	if got := hunkText(edited); !strings.Contains(got, "-one") || !strings.Contains(got, "+two") {
		t.Errorf("ed.txt hunks = %q, want -one +two", got)
	}

	deleted := findFile(t, view, "del.txt")
	if deleted.Status != "deleted" {
		t.Errorf("del.txt status = %q, want deleted", deleted.Status)
	}
	if got := hunkText(deleted); !strings.Contains(got, "-bye") {
		t.Errorf("del.txt hunks = %q, want -bye", got)
	}

	added := findFile(t, view, "new.txt")
	if added.Status != "added" {
		t.Errorf("new.txt status = %q, want added", added.Status)
	}
	if got := hunkText(added); !strings.Contains(got, "+born") {
		t.Errorf("new.txt hunks = %q, want +born", got)
	}

	skipped := findFile(t, view, "skip.txt")
	if !skipped.Truncated || !strings.Contains(skipped.Note, "snapshot skipped") {
		t.Errorf("skip.txt = truncated %v note %q, want a skipped-snapshot note", skipped.Truncated, skipped.Note)
	}

	t.Run("the latest checkpoint wins", func(t *testing.T) {
		cp.BeginTurn(2)
		if err := cp.SnapshotPaths([]string{filepath.Join(work, "ed.txt")}); err != nil {
			t.Fatalf("SnapshotPaths turn 2: %v", err)
		}
		cp.EndTurn()
		writeDiffFile(t, work, "ed.txt", "three\n")

		view, err := computeDiff(t.Context(), work, id, snaps, DiffScopeLastTurn)
		if err != nil {
			t.Fatalf("computeDiff: %v", err)
		}
		if len(view.Files) != 1 {
			t.Fatalf("files = %v, want only ed.txt", filePaths(view))
		}
		got := hunkText(findFile(t, view, "ed.txt"))
		if !strings.Contains(got, "-two") || !strings.Contains(got, "+three") {
			t.Errorf("latest-turn diff = %q, want -two +three", got)
		}
	})

	t.Run("no checkpoint is a marker, not an error", func(t *testing.T) {
		view, err := computeDiff(t.Context(), work, "20261122-160000-ffff", snaps, DiffScopeLastTurn)
		if err != nil {
			t.Fatalf("computeDiff: %v", err)
		}
		if !view.NoCheckpoint {
			t.Error("the view does not mark the missing checkpoint")
		}
		if len(view.Files) != 0 {
			t.Errorf("files = %v, want none", filePaths(view))
		}
	})
}

// TestDiffViewRenderText checks that the text rendering carries every
// marker an honest diff needs.
func TestDiffViewRenderText(t *testing.T) {
	view := &DiffView{
		Scope:        DiffScopeUncommitted,
		Truncated:    true,
		NoCheckpoint: false,
		Files: []FileDiff{
			{
				Path:   "a.txt",
				Status: "modified",
				Hunks: []Hunk{{
					Header: "@@ -1 +1 @@",
					Lines: []DiffLine{
						{Kind: '-', Text: "old"},
						{Kind: '\\', Text: "No newline at end of file"},
						{Kind: '+', Text: "new"},
					},
				}},
				Truncated:    true,
				LinesDropped: 7,
			},
			{Path: "img.png", Status: "modified", Binary: true},
			{Path: "big.dat", Status: "untracked", UntrackedTooLarge: true},
			{Path: "skip.txt", Status: "modified", Note: "snapshot skipped: file too large"},
		},
	}

	text := view.RenderText()
	for _, want := range []string{
		"diff --git a/a.txt b/a.txt",
		"@@ -1 +1 @@",
		"-old",
		"\\ No newline at end of file",
		"+new",
		"... (truncated: 7 more lines not shown)",
		"Binary files differ: img.png",
		"big.dat: not shown (untracked file larger than 256 KiB)",
		"skip.txt: snapshot skipped: file too large",
		"... (view truncated: not every change is shown)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("RenderText does not contain %q:\n%s", want, text)
		}
	}

	emptyLastTurn := &DiffView{Scope: DiffScopeLastTurn, NoCheckpoint: true}
	if got := emptyLastTurn.RenderText(); !strings.Contains(got, "no edit-tool changes recorded for the last turn (shell edits are not tracked)") {
		t.Errorf("last-turn marker missing:\n%s", got)
	}
	empty := &DiffView{Scope: DiffScopeUncommitted}
	if got := empty.RenderText(); !strings.Contains(got, "no changes in this scope") {
		t.Errorf("empty-scope marker missing:\n%s", got)
	}
}

// TestRunDiff checks the CLI entry: validation, the non-repository error,
// the text output and the last-turn marker without a session.
func TestRunDiff(t *testing.T) {
	t.Run("unknown scope is a usage error", func(t *testing.T) {
		home, work := appTestEnv(t)
		_ = home
		var out bytes.Buffer
		_, err := RunDiff(&out, work, "sideways")
		if err == nil || !errors.Is(err, ErrDiffUsage) {
			t.Errorf("RunDiff(unknown) = %v, want a usage error", err)
		}
	})

	t.Run("not a repository is an error", func(t *testing.T) {
		_, work := appTestEnv(t)
		needGit(t)
		var out bytes.Buffer
		_, err := RunDiff(&out, work, "uncommitted")
		if err == nil || !strings.Contains(err.Error(), "not a git repository") {
			t.Errorf("RunDiff(non-git) = %v, want a not-a-git-repository error", err)
		}
	})

	t.Run("prints the diff of the working tree", func(t *testing.T) {
		needGit(t)
		_, work := appTestEnv(t)
		initDiffRepo(t, work)
		writeDiffFile(t, work, "u.txt", "hello\n")

		var out bytes.Buffer
		if _, err := RunDiff(&out, work, "uncommitted"); err != nil {
			t.Fatalf("RunDiff: %v", err)
		}
		text := out.String()
		for _, want := range []string{"diff --git a/u.txt b/u.txt", "+hello"} {
			if !strings.Contains(text, want) {
				t.Errorf("diff output does not contain %q:\n%s", want, text)
			}
		}
	})

	t.Run("last turn without a session says so", func(t *testing.T) {
		needGit(t)
		_, work := appTestEnv(t)
		initDiffRepo(t, work)

		var out bytes.Buffer
		if _, err := RunDiff(&out, work, "last-turn"); err != nil {
			t.Fatalf("RunDiff: %v", err)
		}
		if !strings.Contains(out.String(), "no edit-tool changes recorded for the last turn") {
			t.Errorf("last-turn output = %q, want the no-checkpoint marker", out.String())
		}
	})
}

// TestSessionDiffUsesItsWorkDirAndCheckpoints checks the session wiring:
// the uncommitted scope runs in the session's working directory and the
// last-turn scope reads the session's own checkpoints.
func TestSessionDiffUsesItsWorkDirAndCheckpoints(t *testing.T) {
	needGit(t)
	home, work := appTestEnv(t)
	_ = home
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)
	initDiffRepo(t, work)

	writeDiffFile(t, work, "u.txt", "untracked\n")
	srv := twoTurnServer(t)
	sess := buildRewindSession(t, work, srv)

	view, err := sess.Diff(DiffScopeUncommitted)
	if err != nil {
		t.Fatalf("Diff(uncommitted): %v", err)
	}
	if view.NotGit {
		t.Fatal("the session working directory was taken for a non-repository")
	}
	untracked := findFile(t, view, "u.txt")
	if untracked.Status != "untracked" {
		t.Errorf("u.txt status = %q, want untracked", untracked.Status)
	}

	// The first turn writes a.txt through write_file: the checkpoint
	// records it as absent before the turn.
	runTurn(t, sess, "make a.txt")
	lastTurn, err := sess.Diff(DiffScopeLastTurn)
	if err != nil {
		t.Fatalf("Diff(last-turn): %v", err)
	}
	if lastTurn.NoCheckpoint {
		t.Fatal("the last-turn diff found no checkpoint after a write_file turn")
	}
	added := findFile(t, lastTurn, "a.txt")
	if added.Status != "added" {
		t.Errorf("a.txt status = %q, want added", added.Status)
	}
	if got := hunkText(added); !strings.Contains(got, "+one") {
		t.Errorf("a.txt hunks = %q, want +one", got)
	}

	// The session's snapshot directory is the one under the test home.
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.SnapshotsDir(), "sessions", sess.SessionID)); err != nil {
		t.Errorf("the session checkpoints are not under the snapshots directory: %v", err)
	}
}
