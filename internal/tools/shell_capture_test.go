package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestShellKeepsHeadAndTail checks the truncated foreground result:
// the start and the end of the output survive (the end is where the
// error lines are), the dropped middle is counted, and the full
// output is spilled to the temp file the marker names.
func TestShellKeepsHeadAndTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.txt")
	var content strings.Builder
	content.WriteString("HEAD-MARKER\n")
	for i := 0; i < 4000; i++ {
		content.WriteString("middle filler line\n")
	}
	content.WriteString("TAIL-MARKER\n")
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	shell := NewShell(30 * time.Second)
	out, err := shell.Run(context.Background(), map[string]any{
		"command": catFileCommand(path),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "HEAD-MARKER") {
		t.Errorf("the head of the output is missing: %.80q...", out)
	}
	if !strings.Contains(out, "TAIL-MARKER") {
		t.Errorf("the tail of the output is missing: ...%q", out[max(0, len(out)-120):])
	}
	if !strings.Contains(out, "[truncated: dropped ") {
		t.Fatalf("the output does not announce the dropped middle: %.200q", out)
	}
	if len(out) > maxShellOutput+512 {
		t.Errorf("the output holds %d bytes, want at most the cap plus the marker", len(out))
	}

	// The marker names the spill file, and Close removes it.
	spillPath := spillPathOf(t, out)
	data, err := os.ReadFile(spillPath)
	if err != nil {
		t.Fatalf("read the spill file: %v", err)
	}
	if string(data) != content.String() {
		t.Errorf("the spill file holds %d bytes, want the full %d", len(data), len(content.String()))
	}
	if err := shell.Close(); err != nil {
		t.Fatalf("close shell: %v", err)
	}
	if _, err := os.Stat(spillPath); !os.IsNotExist(err) {
		t.Errorf("the spill file survived Close (stat err=%v)", err)
	}
}

// spillPathOf extracts the temp path out of a truncation marker.
func spillPathOf(t *testing.T, out string) string {
	t.Helper()
	i := strings.Index(out, "full output (")
	if i < 0 {
		t.Fatalf("no spill path in the output: %.300q", out)
	}
	rest := out[i:]
	open := strings.Index(rest, "at ")
	closeBracket := strings.Index(rest, "]")
	if open < 0 || closeBracket < 0 || closeBracket <= open {
		t.Fatalf("malformed spill marker: %q", rest)
	}
	return rest[open+3 : closeBracket]
}

// TestShellCaptureAtTheExactBoundary checks the stream that exactly
// fills head+tail: nothing is dropped, so the whole stream comes
// back with no truncation marker (the boundary the ring arithmetic
// must not lose).
func TestShellCaptureAtTheExactBoundary(t *testing.T) {
	c := newShellCapture()
	defer c.discard()
	whole := strings.Repeat("a", shellHeadBytes) + strings.Repeat("b", shellTailBytes())
	if _, err := c.Write([]byte(whole)); err != nil {
		t.Fatalf("write: %v", err)
	}
	out := c.result(nil)
	if !strings.Contains(out, whole) {
		t.Errorf("the exact-boundary stream was not returned whole (%d bytes)", len(out))
	}
	if strings.Contains(out, "[truncated") {
		t.Errorf("an exact-boundary stream was announced as truncated")
	}

	// One byte past the boundary drops exactly that byte's worth.
	c2 := newShellCapture()
	defer c2.discard()
	over := whole + "z"
	if _, err := c2.Write([]byte(over)); err != nil {
		t.Fatalf("write: %v", err)
	}
	out2 := c2.result(nil)
	if !strings.Contains(out2, "[truncated: dropped 1 bytes in the middle") {
		t.Errorf("one byte over the boundary dropped the wrong amount: %.200q", out2)
	}
	if !strings.HasSuffix(strings.TrimSuffix(out2, "exit status 0"), "z\n") && !strings.Contains(out2, "z\nexit status 0") {
		t.Errorf("the tail byte past the boundary is missing: ...%q", out2[max(0, len(out2)-60):])
	}
}

// TestShellCaptureKeepsTheWholeStreamUnderTheCap checks that output
// which fits the budget is returned whole, not just its head.
func TestShellCaptureKeepsTheWholeStreamUnderTheCap(t *testing.T) {
	c := newShellCapture()
	defer c.discard()
	whole := strings.Repeat("0123456789", 5000) // 50_000 bytes: past the head, under the cap
	if _, err := c.Write([]byte(whole)); err != nil {
		t.Fatalf("write: %v", err)
	}
	out := c.result(nil)
	if !strings.Contains(out, whole) {
		t.Errorf("the result does not carry the whole stream (%d bytes)", len(out))
	}
	if strings.Contains(out, "[truncated") {
		t.Errorf("an under-cap stream was announced as truncated: %q", out[max(0, len(out)-80):])
	}
}
