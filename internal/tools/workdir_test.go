package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// chdir moves the process into a directory for the test and restores the
// previous one when the test ends.
func chdir(t *testing.T, dir string) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Errorf("restore the working directory: %v", err)
		}
	})
}

// TestShellRunsInTheWorkDirOfItsSession pins the shell command to the
// working directory of the session it was built for, not to the directory
// the process happens to run in.
func TestShellRunsInTheWorkDirOfItsSession(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	chdir(t, dirA)

	shell := NewShell(10*time.Second, WithWorkDir(dirB))
	out, err := shell.Run(context.Background(), map[string]any{"command": "echo hi > marker.txt"})
	if err != nil {
		t.Fatalf("shell: %v", err)
	}
	if !strings.Contains(out, "exit status 0") {
		t.Fatalf("shell output = %q, want a successful exit", out)
	}
	if _, err := os.Stat(filepath.Join(dirB, "marker.txt")); err != nil {
		t.Errorf("the file did not land in the session directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirA, "marker.txt")); !os.IsNotExist(err) {
		t.Errorf("the file landed in the process directory (err = %v)", err)
	}

	t.Run("background", func(t *testing.T) {
		bg := NewShell(10*time.Second, WithWorkDir(dirB))
		defer func() { _ = bg.Close() }()
		if _, err := bg.Run(context.Background(), map[string]any{
			"command":    "echo hi > bgmarker.txt",
			"background": true,
		}); err != nil {
			t.Fatalf("background shell: %v", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(dirB, "bgmarker.txt")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the background command did not write in the session directory")
			}
			time.Sleep(20 * time.Millisecond)
		}
		if _, err := os.Stat(filepath.Join(dirA, "bgmarker.txt")); !os.IsNotExist(err) {
			t.Errorf("the background command wrote in the process directory (err = %v)", err)
		}
	})
}

// TestFileToolsResolveAgainstTheirWorkDir pins every file tool to the
// working directory it was built with, so a background session never reads
// or writes the tree of another session.
func TestFileToolsResolveAgainstTheirWorkDir(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write(dirA, "note.txt", "ALPHA_ONLY\n")
	write(dirB, "note.txt", "BETA_ONLY\n")
	write(dirA, "onlyA.txt", "only A\n")
	write(dirB, "onlyB.txt", "only B\n")
	chdir(t, dirA)

	ctx := context.Background()

	t.Run("read_file", func(t *testing.T) {
		out, err := NewReadFile(WithWorkDir(dirB)).Run(ctx, map[string]any{"path": "note.txt"})
		if err != nil {
			t.Fatalf("read_file: %v", err)
		}
		if !strings.Contains(out, "BETA_ONLY") || strings.Contains(out, "ALPHA_ONLY") {
			t.Errorf("read_file read %q, want the file of its workdir", out)
		}
	})

	t.Run("read_files", func(t *testing.T) {
		out, err := NewReadFiles(WithWorkDir(dirB)).Run(ctx, map[string]any{"paths": []string{"note.txt"}})
		if err != nil {
			t.Fatalf("read_files: %v", err)
		}
		if !strings.Contains(out, "BETA_ONLY") || strings.Contains(out, "ALPHA_ONLY") {
			t.Errorf("read_files read %q, want the file of its workdir", out)
		}
	})

	t.Run("ls", func(t *testing.T) {
		out, err := NewLs(WithWorkDir(dirB)).Run(ctx, map[string]any{})
		if err != nil {
			t.Fatalf("ls: %v", err)
		}
		if !strings.Contains(out, "onlyB.txt") || strings.Contains(out, "onlyA.txt") {
			t.Errorf("ls listed %q, want the directory of its workdir", out)
		}
	})

	t.Run("glob", func(t *testing.T) {
		out, err := NewGlob(WithWorkDir(dirB)).Run(ctx, map[string]any{"pattern": "**/*.txt"})
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if !strings.Contains(out, "onlyB.txt") || strings.Contains(out, "onlyA.txt") {
			t.Errorf("glob found %q, want the files of its workdir", out)
		}
	})

	t.Run("grep", func(t *testing.T) {
		out, err := NewGrep(WithWorkDir(dirB)).Run(ctx, map[string]any{
			"pattern":     "BETA_ONLY",
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if !strings.Contains(out, "BETA_ONLY") || strings.Contains(out, "ALPHA_ONLY") {
			t.Errorf("grep found %q, want the file of its workdir", out)
		}
	})

	t.Run("write_file", func(t *testing.T) {
		if _, err := NewWriteFile(WithWorkDir(dirB)).Run(ctx, map[string]any{
			"path":    "written.txt",
			"content": "written in B",
		}); err != nil {
			t.Fatalf("write_file: %v", err)
		}
		if got := read(filepath.Join(dirB, "written.txt")); got != "written in B" {
			t.Errorf("dirB/written.txt = %q", got)
		}
		if _, err := os.Stat(filepath.Join(dirA, "written.txt")); !os.IsNotExist(err) {
			t.Errorf("the write landed in the process directory (err = %v)", err)
		}
	})

	t.Run("edit_file", func(t *testing.T) {
		if _, err := NewEditFile(WithWorkDir(dirB)).Run(ctx, map[string]any{
			"path":       "note.txt",
			"old_string": "BETA_ONLY",
			"new_string": "CHANGED",
		}); err != nil {
			t.Fatalf("edit_file: %v", err)
		}
		if got := read(filepath.Join(dirB, "note.txt")); !strings.Contains(got, "CHANGED") {
			t.Errorf("dirB/note.txt = %q, want the edit", got)
		}
		if got := read(filepath.Join(dirA, "note.txt")); got != "ALPHA_ONLY\n" {
			t.Errorf("dirA/note.txt = %q, want it untouched", got)
		}
	})

	t.Run("apply_patch", func(t *testing.T) {
		patch := "*** Begin Patch\n*** Add File: patched.txt\n+from the patch\n*** End Patch\n"
		if _, err := NewApplyPatch(WithWorkDir(dirB)).Run(ctx, map[string]any{"patch": patch}); err != nil {
			t.Fatalf("apply_patch: %v", err)
		}
		if got := read(filepath.Join(dirB, "patched.txt")); !strings.Contains(got, "from the patch") {
			t.Errorf("dirB/patched.txt = %q, want the patched file", got)
		}
		if _, err := os.Stat(filepath.Join(dirA, "patched.txt")); !os.IsNotExist(err) {
			t.Errorf("the patch landed in the process directory (err = %v)", err)
		}
	})
}
