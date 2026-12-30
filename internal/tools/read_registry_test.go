package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// guardedTools builds the filesystem tools of one session with a shared
// read registry and returns the tools and the registry.
func guardedTools(t *testing.T, dir string) (*ReadFile, *ReadFiles, *WriteFile, *EditFile, *ApplyPatch, *ReadRegistry) {
	t.Helper()
	resolver, err := workspace.New(dir, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	reads := NewReadRegistry()
	readOptions := []Option{WithResolver(resolver), WithWorkDir(resolver.Root()), WithReads(reads)}
	writeOptions := []Option{WithResolver(resolver), WithWorkDir(resolver.Root()), WithReads(reads)}
	return NewReadFile(readOptions...),
		NewReadFiles(readOptions...),
		NewWriteFile(writeOptions...),
		NewEditFile(writeOptions...),
		NewApplyPatch(writeOptions...),
		reads
}

// longTempDir creates a temporary directory with a long name, so a platform
// whose TEMP root uses an 8.3 short name still exercises the canonical key.
func longTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "benett-task14-long-name-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestReadRegistryNilOffLeavesDirectToolsUnchanged(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "old\n")

	if _, err := NewWriteFile(WithWorkDir(dir)).Run(context.Background(), map[string]any{
		"path": "a.txt", "content": "new\n",
	}); err != nil {
		t.Fatalf("write_file with no registry: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "new\n" {
		t.Fatalf("a.txt = %q, want new content", got)
	}

	if _, err := NewEditFile(WithWorkDir(dir)).Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "new", "new_string": "edited",
	}); err != nil {
		t.Fatalf("edit_file with no registry: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "edited\n" {
		t.Fatalf("a.txt = %q, want edited content", got)
	}
}

func TestReadRegistryRunDefenseRefusesUnreadExistingTargets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, "hello\n")
	_, _, writer, editor, patcher, _ := guardedTools(t, dir)

	if _, err := writer.Run(context.Background(), map[string]any{"path": "a.txt", "content": "x"}); err == nil ||
		!strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("write_file direct unread error = %v, want read this file first", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "hello", "new_string": "bye",
	}); err == nil || !strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("edit_file direct unread error = %v, want read this file first", err)
	}
	patch := "*** Begin Patch\n*** Delete File: " + path + "\n*** End Patch\n"
	if _, err := patcher.Run(context.Background(), map[string]any{"patch": patch}); err == nil ||
		!strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("apply_patch direct unread error = %v, want read this file first", err)
	}
	if got := readFile(t, path); got != "hello\n" {
		t.Fatalf("a.txt = %q, want the file unchanged", got)
	}
}

func TestReadRegistryCRLFReadThenEditAllowed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, "hello\r\nworld\r\n")
	reader, _, _, editor, _, _ := guardedTools(t, dir)

	if _, err := reader.Run(context.Background(), map[string]any{"path": "a.txt"}); err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "hello", "new_string": "hi",
	}); err != nil {
		t.Fatalf("edit_file after read: %v", err)
	}
	if got := readFile(t, path); got != "hi\r\nworld\r\n" {
		t.Fatalf("a.txt = %q, want the CRLF file edited in place", got)
	}
}

func TestReadRegistryRelativeReadThenAbsoluteEditAllowed(t *testing.T) {
	dir := longTempDir(t)
	writeFile(t, filepath.Join(dir, "a.txt"), "hello\n")
	reader, _, _, editor, _, _ := guardedTools(t, dir)

	if _, err := reader.Run(context.Background(), map[string]any{"path": "a.txt"}); err != nil {
		t.Fatalf("read_file relative: %v", err)
	}
	abs := filepath.Join(dir, "a.txt")
	if runtime.GOOS == "windows" {
		// A different case and the original (possibly short) temp spelling
		// must canonicalize to the same key as the relative read.
		abs = strings.ToUpper(abs)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": abs, "old_string": "hello", "new_string": "bye",
	}); err != nil {
		t.Fatalf("edit_file absolute after relative read: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "bye\n" {
		t.Fatalf("a.txt = %q, want the edit applied", got)
	}
}

func TestReadRegistryChangedContentWithSameSizeAndModTimeIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, "hello\n")
	reader, _, _, editor, _, _ := guardedTools(t, dir)

	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}
	if _, err := reader.Run(context.Background(), map[string]any{"path": "a.txt"}); err != nil {
		t.Fatalf("read_file: %v", err)
	}

	// Same length, same modification time: only the bytes differ, so a
	// check that trusted the stat would miss the change.
	writeFile(t, path, "HELLO\n")
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Skipf("could not preserve size and modtime on this filesystem (size %d->%d, mtime %v->%v)",
			before.Size(), after.Size(), before.ModTime(), after.ModTime())
	}

	_, err = editor.Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "HELLO", "new_string": "bye",
	})
	if err == nil || !strings.Contains(err.Error(), "changed since your last read") {
		t.Fatalf("edit_file after same-size same-modtime change = %v, want the changed-since refusal", err)
	}
	if got := readFile(t, path); got != "HELLO\n" {
		t.Fatalf("a.txt = %q, want the external content unchanged", got)
	}
}

func TestReadRegistryApplyPatchRefusesWholePatchWithOneUnreadTarget(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "a\n")
	writeFile(t, filepath.Join(dir, "b.txt"), "b\n")
	reader, _, _, _, patcher, _ := guardedTools(t, dir)

	if _, err := reader.Run(context.Background(), map[string]any{"path": "a.txt"}); err != nil {
		t.Fatalf("read_file a.txt: %v", err)
	}

	patch := "*** Begin Patch\n" +
		"*** Update File: a.txt\n" +
		"@@\n" +
		"-a\n" +
		"+a2\n" +
		"*** Delete File: b.txt\n" +
		"*** End Patch\n"
	_, err := patcher.Run(context.Background(), map[string]any{"patch": patch})
	if err == nil {
		t.Fatal("apply_patch succeeded with an unread delete target")
	}
	if !strings.Contains(err.Error(), "b.txt") || !strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("error = %q, want it to name b.txt and the read-before-write refusal", err)
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "a\n" {
		t.Fatalf("a.txt = %q, want nothing written when the patch is refused", got)
	}
	if got := readFile(t, filepath.Join(dir, "b.txt")); got != "b\n" {
		t.Fatalf("b.txt = %q, want nothing written when the patch is refused", got)
	}

	if _, err := reader.Run(context.Background(), map[string]any{"path": "b.txt"}); err != nil {
		t.Fatalf("read_file b.txt: %v", err)
	}
	if _, err := patcher.Run(context.Background(), map[string]any{"patch": patch}); err != nil {
		t.Fatalf("apply_patch after reading both targets: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "a2\n" {
		t.Fatalf("a.txt = %q, want a2", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("b.txt still exists after the delete: %v", err)
	}
}

func TestReadRegistryApplyPatchAddAndRefresh(t *testing.T) {
	dir := t.TempDir()
	_, _, _, editor, patcher, _ := guardedTools(t, dir)

	add := "*** Begin Patch\n*** Add File: new.txt\n+hello\n*** End Patch\n"
	if _, err := patcher.Run(context.Background(), map[string]any{"patch": add}); err != nil {
		t.Fatalf("apply_patch add without prior read: %v", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": "new.txt", "old_string": "hello", "new_string": "bye",
	}); err != nil {
		t.Fatalf("edit_file after apply_patch add: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "new.txt")); got != "bye\n" {
		t.Fatalf("new.txt = %q, want bye", got)
	}
}

func TestReadRegistryDeleteForgetsEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "b.txt")
	writeFile(t, path, "b\n")
	reader, _, _, editor, patcher, _ := guardedTools(t, dir)

	if _, err := reader.Run(context.Background(), map[string]any{"path": "b.txt"}); err != nil {
		t.Fatalf("read_file b.txt: %v", err)
	}
	patch := "*** Begin Patch\n*** Delete File: b.txt\n*** End Patch\n"
	if _, err := patcher.Run(context.Background(), map[string]any{"patch": patch}); err != nil {
		t.Fatalf("apply_patch delete: %v", err)
	}
	writeFile(t, path, "b\n")
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": "b.txt", "old_string": "b", "new_string": "c",
	}); err == nil || !strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("edit_file after delete-and-recreate = %v, want read this file first", err)
	}
}

// cancelOnNthErr is a context whose Err reports cancellation from
// the Nth call on, so a test can cancel between the iterations of a
// tool loop. The counter is atomic because a parallel tool (read_files)
// calls Err from its worker goroutines.
type cancelOnNthErr struct {
	context.Context
	cancelAt int
	calls    atomic.Int32
}

func (c *cancelOnNthErr) Err() error {
	n := c.calls.Add(1)
	if c.cancelAt > 0 && int(n) >= c.cancelAt {
		return context.Canceled
	}
	return nil
}

func TestReadRegistryCleansReadSpellings(t *testing.T) {
	sep := string(filepath.Separator)
	cases := []struct {
		name     string
		filePath string
		readPath string
		editPath string
	}{
		{"dot prefix", "a.txt", "." + sep + "a.txt", "a.txt"},
		{"inner dot", filepath.Join("sub", "a.txt"), "sub" + sep + "." + sep + "a.txt", filepath.Join("sub", "a.txt")},
		{"double separator", filepath.Join("a", "b.txt"), "a" + sep + sep + "b.txt", filepath.Join("a", "b.txt")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.filePath)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			writeFile(t, path, "hello\n")
			reader, _, _, editor, _, _ := guardedTools(t, dir)

			if _, err := reader.Run(context.Background(), map[string]any{"path": tc.readPath}); err != nil {
				t.Fatalf("read_file %q: %v", tc.readPath, err)
			}
			if _, err := editor.Run(context.Background(), map[string]any{
				"path": tc.editPath, "old_string": "hello", "new_string": "bye",
			}); err != nil {
				t.Fatalf("edit_file %q after read %q: %v", tc.editPath, tc.readPath, err)
			}
			if got := readFile(t, path); got != "bye\n" {
				t.Fatalf("file = %q, want the edit applied", got)
			}
		})
	}
}

func TestReadRegistryReadThroughSymlinkedDirAuthorizesRealEdit(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("cannot create a directory symlink: %v", err)
	}
	path := filepath.Join(realDir, "a.txt")
	writeFile(t, path, "hello\n")
	reader, _, _, editor, _, _ := guardedTools(t, dir)

	if _, err := reader.Run(context.Background(), map[string]any{"path": filepath.Join("link", "a.txt")}); err != nil {
		t.Fatalf("read_file through the symlinked directory: %v", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": filepath.Join("real", "a.txt"), "old_string": "hello", "new_string": "bye",
	}); err != nil {
		t.Fatalf("edit_file via the real path after a read through the link: %v", err)
	}
	if got := readFile(t, path); got != "bye\n" {
		t.Fatalf("a.txt = %q, want bye", got)
	}
}

func TestReadRegistryUnverifiableFileIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod does not make a file unreadable on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, "hello\n")
	reader, _, writer, editor, _, _ := guardedTools(t, dir)

	if _, err := reader.Run(context.Background(), map[string]any{"path": "a.txt"}); err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatalf("chmod 000: %v", err)
	}
	defer func() { _ = os.Chmod(path, 0o644) }()
	if data, err := os.ReadFile(path); err == nil {
		t.Skipf("the file is still readable after chmod 000 (privileged user?): %q", data)
	}

	err := editor.CheckReadBeforeWrite(map[string]any{
		"path": "a.txt", "old_string": "hello", "new_string": "bye",
	})
	if err == nil || !strings.Contains(err.Error(), "read this file first") || !strings.Contains(err.Error(), "could not be verified") {
		t.Fatalf("CheckReadBeforeWrite = %v, want the unverified refusal", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "hello", "new_string": "bye",
	}); err == nil || !strings.Contains(err.Error(), "could not be verified") {
		t.Fatalf("edit_file Run = %v, want the unverified refusal", err)
	}
	if _, err := writer.Run(context.Background(), map[string]any{"path": "a.txt", "content": "x"}); err == nil ||
		!strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("write_file Run = %v, want the unverified refusal", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("restore chmod: %v", err)
	}
	if got := readFile(t, path); got != "hello\n" {
		t.Fatalf("a.txt = %q, want it unchanged", got)
	}
}

func TestReadRegistryApplyPatchChecksRemainingTargetsAfterUnresolvableOp(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(dir, "b.txt"), "b\n")
	_, _, _, _, patcher, _ := guardedTools(t, dir)

	outsidePath := filepath.Join(outside, "outside.txt")
	patch := "*** Begin Patch\n" +
		"*** Update File: " + outsidePath + "\n" +
		"@@\n" +
		"-x\n" +
		"+y\n" +
		"*** Update File: b.txt\n" +
		"@@\n" +
		"-b\n" +
		"+b2\n" +
		"*** End Patch\n"
	err := patcher.CheckReadBeforeWrite(map[string]any{"patch": patch})
	if err == nil {
		t.Fatal("CheckReadBeforeWrite returned nil, want the unread b.txt refusal")
	}
	if !strings.Contains(err.Error(), "b.txt") || !strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("error = %q, want it to name b.txt and the read-before-write refusal", err)
	}
	if got := readFile(t, filepath.Join(dir, "b.txt")); got != "b\n" {
		t.Fatalf("b.txt = %q, want unchanged", got)
	}
}

func TestReadFilesCanceledCallRegistersNothing(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "hello\n")
	writeFile(t, filepath.Join(dir, "b.txt"), "b\n")
	_, reader, _, editor, _, _ := guardedTools(t, dir)

	ctx := &cancelOnNthErr{Context: context.Background(), cancelAt: 3}
	if _, err := reader.Run(ctx, map[string]any{"paths": []any{"a.txt", "b.txt"}}); err == nil {
		t.Fatal("read_files succeeded, want a context cancellation error")
	}
	err := editor.CheckReadBeforeWrite(map[string]any{
		"path": "a.txt", "old_string": "hello", "new_string": "bye",
	})
	if err == nil || !strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("CheckReadBeforeWrite after a canceled read_files = %v, want read this file first", err)
	}
}

func TestReadFilesPartialSuccessStillRegistersGoodSections(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "hello\n")
	_, reader, _, editor, _, _ := guardedTools(t, dir)

	out, err := reader.Run(context.Background(), map[string]any{"paths": []any{"missing.txt", "a.txt"}})
	if err != nil {
		t.Fatalf("read_files partial success: %v", err)
	}
	if !strings.Contains(out, "1 failed") {
		t.Fatalf("read_files output = %q, want one failed section", out)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": "a.txt", "old_string": "hello", "new_string": "bye",
	}); err != nil {
		t.Fatalf("edit_file after a partial read_files success: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "bye\n" {
		t.Fatalf("a.txt = %q, want bye", got)
	}
}
