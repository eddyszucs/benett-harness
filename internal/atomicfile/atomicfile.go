// Package atomicfile writes a whole file through a temporary file in
// the same directory and a rename, so a reader never sees a half
// written file and a failed write never replaces the file that was
// there.
//
// The directory is the caller's business: this package creates no
// directory, because the mode a directory is created with differs per
// store (an ordinary directory is listed freely, a trust directory is
// not). The file is written, synced and closed before the rename, and
// the temporary file is removed on every failure path.
package atomicfile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// WriteFile writes data to path through a temporary file next to it and
// renames it into place with the given mode.
func WriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("create a temporary file for %s: %w", path, err)
	}
	name := temp.Name()
	defer func() { _ = os.Remove(name) }()

	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		return fmt.Errorf("set the mode of the temporary file for %s: %w", path, err)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write the temporary file for %s: %w", path, err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("flush the temporary file for %s: %w", path, err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close the temporary file for %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// WriteJSON encodes value as indented JSON with a trailing newline and
// writes it to path with WriteFile: the shape every JSON store of the
// harness writes.
func WriteJSON(path string, value any, mode os.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s as JSON: %w", path, err)
	}
	data = append(data, '\n')
	return WriteFile(path, data, mode)
}
