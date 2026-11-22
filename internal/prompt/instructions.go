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

// MaxInstructionBytes caps the size of one instruction file.
//
// A project's instruction file can grow without limit; the prompt budget
// cannot. Truncating is loud on purpose: the model has to know the rules
// were cut.
const MaxInstructionBytes = 100 * 1024

// InstructionFile is one file of the instruction chain.
type InstructionFile struct {
	// Path is the path of the file.
	Path string

	// Content is the content of the file.
	Content string

	// Global reports whether the file is a user file rather than a
	// project file. The user files apply to every project; the project
	// files apply to the one the session runs in.
	Global bool
}

// Files assembles the instruction chain of a working directory.
//
// The chain is the global file in the user directory, then the files of
// every directory from the filesystem root down to the working directory.
// Nearest wins, so the deepest file has the last word.
//
// The files are kept apart instead of being concatenated: each one goes
// into its own tag in the prompt, so the model can tell which rule came
// from where.
func Files(userDir, workDir string) ([]InstructionFile, error) {
	var files []InstructionFile

	if userDir != "" {
		for _, name := range InstructionFileNames {
			global := filepath.Join(userDir, name)
			content, err := readInstructionFile(global)
			if err != nil {
				return nil, err
			}
			if content != "" {
				files = append(files, InstructionFile{Path: global, Content: content, Global: true})
			}
		}
	}

	dirs, err := ancestorDirs(workDir)
	if err != nil {
		return nil, err
	}

	for _, dir := range dirs {
		for _, name := range InstructionFileNames {
			path := filepath.Join(dir, name)
			content, err := readInstructionFile(path)
			if err != nil {
				return nil, err
			}
			if content != "" {
				files = append(files, InstructionFile{Path: path, Content: content})
			}
		}
	}

	return files, nil
}

// ProjectFiles returns the instruction files of the project.
func ProjectFiles(files []InstructionFile) []InstructionFile {
	return filterFiles(files, false)
}

// UserFiles returns the instruction files of the user.
func UserFiles(files []InstructionFile) []InstructionFile {
	return filterFiles(files, true)
}

// filterFiles returns the files of one scope.
func filterFiles(files []InstructionFile, global bool) []InstructionFile {
	var out []InstructionFile
	for _, file := range files {
		if file.Global == global {
			out = append(out, file)
		}
	}
	return out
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

	content := string(data)
	if len(content) > MaxInstructionBytes {
		truncated := content[:MaxInstructionBytes]
		return truncated + fmt.Sprintf("\n\n… [instructions truncated at %d bytes]", MaxInstructionBytes), nil
	}
	return content, nil
}

// Instructions renders the instruction chain as one block of text.
//
// It is the flat form of the chain, for the callers that do not care where
// a rule came from.
func Instructions(files []InstructionFile) string {
	var parts []string
	for _, file := range files {
		parts = append(parts, fmt.Sprintf("### %s\n\n%s", file.Path, strings.TrimRight(file.Content, "\n")))
	}
	return strings.Join(parts, "\n\n")
}
