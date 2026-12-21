// The external-editor handoff of the prompt.
//
// The prompt is written to a temporary Markdown file and the user's editor
// ($EDITOR, or the platform default) is opened on it through
// tea.ExecProcess. Saving and quitting reads the file back into the prompt
// with one trailing newline trimmed; the temporary file is removed. An
// editor that fails leaves the prompt as it was and says so.
//
// $EDITOR is split on whitespace, so values like "code -w" work; a path
// with spaces in the editor command itself is not supported. On Windows a
// .bat or .cmd shim is run through cmd.exe (Go's exec.LookPath does not
// resolve a batch editor for direct execution), with the doubled-quote form
// cmd.exe needs when a path contains spaces.

package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// editorFinishedMsg reports that the editor process returned.
type editorFinishedMsg struct {
	path     string
	prevMode vimMode
	anchor   int
	err      error
}

// editorFieldsFromEnv returns the editor words from $EDITOR, applying the
// platform fallback when the variable is empty or whitespace only.
func editorFieldsFromEnv(goos string) []string {
	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		if goos == "windows" {
			return []string{"notepad"}
		}
		return []string{"vi"}
	}
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		if goos == "windows" {
			return []string{"notepad"}
		}
		return []string{"vi"}
	}
	return fields
}

// editorFileExists reports whether path is an existing file.
func editorFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// defaultEditorCmd builds the editor invocation from $EDITOR, falling back
// to notepad on Windows and vi elsewhere.
func defaultEditorCmd(path string) *exec.Cmd {
	goos := runtime.GOOS
	fields := editorFieldsFromEnv(goos)
	name, args, handled := editorInvocation(goos, fields, path, exec.LookPath, os.Getenv("PATH"))
	if !handled {
		// The editor is not an executable that LookPath knows and, on
		// Windows, not a batch shim either. Keep the direct invocation so
		// the failure surfaces as the editor's own error (not a silent
		// fallback to another editor).
		name = fields[0]
		args = flatEditorArgs(fields[1:], path)
	}
	return editorProcess(name, args)
}

// flatEditorArgs joins the editor flags and the file path.
func flatEditorArgs(flags []string, file string) []string {
	args := make([]string, 0, len(flags)+1)
	args = append(args, flags...)
	args = append(args, file)
	return args
}

// editorInvocation resolves the editor program to an executable invocation
// against the real file system.
func editorInvocation(goos string, editorFields []string, file string, lookPath func(string) (string, error), pathEnv string) (name string, args []string, handled bool) {
	return editorInvocationWith(goos, editorFields, file, lookPath, pathEnv, editorFileExists)
}

// editorInvocationWith resolves the editor program to an executable
// invocation.
//
// The returned handled is false when the editor cannot be resolved to a
// command; the caller then keeps the direct invocation so the failure is
// reported as an editor error. On Windows the program is first resolved by
// lookPath (which handles .exe/.com), then by searching the PATH entries
// for a .bat or .cmd shim (with the name's own .bat/.cmd extension kept when
// it has one). A batch shim is run as "cmd /c <line>" where the line quotes
// its tokens and wraps itself in an extra pair of quotes when any token was
// quoted, the form cmd.exe needs so its first/last quote stripping does not
// mangle paths with spaces. fileExists is injected so the resolution is
// pure and testable without touching the disk.
func editorInvocationWith(goos string, editorFields []string, file string, lookPath func(string) (string, error), pathEnv string, fileExists func(string) bool) (name string, args []string, handled bool) {
	if len(editorFields) == 0 {
		return "", nil, false
	}
	prog := editorFields[0]
	flags := editorFields[1:]

	if resolved, err := lookPath(prog); err == nil {
		if goos == "windows" && isBatchScript(resolved) {
			line := windowsBatchLine(resolved, flags, file)
			return "cmd", []string{"/c", line}, true
		}
		return prog, flatEditorArgs(flags, file), true
	}
	if goos != "windows" {
		return "", nil, false
	}

	found, ok := findBatchEditor(prog, pathEnv, fileExists)
	if !ok {
		return "", nil, false
	}
	line := windowsBatchLine(found, flags, file)
	return "cmd", []string{"/c", line}, true
}

// isBatchScript reports whether a resolved path is a .bat or .cmd shim.
func isBatchScript(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".cmd":
		return true
	default:
		return false
	}
}

// findBatchEditor searches the PATH entries for a .bat or .cmd shim of the
// editor program. A name that already names a .bat/.cmd file is looked up
// under that exact name; otherwise .bat is tried before .cmd in each
// directory (the PATHEXT order after the .com/.exe names lookPath handles).
func findBatchEditor(prog, pathEnv string, fileExists func(string) bool) (string, bool) {
	ext := strings.ToLower(filepath.Ext(prog))
	var candidates []string
	if ext == ".bat" || ext == ".cmd" {
		candidates = []string{prog}
	} else {
		candidates = []string{prog + ".bat", prog + ".cmd"}
	}

	if strings.ContainsAny(prog, `/\`) || filepath.VolumeName(prog) != "" {
		for _, candidate := range candidates {
			if fileExists(candidate) {
				return candidate, true
			}
		}
		return "", false
	}

	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.Trim(strings.TrimSpace(dir), `"`)
		if dir == "" {
			continue
		}
		for _, candidate := range candidates {
			full := filepath.Join(dir, candidate)
			if fileExists(full) {
				return full, true
			}
		}
	}
	return "", false
}

// windowsBatchLine builds the command line of a batch editor for cmd.exe.
//
// A token that needs quoting is wrapped in quotes; when any token was
// quoted the whole line is wrapped in one more pair of quotes, giving the
// doubled-quote form cmd /c ""path with space\code.cmd" "file"" that
// survives cmd.exe's first/last quote stripping.
func windowsBatchLine(program string, flags []string, file string) string {
	tokens := make([]string, 0, len(flags)+2)
	tokens = append(tokens, program)
	tokens = append(tokens, flags...)
	tokens = append(tokens, file)

	parts := make([]string, len(tokens))
	quoted := false
	for i, token := range tokens {
		if windowsTokenNeedsQuoting(token) {
			quoted = true
			parts[i] = `"` + strings.ReplaceAll(token, `"`, `\"`) + `"`
			continue
		}
		parts[i] = token
	}
	line := strings.Join(parts, " ")
	if quoted {
		line = `"` + line + `"`
	}
	return line
}

// windowsTokenNeedsQuoting reports whether a batch command-line token has to
// be quoted for cmd.exe.
func windowsTokenNeedsQuoting(token string) bool {
	return token == "" || strings.ContainsAny(token, " \t\"")
}

// openEditor writes the current prompt to a temporary file and suspends
// the interface while the external editor runs. It works in any mode and
// returns to the mode that was active before.
func (m *model) openEditor() (tea.Model, tea.Cmd) {
	tmp, err := os.CreateTemp("", "benett-prompt-*.md")
	if err != nil {
		m.conv.addNote("editor: " + stripControlSequences(err.Error()))
		m.scroll = 0
		return m, nil
	}
	path := tmp.Name()
	if _, err := tmp.WriteString(m.input.ta.Value()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(path)
		m.conv.addNote("editor: " + stripControlSequences(err.Error()))
		m.scroll = 0
		return m, nil
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path)
		m.conv.addNote("editor: " + stripControlSequences(err.Error()))
		m.scroll = 0
		return m, nil
	}

	build := m.editorCmd
	if build == nil {
		build = defaultEditorCmd
	}
	cmd := build(path)
	if cmd == nil {
		_ = os.Remove(path)
		m.conv.addNote("editor: no editor is configured")
		m.scroll = 0
		return m, nil
	}

	prevMode := m.input.mode
	anchor := m.input.anchor
	callback := func(err error) tea.Msg {
		return editorFinishedMsg{path: path, prevMode: prevMode, anchor: anchor, err: err}
	}
	runExec := m.editorExec
	if runExec == nil {
		runExec = tea.ExecProcess
	}
	return m, runExec(cmd, callback)
}

// applyEditorFinished reads the edited file back into the prompt. The
// temporary file is always removed.
func (m *model) applyEditorFinished(msg editorFinishedMsg) {
	defer func() { _ = os.Remove(msg.path) }()

	if msg.err != nil {
		m.conv.addNote("editor: " + stripControlSequences(msg.err.Error()))
		m.scroll = 0
		return
	}
	data, err := os.ReadFile(msg.path)
	if err != nil {
		m.conv.addNote("editor: read prompt: " + stripControlSequences(err.Error()))
		m.scroll = 0
		return
	}

	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	content = strings.TrimSuffix(content, "\n")
	runes := []rune(content)
	off := len(runes)

	m.input.setValueWithCursor(content, off)
	m.input.completion = nil
	m.input.dismissedToken = -1
	m.input.pendingOp = 0
	m.input.pendingG = false
	m.input.lastRune = 0

	if m.input.vim {
		m.input.mode = msg.prevMode
		switch m.input.mode {
		case vimVisual:
			m.input.anchor = vimCursorClamp(runes, msg.anchor)
		case vimNormal:
			m.input.setValueWithCursor(content, vimCursorClamp(runes, off))
		default:
			m.input.mode = vimInsert
		}
	} else {
		m.input.mode = vimInsert
	}
	m.refreshCompletion()
}
