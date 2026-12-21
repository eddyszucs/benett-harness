package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteFileSnapshotHook checks that write_file runs the snapshot hook
// with the absolute target path before the file changes, and that a failing
// hook leaves the file untouched.
func TestWriteFileSnapshotHook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("before"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	t.Run("hook sees the original and receives the absolute path", func(t *testing.T) {
		var got []string
		var seen string
		hook := func(paths []string) error {
			got = append(got, paths...)
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			seen = string(data)
			return nil
		}
		tool := NewWriteFile(WithWorkDir(dir), WithSnapshotHook(hook))
		if _, err := tool.Run(context.Background(), map[string]any{"path": "a.txt", "content": "after"}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(got) != 1 || got[0] != path {
			t.Errorf("hook paths = %v, want [%s]", got, path)
		}
		if seen != "before" {
			t.Errorf("the hook saw %q, want the content before the write", seen)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "after" {
			t.Errorf("a.txt = %q, want after (err %v)", data, err)
		}
	})

	t.Run("a failing hook stops the write", func(t *testing.T) {
		if err := os.WriteFile(path, []byte("before"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		hook := func([]string) error { return errors.New("disk is full") }
		tool := NewWriteFile(WithWorkDir(dir), WithSnapshotHook(hook))
		_, err := tool.Run(context.Background(), map[string]any{"path": "a.txt", "content": "after"})
		if err == nil {
			t.Fatal("Run returned no error although the hook failed")
		}
		if !strings.Contains(err.Error(), "snapshot") || !strings.Contains(err.Error(), "disk is full") {
			t.Errorf("error = %q, want the hook failure wrapped", err)
		}
		data, _ := os.ReadFile(path)
		if string(data) != "before" {
			t.Errorf("a.txt = %q, want it unchanged", data)
		}
	})

	t.Run("no hook is a no-op", func(t *testing.T) {
		tool := NewWriteFile(WithWorkDir(dir))
		if _, err := tool.Run(context.Background(), map[string]any{"path": "a.txt", "content": "free"}); err != nil {
			t.Fatalf("Run without a hook: %v", err)
		}
		data, _ := os.ReadFile(path)
		if string(data) != "free" {
			t.Errorf("a.txt = %q, want free", data)
		}
	})
}

// TestEditFileSnapshotHook checks that edit_file runs the hook before the
// replacement is written.
func TestEditFileSnapshotHook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("hello world"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	var got []string
	hook := func(paths []string) error {
		got = append(got, paths...)
		return nil
	}
	tool := NewEditFile(WithWorkDir(dir), WithSnapshotHook(hook))
	if _, err := tool.Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "world", "new_string": "there",
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 1 || got[0] != path {
		t.Errorf("hook paths = %v, want [%s]", got, path)
	}

	// A failing hook leaves the file as it was.
	if err := os.WriteFile(path, []byte("hello world"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	failing := NewEditFile(WithWorkDir(dir), WithSnapshotHook(func([]string) error {
		return errors.New("no snapshot")
	}))
	if _, err := failing.Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "world", "new_string": "there",
	}); err == nil {
		t.Fatal("Run returned no error although the hook failed")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "hello world" {
		t.Errorf("a.txt = %q, want it unchanged", data)
	}
}

// TestApplyPatchSnapshotHook checks that apply_patch runs the hook once with
// every target before any of them changes.
func TestApplyPatchSnapshotHook(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(existing, []byte("line one\nline two\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	added := filepath.Join(dir, "b.txt")
	patch := "*** Begin Patch\n" +
		"*** Update File: a.txt\n" +
		"@@\n" +
		"-line two\n" +
		"+line two changed\n" +
		"*** Add File: b.txt\n" +
		"+new file\n" +
		"*** End Patch\n"

	t.Run("every target is handed to the hook", func(t *testing.T) {
		var got []string
		hook := func(paths []string) error {
			got = append(got, paths...)
			// Nothing has changed yet.
			if data, err := os.ReadFile(existing); err != nil || !strings.Contains(string(data), "line two\n") {
				return errors.New("the mutation ran before the hook")
			}
			if _, err := os.Stat(added); !os.IsNotExist(err) {
				return errors.New("the added file exists before the hook")
			}
			return nil
		}
		tool := NewApplyPatch(WithWorkDir(dir), WithSnapshotHook(hook))
		if _, err := tool.Run(context.Background(), map[string]any{"patch": patch}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("hook paths = %v, want two targets", got)
		}
		if !containsString(got, existing) || !containsString(got, added) {
			t.Errorf("hook paths = %v, want %s and %s", got, existing, added)
		}
	})

	t.Run("a failing hook leaves every file untouched", func(t *testing.T) {
		if err := os.WriteFile(existing, []byte("line one\nline two\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		_ = os.Remove(added)
		tool := NewApplyPatch(WithWorkDir(dir), WithSnapshotHook(func([]string) error {
			return errors.New("stop")
		}))
		if _, err := tool.Run(context.Background(), map[string]any{"patch": patch}); err == nil {
			t.Fatal("Run returned no error although the hook failed")
		}
		data, _ := os.ReadFile(existing)
		if string(data) != "line one\nline two\n" {
			t.Errorf("a.txt = %q, want it unchanged", data)
		}
		if _, err := os.Stat(added); !os.IsNotExist(err) {
			t.Errorf("b.txt exists although the hook failed: %v", err)
		}
	})
}

// containsString reports whether values holds want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
