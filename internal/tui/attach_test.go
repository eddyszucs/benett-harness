package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
)

// newAttachModel returns a model whose prompt offers the given file
// candidates.
func newAttachModel(t *testing.T, files []string) *model {
	t.Helper()

	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	opts := Options{
		Loop:  loop,
		Model: "stub/model",
	}
	if files != nil {
		opts.Files = func() []string { return files }
	}
	return newModel(context.Background(), opts)
}

// typePrompt sends one literal typing message to the model.
func typePrompt(m *model, text string) *model {
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	return updated.(*model)
}

// pressKey sends one named key to the model.
func pressKeyType(m *model, key tea.KeyType) *model {
	updated, _ := m.Update(tea.KeyMsg{Type: key})
	return updated.(*model)
}

func TestTheAtCompletionListsCandidates(t *testing.T) {
	files := []string{
		"README.md", "go.mod", "main.go", "src/a.go", "src/b.go", "src/c.go",
		"src/d.go", "src/e.go", "src/f.go", "src/g.go", "src/h.go", "src/i.go",
	}
	m := newAttachModel(t, files)
	m = typePrompt(m, "@")

	rows := m.completionHint(120)
	if len(rows) != maxCompletionItems {
		t.Fatalf("the list has %d rows, want %d: %v", len(rows), maxCompletionItems, rows)
	}
	if !strings.Contains(strings.Join(rows, "\n"), "@README.md") {
		t.Errorf("the list = %v, want the first sorted candidate", rows)
	}
}

func TestTheAtCompletionFiltersAndRanks(t *testing.T) {
	m := newAttachModel(t, []string{
		"other/README.md",
		"README.md",
		"src/auth.ts",
		"auth/util.go",
	})
	m = typePrompt(m, "@read")

	rows := m.completionHint(120)
	if len(rows) != 2 {
		t.Fatalf("the list has %d rows, want 2: %v", len(rows), rows)
	}
	if !strings.Contains(rows[0], "@README.md") {
		t.Errorf("the first row = %q, want the basename prefix match", rows[0])
	}
	if strings.Contains(rows[0], "other/") {
		t.Errorf("the first row = %q, want the root README first", rows[0])
	}

	m = newAttachModel(t, []string{"auth/util.go", "src/auth.ts"})
	m = typePrompt(m, "@auth")
	rows = m.completionHint(120)
	if len(rows) != 2 {
		t.Fatalf("the list has %d rows, want 2: %v", len(rows), rows)
	}
	if !strings.Contains(rows[0], "@src/auth.ts") {
		t.Errorf("the first row = %q, want the basename substring match first", rows[0])
	}
}

func TestTheAtCompletionInsertsTheSelectedPath(t *testing.T) {
	m := newAttachModel(t, []string{"src/main.go", "src/auth.ts"})
	m = typePrompt(m, "@auth")

	if !m.completionActive() {
		t.Fatal("the completion is not open for @auth")
	}
	m = pressKeyType(m, tea.KeyTab)

	if got := m.input.value(); got != "@src/auth.ts" {
		t.Fatalf("the prompt = %q, want the inserted path without a trailing space", got)
	}
	if m.completionActive() {
		t.Error("the completion is still open after the insertion")
	}

	m = typePrompt(m, "#20-45")
	if got := m.input.value(); got != "@src/auth.ts#20-45" {
		t.Fatalf("the prompt = %q, want the range typed after the path", got)
	}
}

func TestEnterAcceptsTheCompletionInsteadOfSending(t *testing.T) {
	m := newAttachModel(t, []string{"src/auth.ts"})
	m = typePrompt(m, "@auth")
	m = pressKeyType(m, tea.KeyEnter)

	if m.running {
		t.Fatal("Enter sent the prompt while the completion was open")
	}
	if got := m.input.value(); got != "@src/auth.ts" {
		t.Fatalf("the prompt = %q, want the inserted path", got)
	}
}

func TestArrowsWalkTheCompletionAndNotTheHistory(t *testing.T) {
	m := newAttachModel(t, []string{"a.go", "b.go", "c.go"})
	m.input.pushHistory("previous prompt")
	m = typePrompt(m, "@")

	if m.input.completion == nil || len(m.input.completion.items) != 3 {
		t.Fatalf("the completion = %+v, want three candidates", m.input.completion)
	}
	m = pressKeyType(m, tea.KeyDown)
	if m.input.completion.selected != 1 {
		t.Errorf("the selection = %d, want 1", m.input.completion.selected)
	}
	if got := m.input.value(); got != "@" {
		t.Errorf("the prompt = %q, want it unchanged by the arrow", got)
	}

	m = pressKeyType(m, tea.KeyUp)
	m = pressKeyType(m, tea.KeyUp)
	if m.input.completion.selected != len(m.input.completion.items)-1 {
		t.Errorf("the selection = %d, want the last candidate after wrapping", m.input.completion.selected)
	}
	if got := m.input.value(); got != "@" {
		t.Errorf("the prompt = %q, want it unchanged by the arrows", got)
	}
}

func TestEscapeClosesTheCompletion(t *testing.T) {
	m := newAttachModel(t, []string{"a.go"})
	m = typePrompt(m, "@")
	if !m.completionActive() {
		t.Fatal("the completion did not open")
	}

	m = pressKeyType(m, tea.KeyEsc)
	if m.completionActive() {
		t.Error("the completion is still open after Esc")
	}
	if got := m.input.value(); got != "@" {
		t.Errorf("the prompt = %q, want it kept", got)
	}
	if rows := m.completionHint(80); len(rows) != 0 {
		t.Errorf("the completion rows = %v, want none", rows)
	}
}

func TestNoFileListMeansNoCompletion(t *testing.T) {
	m := newAttachModel(t, nil)
	m = typePrompt(m, "@src")

	if m.completionActive() {
		t.Error("the completion opened without a file list")
	}
	if rows := m.completionHint(80); len(rows) != 0 {
		t.Errorf("the completion rows = %v, want none", rows)
	}
	// The attachment preview does not depend on the file list: it is
	// computed from the prompt itself.
	if hint := m.attachmentHint(80); !strings.Contains(hint, "@src (not found)") {
		t.Errorf("the attachment hint = %q, want the missing reference preview", hint)
	}

	m = pressKeyType(m, tea.KeyEnter)
	if !m.running {
		t.Fatal("the prompt with an @reference was not sent")
	}
}

func TestTheAttachmentHintPreviewsTheReferences(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(strings.Repeat("a", 1200)), 0o644); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(dir, "shot.png")
	f, err := os.Create(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1_200_000); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:    loop,
		Model:   "stub/model",
		WorkDir: dir,
	})

	m = typePrompt(m, "@x.go#2-4 @shot.png @sub @missing.txt @x.go")
	hint := m.attachmentHint(400)
	for _, want := range []string{
		"@x.go#2-4 (lines 2-4)",
		"@shot.png (image, 1.2 MB)",
		"@sub (directory)",
		"@missing.txt (not found)",
		"@x.go (1.2 KB)",
	} {
		if !strings.Contains(hint, want) {
			t.Errorf("the hint = %q, want it to contain %q", hint, want)
		}
	}

	hints := m.promptHints(400)
	if len(hints) != 1 || !strings.Contains(hints[0], "lines 2-4") {
		t.Errorf("the prompt hints = %v, want the attachment preview line", hints)
	}
}

// TestCompletionHintFitsNarrowWidths checks that the completion rows and
// the view never exceed the terminal width at widths below the inset guard.
func TestCompletionHintFitsNarrowWidths(t *testing.T) {
	for _, width := range []int{4, 5, 6, 7} {
		t.Run(fmt.Sprintf("width %d", width), func(t *testing.T) {
			m := newAttachModel(t, []string{"src/auth.ts", "README.md"})
			m.Update(tea.WindowSizeMsg{Width: width, Height: 10})
			m = typePrompt(m, "@")
			rows := m.completionHint(width)
			if len(rows) == 0 {
				t.Fatal("the completion hint is empty")
			}
			for i, row := range rows {
				if got := lipgloss.Width(row); got > width {
					t.Errorf("row %d is %d columns wide, want at most %d: %q", i, got, width, stripControlSequences(row))
				}
			}
			for i, line := range strings.Split(m.View(), "\n") {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("view line %d is %d columns wide, want at most %d: %q", i, got, width, stripControlSequences(line))
				}
			}
		})
	}
}
