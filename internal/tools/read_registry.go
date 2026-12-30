// The read registry: which files the session has read, and the raw-byte
// hash of each, so a write to an existing file the model never read is
// refused before it reaches the file.
//
// The registry is shared by the filesystem tools of one session: read_file
// and read_files record what they read, and write_file, edit_file and
// apply_patch check it before changing an existing file and refresh it after
// a successful write. It is guarded by a mutex because the read tools may
// run in one parallel batch.

package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// ReadRegistry holds the raw-byte hash of every file a session has read,
// keyed by the canonical key of the resolved path.
//
// The zero value is usable; a session usually builds one with
// NewReadRegistry and passes it to its tools with WithReads. A nil registry
// turns the read-before-write check off, which keeps tools built without
// options — the unit tests of the tools — behaving as before.
type ReadRegistry struct {
	// mu is an RWMutex because lookups dominate: every guarded
	// write re-hashes and compares against the recorded hash, often
	// from several tools of a concurrency-safe batch at once.
	mu     sync.RWMutex
	hashes map[string]string
}

// NewReadRegistry returns an empty read registry.
func NewReadRegistry() *ReadRegistry {
	return &ReadRegistry{hashes: make(map[string]string)}
}

// register records the raw-byte hash of the file at key.
func (r *ReadRegistry) register(key, hash string) {
	if r == nil || key == "" || hash == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hashes == nil {
		r.hashes = make(map[string]string)
	}
	r.hashes[key] = hash
}

// lookup returns the recorded hash of the file at key.
func (r *ReadRegistry) lookup(key string) (string, bool) {
	if r == nil || key == "" {
		return "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	hash, ok := r.hashes[key]
	return hash, ok
}

// forget drops the recorded hash of the file at key.
func (r *ReadRegistry) forget(key string) {
	if r == nil || key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.hashes, key)
}

// canonicalToolKey returns the registry key of a resolved path.
//
// With a workspace resolver the path is resolved first, so a read through a
// symlinked directory, a "." or a double separator keys the same file as the
// resolved target the write side gets from ResolveForWrite; aliases, short
// names and case then fold into one key. Without a resolver (a tool built
// directly in a test) it falls back to the cleaned absolute path.
func canonicalToolKey(resolver *workspace.Resolver, resolved string) string {
	if resolved == "" {
		return ""
	}
	if resolver != nil {
		if target, err := resolver.Resolve(resolved); err == nil && target != "" {
			resolved = target
		}
		return resolver.CanonicalKey(resolved)
	}
	if abs, err := filepath.Abs(resolved); err == nil {
		resolved = abs
	}
	return filepath.Clean(resolved)
}

// sha256Hex returns the lowercase hex sha256 of data.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// hashFileStream hashes the full raw content of path without holding it in
// memory. It is used for a file larger than the read cap.
func hashFileStream(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashCurrentFile returns the raw-byte hash of the file at path, streaming
// the content when the file is larger than the read cap.
func hashCurrentFile(path string, info os.FileInfo) (string, error) {
	if info.Size() > maxReadBytes {
		return hashFileStream(path)
	}
	data, truncated, err := readRawFile(path, maxReadBytes)
	if err != nil {
		return "", err
	}
	if truncated {
		return hashFileStream(path)
	}
	return sha256Hex(data), nil
}

// checkReadBeforeWrite is the read-before-write check both file-changing
// tools run before they write: an existing target must have been read in
// this session and must not have changed since. A malformed call is left
// for Run to report, so the check passes silently and Run refuses it with
// its own error.
func checkReadBeforeWrite(tool string, reads *ReadRegistry, resolver *workspace.Resolver, workDir string, args map[string]any) error {
	if reads == nil {
		return nil
	}
	path, ok := checkPathArg(tool, args, "path")
	if !ok {
		return nil
	}
	resolved, ok := resolveForCheck(resolver, workDir, path)
	if !ok {
		return nil
	}
	return checkReadTarget(reads, resolver, tool, path, resolved)
}

// checkPathArg returns a required path argument for a precondition check.
// A malformed call is left for Run to report with its own error.
func checkPathArg(tool string, args map[string]any, key string) (string, bool) {
	value, err := requireString(tool, args, key)
	if err != nil {
		return "", false
	}
	return value, true
}

// resolveForCheck resolves a path the way Run does. It reports false when
// resolution fails, leaving the error for Run to report with its own message.
func resolveForCheck(resolver *workspace.Resolver, workDir, path string) (string, bool) {
	if resolver != nil {
		resolved, err := resolver.ResolveForWrite(path)
		if err != nil {
			return "", false
		}
		return resolved, true
	}
	return resolveIn(workDir, path), true
}

// statTarget returns the stat of the target. A failed stat (a missing file,
// or any other stat failure) reports false and is left for Run to report.
func statTarget(path string) (os.FileInfo, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	return info, true
}

// checkReadTarget enforces the read-before-write check for one resolved
// target. A file that does not exist yet is allowed; an existing regular
// file must have been read in this session and must not have changed since.
// An existing non-regular target (a FIFO, a socket, a device) is refused so a
// write can never rename over it, and an existing file whose hash cannot be
// computed is refused rather than trusted.
func checkReadTarget(reads *ReadRegistry, resolver *workspace.Resolver, tool, display, resolved string) error {
	if reads == nil {
		return nil
	}
	info, ok := statTarget(resolved)
	if !ok {
		// A missing file is a new file. A stat failure is left for the
		// tool to report in Run.
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: %s: read this file first (existing target is not a regular file)", tool, display)
	}
	key := canonicalToolKey(resolver, resolved)
	stored, ok := reads.lookup(key)
	if !ok {
		return fmt.Errorf("%s: %s: read this file first (read the file with read_file first)", tool, display)
	}
	current, err := hashCurrentFile(resolved, info)
	if err != nil {
		return fmt.Errorf("%s: %s: read this file first; the file could not be verified (it changed since your last read)", tool, display)
	}
	if current != stored {
		return fmt.Errorf("%s: %s: read this file first; it changed since your last read (read the file with read_file first)", tool, display)
	}
	return nil
}
