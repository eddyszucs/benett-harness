package tools

// Head+tail capture for foreground shell output.
//
// The model gets the first bytes and the last bytes of the output —
// the tail is where stack traces and errors live — plus a marker
// naming the dropped middle. The full output is spilled to a temp
// file whose path the marker carries, so nothing is lost that a
// follow-up read cannot recover; the file is removed when the shell
// tool closes (or at once when nothing was truncated).

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/limit"
)

const (
	// shellHeadBytes is how much of the start of the output the model
	// sees when the output was truncated.
	shellHeadBytes = 32 * 1024

	// shellTailReserve leaves room in the tail budget for the
	// truncation marker and the exit status line.
	shellTailReserve = 512

	// maxShellSpillBytes caps the spilled temp file: a command that
	// writes without bound until its timeout must not fill the disk.
	maxShellSpillBytes = 16 * 1024 * 1024
)

// shellCapture is the bounded writer behind one foreground shell
// run. It keeps the head and a ring of the tail, counts every byte,
// and mirrors the stream to the spill file.
type shellCapture struct {
	mu sync.Mutex

	head     []byte
	tail     []byte // ring buffer, capacity shellTailBytes()
	tailPos  int    // next write position in the ring
	tailFill int    // bytes currently held in the ring
	total    int64

	spill     *os.File
	spillPath string
	spilled   int64
}

// shellTailBytes is the tail budget: the rest of maxShellOutput
// after the head and the marker reserve.
func shellTailBytes() int {
	return maxShellOutput - shellHeadBytes - shellTailReserve
}

// newShellCapture returns a capture with its spill file created. A
// spill file that cannot be created leaves the capture still bounded
// in memory; the marker then simply has no path to offer.
func newShellCapture() *shellCapture {
	c := &shellCapture{tail: make([]byte, shellTailBytes())}
	if f, err := os.CreateTemp("", "benett-shell-*.log"); err == nil {
		c.spill = f
		c.spillPath = f.Name()
	}
	return c
}

// Write implements io.Writer. It always reports the whole chunk
// written so the child is never stopped by a full buffer.
func (c *shellCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.total += int64(len(p))

	if len(c.head) < shellHeadBytes {
		take := min(len(p), shellHeadBytes-len(c.head))
		c.head = append(c.head, p[:take]...)
	}
	for _, b := range p {
		c.tail[c.tailPos] = b
		c.tailPos = (c.tailPos + 1) % len(c.tail)
		if c.tailFill < len(c.tail) {
			c.tailFill++
		}
	}
	if c.spill != nil && c.spilled < maxShellSpillBytes {
		n := min(int64(len(p)), maxShellSpillBytes-c.spilled)
		if _, err := c.spill.Write(p[:n]); err == nil {
			c.spilled += n
		} else {
			_ = c.spill.Close()
			c.spill = nil
			if c.spillPath != "" {
				_ = os.Remove(c.spillPath)
			}
			c.spillPath = ""
		}
	}
	return len(p), nil
}

// tailBytes returns the ring content in stream order.
func (c *shellCapture) tailBytes() []byte {
	if c.tailFill < len(c.tail) {
		return append([]byte{}, c.tail[:c.tailFill]...)
	}
	out := make([]byte, 0, len(c.tail))
	out = append(out, c.tail[c.tailPos:]...)
	out = append(out, c.tail[:c.tailPos]...)
	return out
}

// truncated reports whether the middle of the stream was dropped.
func (c *shellCapture) truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.droppedLocked() > 0
}

// droppedLocked counts the bytes between the kept head and tail.
// The tail ring starts at total-tailFill in the stream; when the
// head reaches past that start the two overlap and nothing between
// them was lost.
func (c *shellCapture) droppedLocked() int64 {
	tailStart := c.total - int64(c.tailFill)
	if tailStart <= int64(len(c.head)) {
		return 0
	}
	return tailStart - int64(len(c.head))
}

// fullLocked reconstructs the whole stream when nothing was dropped:
// the head plus the part of the tail that follows it.
func (c *shellCapture) fullLocked() []byte {
	out := append([]byte{}, c.head...)
	tailStart := c.total - int64(c.tailFill)
	if tailStart <= int64(len(c.head)) {
		tail := c.tailBytes()
		out = append(out, tail[int64(len(c.head))-tailStart:]...)
	}
	return out
}

// result renders the captured output with its exit status, in the
// shape shellResult produced, plus the spill path when truncated.
func (c *shellCapture) result(err error) string {
	c.mu.Lock()
	head := append([]byte{}, c.head...)
	tail := c.tailBytes()
	total := c.total
	dropped := c.droppedLocked()
	full := c.fullLocked()
	spillPath := c.spillPath
	spilled := c.spilled
	c.mu.Unlock()

	status := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			status = exitErr.ExitCode()
		} else {
			status = -1
		}
	}

	var b strings.Builder
	if dropped == 0 {
		b.WriteString(limit.Prefix(string(full), maxShellOutput))
	} else {
		b.WriteString(limit.Prefix(string(head), shellHeadBytes))
		if !strings.HasSuffix(b.String(), "\n") && b.Len() > 0 {
			b.WriteByte('\n')
		}
		if spillPath != "" && spilled >= total {
			fmt.Fprintf(&b, "%s [truncated: dropped %d bytes in the middle; full output (%d bytes) at %s]\n",
				ellipsis, dropped, spilled, spillPath)
		} else if spillPath != "" {
			// The spill itself is capped: say so instead of
			// calling a partial file the full output.
			fmt.Fprintf(&b, "%s [truncated: dropped %d bytes in the middle; first %d of %d output bytes at %s]\n",
				ellipsis, dropped, spilled, total, spillPath)
		} else {
			fmt.Fprintf(&b, "%s [truncated: dropped %d bytes in the middle]\n", ellipsis, dropped)
		}
		b.WriteString(limit.Suffix(string(tail), shellTailBytes()))
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "exit status %d", status)
	return b.String()
}

// discard closes the spill file and removes it: the run's output is
// gone (canceled, timed out, or never truncated).
func (c *shellCapture) discard() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.spill != nil {
		_ = c.spill.Close()
		c.spill = nil
	}
	if c.spillPath != "" {
		_ = os.Remove(c.spillPath)
		c.spillPath = ""
	}
}

// keep closes the spill file but leaves it on disk for the model to
// read, returning its path for the shell tool to register for
// cleanup at session end (empty when no spill file survives).
func (c *shellCapture) keep() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.spill != nil {
		_ = c.spill.Close()
		c.spill = nil
	}
	return c.spillPath
}
