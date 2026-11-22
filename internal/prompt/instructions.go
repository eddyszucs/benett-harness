package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// InstructionFileNames are the files that carry project instructions.
//
// AGENTS.md is the benett convention; CLAUDE.md is read as well, because
// projects written for Claude Code usually keep their rules there.
var InstructionFileNames = []string{"AGENTS.md", "CLAUDE.md"}

// MaxInstructionBytes caps the size of the assembled instruction chain.
//
// A project's instruction file can grow without limit; the prompt budget
// cannot. Truncating is loud on purpose: the model has to know the rules
// were cut.
const MaxInstructionBytes = 100 * 1024

// Instructions assembles the instruction chain for a working directory.
//
// The chain is the global file in the user directory, then the files of
// every directory from the filesystem root down to the working directory.
// Nearest wins, so the deepest file has the last word.
func Instructions(userDir, workDir string) (string, error) {
	var parts []string

	if userDir != "" {
		for _, name := range InstructionFileNames {
			global := filepath.Join(userDir, name)
			content, err := readInstructionFile(global)
			if err != nil {
				return "", err
			}
			if content != "" {
				parts = append(parts, section(global, content))
			}
		}
	}

	dirs, err := ancestorDirs(workDir)
	if err != nil {
		return "", err
	}

	for _, dir := range dirs {
		for _, name := range InstructionFileNames {
			path := filepath.Join(dir, name)
			content, err := readInstructionFile(path)
			if err != nil {
				return "", err
			}
			if content != "" {
				parts = append(parts, section(path, content))
			}
		}
	}

	return join(parts), nil
}

// ancestorDirs returns the directory chain from the root down to workDir.
func ancestorDirs(workDir string) ([]string, error) {
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve work directory %s: %w", workDir, err)
	}

	var dirs []string
	dir := abs
	for {
		dirs = append(dirs, dir)

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	// The chain was collected upwards; the prompt wants it downwards.
	for i, j := 0, len(dirs)-1; i < j; i, j = i+1, j-1 {
		dirs[i], dirs[j] = dirs[j], dirs[i]
	}
	return dirs, nil
}

// readInstructionFile reads one instruction file. A missing file yields an
// empty string and no error.
func readInstructionFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("read instructions %s: %w", path, err)
	}
	return string(data), nil
}

// section renders one instruction file as a labeled block.
func section(path, content string) string {
	return fmt.Sprintf("### %s\n\n%s", path, strings.TrimRight(content, "\n"))
}

// join concatenates the sections and truncates the chain when it is too
// long.
func join(parts []string) string {
	if len(parts) == 0 {
		return ""
	}

	out := strings.Join(parts, "\n\n")
	if len(out) <= MaxInstructionBytes {
		return out
	}

	truncated := out[:MaxInstructionBytes]
	return truncated + fmt.Sprintf("\n\n… [instructions truncated at %d bytes]", MaxInstructionBytes)
}
