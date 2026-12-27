package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// The text rendering of a diff is written to a terminal: the path, note,
// header and lines of a file come from a third party, so escape sequences in
// them must not reach the output.
func TestRenderTextStripsControlSequences(t *testing.T) {
	view := &DiffView{
		Scope: DiffScopeUncommitted,
		Files: []FileDiff{{
			Path:   "a\x1b[31mred\x1b]0;title\x07.txt",
			Status: "modified",
			Note:   "note \x1b[2Jclear",
			Hunks: []Hunk{{
				Header: "@@ -1 +1 @@ \x1b[1;31m",
				Lines: []DiffLine{
					{Kind: '-', Text: "old \x1b[31mred\x1b[0m"},
					{Kind: '+', Text: "new \x1b]8;;https://example.com\x07link\x1b]8;;\x07"},
					{Kind: '\\', Text: "no newline \x1b[0m"},
				},
			}},
		}},
	}

	out := view.RenderText()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("RenderText left an escape byte in the output: %q", out)
	}
	if strings.Contains(out, "\x07") {
		t.Fatalf("RenderText left a BEL byte in the output: %q", out)
	}
	for _, want := range []string{
		"diff --git a/ared.txt b/ared.txt",
		"... ared.txt: note clear",
		"@@ -1 +1 @@",
		"-old red",
		"+new link",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("RenderText does not contain %q:\n%s", want, out)
		}
	}
}

// testDiffView is a prepared view with three files: a modified one with a
// hunk, an added one and a deleted one.
func testDiffView() *DiffView {
	return &DiffView{
		Scope: DiffScopeUncommitted,
		Files: []FileDiff{
			{
				Path:   "a.txt",
				Status: "modified",
				Hunks: []Hunk{{
					Header: "@@ -1,3 +1,3 @@",
					Lines: []DiffLine{
						{Kind: ' ', Text: "one"},
						{Kind: '-', Text: "old"},
						{Kind: '+', Text: "new"},
						{Kind: ' ', Text: "three"},
					},
				}},
			},
			{
				Path:   "b.txt",
				Status: "added",
				Hunks: []Hunk{{
					Header: "@@ -0,0 +1 @@",
					Lines:  []DiffLine{{Kind: '+', Text: "born"}},
				}},
			},
			{
				Path:   "c.txt",
				Status: "deleted",
				Hunks: []Hunk{{
					Header: "@@ -1 +0,0 @@",
					Lines:  []DiffLine{{Kind: '-', Text: "gone"}},
				}},
			},
		},
	}
}

// openDiffViewer opens the viewer over a fake diff function.
func openDiffViewer(t *testing.T, m *model, fn func(scope DiffScope) (*DiffView, error)) {
	t.Helper()
	m.diffFn = fn
	sendPrompt(t, m, "/diff")
}

func TestDiffViewerOpensAndRenders(t *testing.T) {
	m := newTestModel(t)
	calls := 0
	openDiffViewer(t, m, func(scope DiffScope) (*DiffView, error) {
		calls++
		if scope != DiffScopeUncommitted {
			t.Errorf("scope = %q, want uncommitted", scope)
		}
		return testDiffView(), nil
	})

	if m.diff == nil {
		t.Fatal("the diff viewer did not open")
	}
	if calls != 1 {
		t.Errorf("diff calls = %d, want 1", calls)
	}
	if m.running {
		t.Error("the diff viewer raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the viewer", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/diff" {
		t.Errorf("history = %v, want /diff kept", m.input.history)
	}

	box := strings.Join(m.diffBox(100), "\n")
	for _, want := range []string{
		"Diff", "uncommitted", "3 files", "0 reviewed", "unified",
		"1/3 [ ] a.txt (modified)",
		"@@ -1,3 +1,3 @@", "-old", "+new",
		"[s/1-5] scope", "[v] split/unified", "[r/space] reviewed", "[esc] close",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the viewer does not show %q:\n%s", want, box)
		}
	}
	if strings.Contains(box, " │ ") {
		t.Errorf("the default view is not unified:\n%s", box)
	}
}

func TestDiffViewerFileNavigationAndReviewed(t *testing.T) {
	m := newTestModel(t)
	openDiffViewer(t, m, func(DiffScope) (*DiffView, error) { return testDiffView(), nil })

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
	if m.diff.fileIndex != 1 {
		t.Fatalf("file index after ] = %d, want 1", m.diff.fileIndex)
	}
	if box := strings.Join(m.diffBox(100), "\n"); !strings.Contains(box, "2/3 [ ] b.txt (added)") {
		t.Errorf("the second file is not on screen:\n%s", box)
	}

	// Mark the second file reviewed: the counter rises and the header is
	// dimmed with an [x].
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if !m.diff.reviewed["b.txt"] {
		t.Fatal("r did not mark the file reviewed")
	}
	box := strings.Join(m.diffBox(100), "\n")
	if !strings.Contains(box, "1 reviewed") || !strings.Contains(box, "2/3 [x] b.txt (added)") {
		t.Errorf("the reviewed file is not counted and marked:\n%s", box)
	}

	// Navigate to the first file, then ] skips the reviewed b.txt.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("[")})
	if m.diff.fileIndex != 0 {
		t.Fatalf("file index after [ = %d, want 0", m.diff.fileIndex)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
	if m.diff.fileIndex != 2 {
		t.Errorf("file index after ] = %d, want 2 (the reviewed file is skipped)", m.diff.fileIndex)
	}
	// And [ skips it backwards too.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("[")})
	if m.diff.fileIndex != 0 {
		t.Errorf("file index after [ = %d, want 0 (the reviewed file is skipped)", m.diff.fileIndex)
	}

	// Space toggles reviewed off as well.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if !m.diff.reviewed["a.txt"] {
		t.Fatal("r did not mark a.txt reviewed")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" ")})
	if m.diff.reviewed["a.txt"] {
		t.Fatal("space did not unmark a.txt")
	}

	// Mark every remaining file reviewed: navigation visits every file
	// again so none becomes unreachable.
	for _, key := range []string{"]", "r", "]", "r"} {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	}
	box = strings.Join(m.diffBox(100), "\n")
	if !strings.Contains(box, "3 reviewed") {
		t.Errorf("the counter does not count every reviewed file:\n%s", box)
	}
	before := m.diff.fileIndex
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
	if m.diff.fileIndex == before {
		t.Error("with every file reviewed, ] did not move to another file")
	}
}

// hunkJumpView builds one file with two hunks separated by enough lines
// that the second hunk starts below the visible body.
func hunkJumpView() *DiffView {
	lines := []DiffLine{
		{Kind: ' ', Text: "first"},
		{Kind: '-', Text: "old"},
		{Kind: '+', Text: "new"},
	}
	for i := 0; i < 24; i++ {
		lines = append(lines, DiffLine{Kind: ' ', Text: "context"})
	}
	return &DiffView{
		Scope: DiffScopeUncommitted,
		Files: []FileDiff{{
			Path:   "long.txt",
			Status: "modified",
			Hunks: []Hunk{
				{Header: "@@ -1,3 +1,3 @@", Lines: lines[:3]},
				{Header: "@@ -40,24 +40,24 @@", Lines: lines[3:]},
			},
		}},
	}
}

func TestDiffViewerHunkJumpAndScroll(t *testing.T) {
	m := newTestModel(t)
	m.height = 20
	m.width = 100
	openDiffViewer(t, m, func(DiffScope) (*DiffView, error) { return hunkJumpView(), nil })

	// The first hunk starts at row 0; the second header is at row 4
	// (header + three lines of the first hunk).
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.diff.scroll != 4 {
		t.Errorf("scroll after n = %d, want 4 (the second hunk header)", m.diff.scroll)
	}
	if box := strings.Join(m.diffBox(100), "\n"); !strings.Contains(box, "@@ -40,24 +40,24 @@") {
		t.Errorf("the second hunk is not on screen after pressing nkey (%s)", box)
	}

	// Another n stays at the last hunk; N goes back to the first.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.diff.scroll != 4 {
		t.Errorf("scroll after the second n = %d, want 4", m.diff.scroll)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("N")})
	if m.diff.scroll != 0 {
		t.Errorf("scroll after N = %d, want 0 (the first hunk header)", m.diff.scroll)
	}

	// Arrows scroll one line, pgdn one body page.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.diff.scroll != 1 {
		t.Errorf("scroll after down = %d, want 1", m.diff.scroll)
	}
	body := m.diffBodyHeight()
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.diff.scroll != 1+body {
		t.Errorf("scroll after pgdown = %d, want %d", m.diff.scroll, 1+body)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.diff.scroll != 1 {
		t.Errorf("scroll after pgup = %d, want 1", m.diff.scroll)
	}
	for i := 0; i < 100; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyUp})
	}
	if m.diff.scroll != 0 {
		t.Errorf("scroll after many ups = %d, want 0", m.diff.scroll)
	}
}

func TestDiffViewerSplitAndTruncationToWidth(t *testing.T) {
	longLine := strings.Repeat("abcdefghij", 30)
	view := &DiffView{
		Scope: DiffScopeUncommitted,
		Files: []FileDiff{{
			Path:   "long.txt",
			Status: "modified",
			Hunks: []Hunk{{
				Header: "@@ -1,2 +1,2 @@",
				Lines: []DiffLine{
					{Kind: ' ', Text: "context " + longLine},
					{Kind: '-', Text: "old line"},
					{Kind: '+', Text: "new line"},
				},
			}},
			Truncated:    true,
			LinesDropped: 5,
		}},
		Truncated: true,
	}
	m := newTestModel(t)
	openDiffViewer(t, m, func(DiffScope) (*DiffView, error) { return view, nil })

	unified := m.diffBox(60)
	for _, line := range unified {
		if w := lipgloss.Width(line); w > 60 {
			t.Errorf("a unified line is %d wide, want at most 60: %q", w, line)
		}
	}
	if strings.Contains(strings.Join(unified, "\n"), " │ ") {
		t.Error("the unified view uses a split separator")
	}

	// v switches to the side-by-side rendering: the removed and added
	// lines share a row, separated by the column divider.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")})
	if !m.diff.split {
		t.Fatal("v did not switch to the split view")
	}
	split := m.diffBox(60)
	if len(split) != m.availableHeight() {
		t.Errorf("the split box has %d lines, want the full height %d", len(split), m.availableHeight())
	}
	foundPair := false
	for _, line := range split {
		if w := lipgloss.Width(line); w > 60 {
			t.Errorf("a split line is %d wide, want at most 60: %q", w, line)
		}
		if strings.Contains(line, "-old line") && strings.Contains(line, "+new line") {
			foundPair = true
		}
	}
	if !foundPair {
		t.Errorf("the split view does not pair -old line with +new line:\n%s", strings.Join(split, "\n"))
	}
	joined := strings.Join(split, "\n")
	for _, want := range []string{
		"split",
		"truncated (5 more lines not shown)",
		"view truncated",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the split view does not show %q:\n%s", want, joined)
		}
	}
}

func TestDiffViewerScopeCycleReloads(t *testing.T) {
	m := newTestModel(t)
	var scopes []DiffScope
	openDiffViewer(t, m, func(scope DiffScope) (*DiffView, error) {
		scopes = append(scopes, scope)
		view := testDiffView()
		view.Scope = scope
		if scope == DiffScopeLastTurn {
			view = &DiffView{Scope: scope, NoCheckpoint: true}
		}
		return view, nil
	})
	if len(scopes) != 1 || scopes[0] != DiffScopeUncommitted {
		t.Fatalf("scopes on open = %v, want [uncommitted]", scopes)
	}

	// Move to the second file: a scope change resets the selection.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
	if m.diff.fileIndex != 1 {
		t.Fatalf("file index = %d, want 1", m.diff.fileIndex)
	}

	wantOrder := []DiffScope{DiffScopeCommitted, DiffScopeBase, DiffScopeAll, DiffScopeLastTurn, DiffScopeUncommitted}
	for i, want := range wantOrder {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
		if m.diff.scope != want {
			t.Fatalf("scope after s #%d = %q, want %q", i+1, m.diff.scope, want)
		}
		if m.diff.fileIndex != 0 {
			t.Errorf("file index after scope change = %d, want 0", m.diff.fileIndex)
		}
	}
	if len(scopes) != 6 {
		t.Errorf("diff calls = %d, want 6: %v", len(scopes), scopes)
	}

	// The last-turn scope without a checkpoint shows the marker and the
	// shell caveat.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("5")})
	if m.diff.scope != DiffScopeLastTurn {
		t.Fatalf("scope after 5 = %q, want last-turn", m.diff.scope)
	}
	box := strings.Join(m.diffBox(100), "\n")
	for _, want := range []string{
		"last turn",
		"no edit-tool changes recorded for the last turn (shell edits are not tracked)",
		"shell edits are not tracked",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the last-turn view does not show %q:\n%s", want, box)
		}
	}

	// 2 jumps straight to committed.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if m.diff.scope != DiffScopeCommitted {
		t.Errorf("scope after 2 = %q, want committed", m.diff.scope)
	}
}

func TestDiffViewerScopeFailureStaysInStatus(t *testing.T) {
	m := newTestModel(t)
	openDiffViewer(t, m, func(scope DiffScope) (*DiffView, error) {
		if scope != DiffScopeUncommitted {
			return nil, errors.New("cannot resolve a base branch")
		}
		return testDiffView(), nil
	})

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	if m.diff == nil {
		t.Fatal("the viewer closed on a failed reload")
	}
	if m.diff.scope != DiffScopeUncommitted {
		t.Errorf("scope after a failed reload = %q, want the previous one", m.diff.scope)
	}
	if !m.diff.statusErr || !strings.Contains(m.diff.status, "diff failed: cannot resolve a base branch") {
		t.Errorf("status = %q (err %v), want the failure", m.diff.status, m.diff.statusErr)
	}
	if box := strings.Join(m.diffBox(100), "\n"); !strings.Contains(box, "diff failed: cannot resolve a base branch") {
		t.Errorf("the failure is not in the modal:\n%s", box)
	}

	t.Run("the opening failure opens the modal with the status", func(t *testing.T) {
		m := newTestModel(t)
		openDiffViewer(t, m, func(DiffScope) (*DiffView, error) {
			return nil, errors.New("git exploded")
		})
		if m.diff == nil {
			t.Fatal("the viewer did not open on a failure")
		}
		if box := strings.Join(m.diffBox(100), "\n"); !strings.Contains(box, "diff failed: git exploded") {
			t.Errorf("the failure is not in the modal:\n%s", box)
		}
	})
}

func TestDiffViewerNotGitAndUnavailable(t *testing.T) {
	t.Run("not a git repository is an explanation", func(t *testing.T) {
		m := newTestModel(t)
		openDiffViewer(t, m, func(scope DiffScope) (*DiffView, error) {
			return &DiffView{Scope: scope, NotGit: true}, nil
		})
		box := strings.Join(m.diffBox(100), "\n")
		for _, want := range []string{"not a git repository", "diff viewer needs git"} {
			if !strings.Contains(box, want) {
				t.Errorf("the modal does not explain a non-repository with %q:\n%s", want, box)
			}
		}
	})

	t.Run("no diff function is a note", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/diff")
		if m.diff != nil {
			t.Fatal("the viewer opened without a diff function")
		}
		if view := m.View(); !strings.Contains(view, "the diff viewer was not opened") {
			t.Errorf("the note is missing:\n%s", view)
		}
	})

	t.Run("running a request is allowed", func(t *testing.T) {
		m := newTestModel(t)
		m.running = true
		openDiffViewer(t, m, func(DiffScope) (*DiffView, error) { return testDiffView(), nil })
		if m.diff == nil {
			t.Fatal("the diff viewer was refused while a request is running")
		}
	})

	t.Run("escape closes the viewer", func(t *testing.T) {
		m := newTestModel(t)
		openDiffViewer(t, m, func(DiffScope) (*DiffView, error) { return testDiffView(), nil })
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.diff != nil {
			t.Error("escape did not close the diff viewer")
		}
	})
}

func TestDiffSkillHintAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.skills = []skills.Skill{
		{Name: "diff", Description: "a user skill that is shadowed"},
		{Name: "review", Description: "review a diff"},
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/dif")})
	hint := strings.Join(m.skillHint(80), "\n")
	if !strings.Contains(hint, "/diff") {
		t.Errorf("the hint does not offer /diff: %q", hint)
	}
	if strings.Count(hint, "/diff") != 1 {
		t.Errorf("the hint lists /diff more than once (the skill is not shadowed): %q", hint)
	}
	if strings.Contains(hint, "review") {
		t.Errorf("the hint offers a skill that does not match: %q", hint)
	}

	help := strings.Join(m.helpBox(140), "\n")
	for _, want := range []string{"/diff", "review what changed", "hunk jump"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not contain %q:\n%s", want, help)
		}
	}
}
