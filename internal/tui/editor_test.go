package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestEditorHelperProcess is the fake editor: when the helper environment
// variable is set it modifies (or fails on) the file named after "--".
func TestEditorHelperProcess(t *testing.T) {
	mode := os.Getenv("GO_WANT_EDITOR_HELPER")
	if mode == "" {
		return
	}
	path := ""
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			path = os.Args[i+1]
			break
		}
	}
	if path == "" {
		os.Exit(2)
	}
	if mode == "fail" {
		os.Exit(1)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		os.Exit(2)
	}
	if err := os.WriteFile(path, append(data, []byte(" appended\n")...), 0o644); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

// editorTestModel returns a model whose editor is the test binary itself,
// run synchronously in place of tea.ExecProcess.
func editorTestModel(t *testing.T, mode string) *model {
	t.Helper()
	m := newTestModel(t)
	m.editorCmd = func(path string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=TestEditorHelperProcess", "--", path)
		cmd.Env = append(os.Environ(), "GO_WANT_EDITOR_HELPER="+mode)
		return cmd
	}
	m.editorExec = func(cmd *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
		return func() tea.Msg {
			return fn(cmd.Run())
		}
	}
	return m
}

func TestEditorReadsBackThePrompt(t *testing.T) {
	m := editorTestModel(t, "append")
	m.input.setValueWithCursor("hello\nworld", 5)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	if cmd == nil {
		t.Fatal("ctrl+e produced no command")
	}
	msg := cmd()
	finished, ok := msg.(editorFinishedMsg)
	if !ok {
		t.Fatalf("ctrl+e produced %T, want editorFinishedMsg", msg)
	}
	if finished.err != nil {
		t.Fatalf("editor failed: %v", finished.err)
	}

	m.Update(msg)
	if _, err := os.Stat(finished.path); !os.IsNotExist(err) {
		t.Errorf("the temporary file %s was not removed", finished.path)
	}
	if got, want := m.input.ta.Value(), "hello\nworld appended"; got != want {
		t.Fatalf("value = %q, want %q", got, want)
	}
	if got := m.input.cursorOffset(); got != len([]rune("hello\nworld appended")) {
		t.Errorf("cursor = %d, want at the end", got)
	}
}

func TestEditorFailureKeepsThePrompt(t *testing.T) {
	m := editorTestModel(t, "fail")
	m.input.setValueWithCursor("keep me", 7)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	if cmd == nil {
		t.Fatal("ctrl+e produced no command")
	}
	msg := cmd()
	finished, ok := msg.(editorFinishedMsg)
	if !ok {
		t.Fatalf("ctrl+e produced %T, want editorFinishedMsg", msg)
	}
	if finished.err == nil {
		t.Fatal("a failing editor returned no error")
	}

	m.Update(msg)
	if _, err := os.Stat(finished.path); !os.IsNotExist(err) {
		t.Errorf("the temporary file %s was not removed", finished.path)
	}
	if got := m.input.ta.Value(); got != "keep me" {
		t.Fatalf("value = %q, want the prompt unchanged", got)
	}
	if lines := conversationLines(m); !strings.Contains(lines, "editor:") {
		t.Errorf("the failure was not noted:\n%s", lines)
	}
}

func TestEditorReturnsToThePreviousMode(t *testing.T) {
	m := editorTestModel(t, "append")
	m.input.setVim(true)
	m.input.setValueWithCursor("abc", 1)
	m.input.mode = vimNormal

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	if cmd == nil {
		t.Fatal("ctrl+e in normal mode produced no command")
	}
	m.Update(cmd())
	if m.input.mode != vimNormal {
		t.Fatalf("mode = %v, want normal restored after the editor", m.input.mode)
	}
	if got := m.input.ta.Value(); got != "abc appended" {
		t.Fatalf("value = %q, want the edited text", got)
	}
}

func TestEditorInvocationResolvesWindowsBatchShims(t *testing.T) {
	file := filepath.Join("tmp", "prompt.md")
	plainFile := filepath.Join("tmp", "draft.md")

	notFound := func(string) (string, error) { return "", exec.ErrNotFound }
	existsIn := func(paths ...string) func(string) bool {
		set := map[string]bool{}
		for _, p := range paths {
			set[p] = true
		}
		return func(path string) bool { return set[path] }
	}
	noFiles := func(string) bool { return false }

	cases := []struct {
		name       string
		goos       string
		fields     []string
		file       string
		lookPath   func(string) (string, error)
		pathEnv    string
		fileExists func(string) bool
		wantName   string
		wantArgs   []string
		wantOK     bool
	}{
		{
			name:     "an exe from LookPath stays direct",
			goos:     "windows",
			fields:   []string{"code.exe", "--wait"},
			file:     file,
			lookPath: func(string) (string, error) { return `tools\bin\code.exe`, nil },
			wantName: "code.exe",
			wantArgs: []string{"--wait", file},
			wantOK:   true,
		},
		{
			name:     "a batch shim resolved by LookPath goes through cmd",
			goos:     "windows",
			fields:   []string{"code", "--wait"},
			file:     plainFile,
			lookPath: func(string) (string, error) { return `tools\bin\code.cmd`, nil },
			wantName: "cmd",
			wantArgs: []string{"/c", `tools\bin\code.cmd --wait ` + plainFile},
			wantOK:   true,
		},
		{
			name:       "a cmd on PATH is quoted when paths have spaces",
			goos:       "windows",
			fields:     []string{"code"},
			file:       filepath.Join("temp with space", "prompt.md"),
			lookPath:   notFound,
			pathEnv:    filepath.Join("tools with space", "bin"),
			fileExists: existsIn(filepath.Join("tools with space", "bin", "code.cmd")),
			wantName:   "cmd",
			wantArgs:   []string{"/c", `""` + filepath.Join("tools with space", "bin", "code.cmd") + `" "` + filepath.Join("temp with space", "prompt.md") + `""`},
			wantOK:     true,
		},
		{
			name:       "an explicit bat name is found in PATH",
			goos:       "windows",
			fields:     []string{"edit26.bat"},
			file:       plainFile,
			lookPath:   notFound,
			pathEnv:    "bin",
			fileExists: existsIn(filepath.Join("bin", "edit26.bat")),
			wantName:   "cmd",
			wantArgs:   []string{"/c", filepath.Join("bin", "edit26.bat") + " " + plainFile},
			wantOK:     true,
		},
		{
			name:       "bat is preferred over cmd in the same directory",
			goos:       "windows",
			fields:     []string{"edit26"},
			file:       "draft.md",
			lookPath:   notFound,
			pathEnv:    "bin",
			fileExists: existsIn(filepath.Join("bin", "edit26.bat"), filepath.Join("bin", "edit26.cmd")),
			wantName:   "cmd",
			wantArgs:   []string{"/c", filepath.Join("bin", "edit26.bat") + " draft.md"},
			wantOK:     true,
		},
		{
			name:       "nothing found is not handled",
			goos:       "windows",
			fields:     []string{"missing-editor"},
			file:       plainFile,
			lookPath:   notFound,
			pathEnv:    "bin",
			fileExists: noFiles,
			wantOK:     false,
		},
		{
			name:       "non-Windows ignores batch shims",
			goos:       "linux",
			fields:     []string{"code"},
			file:       plainFile,
			lookPath:   notFound,
			pathEnv:    "bin",
			fileExists: existsIn(filepath.Join("bin", "code.cmd")),
			wantOK:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, args, ok := editorInvocationWith(tc.goos, tc.fields, tc.file, tc.lookPath, tc.pathEnv, tc.fileExists)
			if ok != tc.wantOK {
				t.Fatalf("handled = %v, want %v (name %q args %v)", ok, tc.wantOK, name, args)
			}
			if !ok {
				if name != "" || args != nil {
					t.Errorf("unhandled resolution returned name %q args %v, want empty", name, args)
				}
				return
			}
			if name != tc.wantName {
				t.Errorf("name = %q, want %q", name, tc.wantName)
			}
			if len(args) != len(tc.wantArgs) {
				t.Fatalf("args = %#v, want %#v", args, tc.wantArgs)
			}
			for i := range args {
				if args[i] != tc.wantArgs[i] {
					t.Errorf("args[%d] = %q, want %q", i, args[i], tc.wantArgs[i])
				}
			}
		})
	}
}

func TestEditorInvocationFindsABatchShimOnDisk(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "edit26.cmd")
	if err := os.WriteFile(shim, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatalf("write shim: %v", err)
	}
	lookPath := func(string) (string, error) { return "", exec.ErrNotFound }
	name, args, ok := editorInvocation("windows", []string{"edit26"}, "draft.md", lookPath, dir)
	if !ok {
		t.Fatal("the .cmd shim on PATH was not found")
	}
	if name != "cmd" || len(args) != 2 || args[0] != "/c" {
		t.Fatalf("invocation = %q %v, want cmd /c", name, args)
	}
	if !strings.Contains(args[1], shim) || !strings.Contains(args[1], "draft.md") {
		t.Errorf("command line = %q, want the shim and the file", args[1])
	}
}

func TestWindowsBatchLineDoublesQuotesOnlyWhenNeeded(t *testing.T) {
	cases := []struct {
		name    string
		program string
		flags   []string
		file    string
		want    string
	}{
		{
			name:    "no spaces stay unquoted",
			program: `bin\edit.cmd`,
			file:    `tmp\p.md`,
			want:    `bin\edit.cmd tmp\p.md`,
		},
		{
			name:    "a space in the program doubles the quotes",
			program: `bin with space\edit.cmd`,
			file:    `tmp\p.md`,
			want:    `""bin with space\edit.cmd" tmp\p.md"`,
		},
		{
			name:    "a space in both program and file doubles the quotes",
			program: `bin with space\edit.cmd`,
			flags:   []string{"--wait"},
			file:    `tmp with space\p.md`,
			want:    `""bin with space\edit.cmd" --wait "tmp with space\p.md""`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := windowsBatchLine(tc.program, tc.flags, tc.file); got != tc.want {
				t.Fatalf("line = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEditorCommandOpensTheEditor(t *testing.T) {
	m := editorTestModel(t, "append")
	_, cmd := m.send()
	_ = cmd // an empty prompt sends nothing
	m.input.setValueWithCursor("/editor", 7)
	_, cmd = m.send()
	if cmd == nil {
		t.Fatal("/editor produced no command")
	}
	msg := cmd()
	m.Update(msg)
	// Like ctrl+e, /editor hands the prompt to the editor before it is
	// touched: the draft is in the file, so the editor appends to it.
	if got := m.input.ta.Value(); got != "/editor appended" {
		t.Fatalf("value = %q, want the prompt text handed to the editor", got)
	}
}

func TestOpenEditorActionIsBound(t *testing.T) {
	km, _ := newKeymap("")
	action, ok := km.actionOf("ctrl+e")
	if !ok || action != ActionOpenEditor {
		t.Fatalf("ctrl+e = %v/%v, want open-editor", action, ok)
	}
}

func TestDefaultEditorCmdParsesEditorAndFallsBack(t *testing.T) {
	t.Setenv("EDITOR", "my-editor --wait")
	cmd := defaultEditorCmd(filepath.Join("tmp", "prompt.md"))
	if len(cmd.Args) != 3 || cmd.Args[0] != "my-editor" || cmd.Args[1] != "--wait" {
		t.Fatalf("args = %v, want the editor, its flag and the file", cmd.Args)
	}
	if cmd.Args[2] != filepath.Join("tmp", "prompt.md") {
		t.Errorf("path arg = %q", cmd.Args[2])
	}

	t.Setenv("EDITOR", "")
	fallback := defaultEditorCmd("prompt.md")
	wantFallback := "vi"
	if runtime.GOOS == "windows" {
		wantFallback = "notepad"
	}
	if len(fallback.Args) == 0 || fallback.Args[0] != wantFallback {
		t.Fatalf("fallback args = %v, want %s", fallback.Args, wantFallback)
	}
}
