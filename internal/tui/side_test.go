package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// blockingSideProvider waits for the cancellation of its context before it
// answers, so a test can dismiss the modal while the call is in flight.
type blockingSideProvider struct {
	started chan struct{}
}

var _ provider.Provider = (*blockingSideProvider)(nil)

// Name implements provider.Provider.
func (p *blockingSideProvider) Name() string { return "blocking" }

// Complete implements provider.Provider.
func (p *blockingSideProvider) Complete(ctx context.Context, _ provider.Request) (*provider.Response, error) {
	select {
	case p.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// ContextWindow implements provider.Provider.
func (p *blockingSideProvider) ContextWindow(string) int { return 1000 }

// sideQuestionProvider fails a canceled call and answers a live one with
// the question it was asked, so a test can tell the results apart.
type sideQuestionProvider struct{}

var _ provider.Provider = (*sideQuestionProvider)(nil)

// Name implements provider.Provider.
func (p *sideQuestionProvider) Name() string { return "side-question" }

// Complete implements provider.Provider.
func (p *sideQuestionProvider) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	question := ""
	if len(req.Messages) > 0 {
		question = req.Messages[len(req.Messages)-1].Text()
	}
	return &provider.Response{
		Content: []provider.Content{{Type: provider.BlockText, Text: "answer: " + question}},
	}, nil
}

// ContextWindow implements provider.Provider.
func (p *sideQuestionProvider) ContextWindow(string) int { return 1000 }

// A turn of a scheduled loop does not raise the running flag, but the aside
// still needs the loop to itself: /btw refuses while the loop is busy.
func TestSideQuestionRefusesABusyLoop(t *testing.T) {
	loop := busyTestLoop(t)
	m := newTestModel(t)
	m.loop = loop
	if m.running || !m.loopBusy() {
		t.Fatalf("running = %v busy = %v, want an idle model over a busy loop", m.running, m.loopBusy())
	}

	sendPrompt(t, m, "/btw which file was that?")

	if m.side != nil {
		t.Fatal("the side modal opened while the loop had a turn in flight")
	}
	if view := m.View(); !strings.Contains(view, "the side question was not asked: a request is running") {
		t.Errorf("the guard note is missing:\n%s", view)
	}
}

// A /btw prompt opens the modal in the loading state, the result fills the
// answer, and nothing of the aside enters the conversation.
func TestABtwCommandOpensTheSideModal(t *testing.T) {
	m := newTestModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/btw which file was that?")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.running {
		t.Fatal("the side question raised the running flag")
	}
	if m.side == nil {
		t.Fatal("the modal of the side question did not open")
	}
	if !m.side.loading {
		t.Fatal("the modal did not open in the loading state")
	}
	if m.side.question != "which file was that?" {
		t.Errorf("question = %q, want the words after /btw", m.side.question)
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt still holds %q after sending", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/btw which file was that?" {
		t.Errorf("history = %v, want the prompt kept in the prompt history", m.input.history)
	}
	if len(m.conv.entries) != 0 {
		t.Fatalf("the conversation holds %d entries for a side question, want none", len(m.conv.entries))
	}
	if cmd == nil {
		t.Fatal("sending a side question produced no command")
	}

	msg := cmd()
	result, ok := msg.(sideResultMsg)
	if !ok {
		t.Fatalf("the command returned %T, want sideResultMsg", msg)
	}
	if result.err != nil {
		t.Fatalf("the side question failed: %v", result.err)
	}
	if result.answer != "the answer" {
		t.Errorf("answer = %q, want %q", result.answer, "the answer")
	}

	m.Update(result)
	if m.side.loading {
		t.Fatal("the modal is still loading after the answer arrived")
	}
	if m.side.answer != result.answer {
		t.Errorf("modal answer = %q, want %q", m.side.answer, result.answer)
	}
	if len(m.conv.entries) != 0 {
		t.Fatalf("the conversation holds %d entries after the aside, want none", len(m.conv.entries))
	}

	box := strings.Join(m.sideBox(80), "\n")
	for _, want := range []string{"Side question", "which file was that?", result.answer} {
		if !strings.Contains(box, want) {
			t.Errorf("the modal does not show %q:\n%s", want, box)
		}
	}
	if view := m.View(); !strings.Contains(view, "Side question") {
		t.Errorf("the view does not show the modal:\n%s", view)
	}
}

// The escape, enter and q keys dismiss the modal without quitting.
func TestTheSideModalDismissesWithItsKeys(t *testing.T) {
	cases := []struct {
		name string
		key  tea.KeyMsg
	}{
		{name: "esc", key: tea.KeyMsg{Type: tea.KeyEsc}},
		{name: "enter", key: tea.KeyMsg{Type: tea.KeyEnter}},
		{name: "q", key: tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.side = newSideState("the question", 5)
			m.side.setAnswer("the answer", 76)

			_, cmd := m.Update(tc.key)
			if m.side != nil {
				t.Fatal("the modal stayed open after dismissal")
			}
			if cmd != nil && isQuit(cmd()) {
				t.Fatal("dismissing the modal quit the session")
			}
		})
	}
}

// Dismissing the modal while the call is in flight cancels the call.
func TestDismissingWhileLoadingCancelsTheSideQuestion(t *testing.T) {
	started := make(chan struct{}, 1)
	prov := &blockingSideProvider{started: started}
	loop := agent.New(agent.Options{Provider: prov})
	m := newModel(context.Background(), Options{Loop: loop, Model: "stub/model"})

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/btw a slow question")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.side == nil || !m.side.loading {
		t.Fatal("the modal did not open in the loading state")
	}
	if cmd == nil {
		t.Fatal("sending a side question produced no command")
	}

	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the side question never reached the provider")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.side != nil {
		t.Fatal("the modal stayed open after escape")
	}

	select {
	case msg := <-done:
		result, ok := msg.(sideResultMsg)
		if !ok {
			t.Fatalf("the side question returned %T, want sideResultMsg", msg)
		}
		if result.err == nil {
			t.Fatal("the canceled side question returned no error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dismissing the modal did not cancel the side question")
	}
}

// The result of a dismissed side question never lands on the modal of the
// next one.
func TestAStaleSideResultDoesNotLandOnTheNextSideModal(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &sideQuestionProvider{}})
	m := newModel(context.Background(), Options{Loop: loop, Model: "stub/model"})

	// Open modal A and keep its command without running it yet.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/btw first question")})
	_, cmdA := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.side == nil || !m.side.loading || cmdA == nil {
		t.Fatal("the first side modal did not open in the loading state")
	}

	// Dismiss A while loading; its call is canceled.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.side != nil {
		t.Fatal("the first modal stayed open after escape")
	}

	// Open modal B.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/btw second question")})
	_, cmdB := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.side == nil || !m.side.loading || cmdB == nil {
		t.Fatal("the second side modal did not open in the loading state")
	}
	if m.side.question != "second question" {
		t.Fatalf("question = %q, want the second question", m.side.question)
	}

	// The canceled call of A fails; its result must not reach B.
	msgA := cmdA()
	stale, ok := msgA.(sideResultMsg)
	if !ok {
		t.Fatalf("the first side question returned %T, want sideResultMsg", msgA)
	}
	if stale.err == nil {
		t.Fatal("the canceled first call returned no error")
	}
	m.Update(stale)

	if !m.side.loading {
		t.Fatal("the stale result ended the loading state of the second modal")
	}
	if m.side.question != "second question" {
		t.Errorf("question = %q, want the second question", m.side.question)
	}
	if m.side.err != "" || m.side.answer != "" {
		t.Errorf("the second modal holds err %q and answer %q, want neither", m.side.err, m.side.answer)
	}

	// B's own result fills B.
	msgB := cmdB()
	live, ok := msgB.(sideResultMsg)
	if !ok {
		t.Fatalf("the second side question returned %T, want sideResultMsg", msgB)
	}
	if live.err != nil {
		t.Fatalf("the second side question failed: %v", live.err)
	}
	m.Update(live)

	if m.side.loading {
		t.Fatal("the second modal is still loading after its answer arrived")
	}
	if m.side.err != "" {
		t.Errorf("the second modal holds error %q, want none", m.side.err)
	}
	if m.side.answer != "answer: second question" {
		t.Errorf("answer = %q, want the answer of the second question", m.side.answer)
	}
}

// The c key copies the answer through the copy seam of the model, and the
// modal reports the outcome.
func TestTheSideModalCopiesTheAnswer(t *testing.T) {
	t.Run("copies the answer", func(t *testing.T) {
		m := newTestModel(t)
		var copied []string
		m.copyText = func(text string) error {
			copied = append(copied, text)
			return nil
		}
		m.side = newSideState("the question", 5)
		m.side.setAnswer("first line\nsecond line", 76)

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})

		if len(copied) != 1 || copied[0] != "first line\nsecond line" {
			t.Fatalf("copied = %q, want the exact answer", copied)
		}
		box := strings.Join(m.sideBox(80), "\n")
		if !strings.Contains(box, "copied") {
			t.Errorf("the modal does not confirm the copy:\n%s", box)
		}
	})

	t.Run("shows the copy error", func(t *testing.T) {
		m := newTestModel(t)
		m.copyText = func(string) error {
			return errors.New("no clipboard here")
		}
		m.side = newSideState("the question", 5)
		m.side.setAnswer("the answer", 76)

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})

		box := strings.Join(m.sideBox(80), "\n")
		if !strings.Contains(box, "no clipboard here") {
			t.Errorf("the modal does not show the copy error:\n%s", box)
		}
	})

	t.Run("does nothing without an answer", func(t *testing.T) {
		m := newTestModel(t)
		called := false
		m.copyText = func(string) error {
			called = true
			return nil
		}
		m.side = newSideState("the question", 5)

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})

		if called {
			t.Fatal("the copy ran without an answer")
		}
	})
}

// The modal scrolls through a long answer and says how much is below.
func TestTheSideModalScrollsAndShowsHowMuchIsBelow(t *testing.T) {
	lines := make([]string, 10)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d", i+1)
	}
	m := newTestModel(t)
	m.height = 40
	m.side = newSideState("the question", 3)
	m.side.setAnswer(strings.Join(lines, "\n"), 76)

	box := strings.Join(m.sideBox(80), "\n")
	for _, want := range []string{"Side question", "the question", "line 01", "line 03"} {
		if !strings.Contains(box, want) {
			t.Errorf("the box does not show %q:\n%s", want, box)
		}
	}
	if strings.Contains(box, "line 04") {
		t.Errorf("the box shows a line below the viewport:\n%s", box)
	}
	if !strings.Contains(box, "… 7 more lines") {
		t.Errorf("the box does not say how much is below:\n%s", box)
	}

	cases := []struct {
		name string
		from int
		key  tea.KeyMsg
		want int
	}{
		{name: "pgdown", from: 0, key: tea.KeyMsg{Type: tea.KeyPgDown}, want: 3},
		{name: "down", from: 0, key: tea.KeyMsg{Type: tea.KeyDown}, want: 1},
		{name: "up", from: 2, key: tea.KeyMsg{Type: tea.KeyUp}, want: 1},
		{name: "pgup clamps at the top", from: 1, key: tea.KeyMsg{Type: tea.KeyPgUp}, want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m.side.scroll = tc.from
			m.Update(tc.key)
			if m.side.scroll != tc.want {
				t.Fatalf("scroll = %d, want %d", m.side.scroll, tc.want)
			}
		})
	}
}

// The modal of a side question uses the same content width as the other
// modals: at a narrow terminal the copy status and the copy error are
// truncated instead of wrapping into extra rows, and no row overflows.
func TestTheSideModalFitsNarrowWidths(t *testing.T) {
	for _, size := range []struct {
		name   string
		width  int
		height int
	}{
		{"80x24", 80, 24},
		{"24x20", 24, 20},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: size.width, Height: size.height})
			m.conv.addUser("hello")
			m.side = newSideState("which file was that and why does it wrap at narrow widths?", 3)
			m.side.setAnswer("the answer", 76)
			m.side.copyErr = "copy failed: " + strings.Repeat("a clipboard failure that is far too long ", 3)

			view := m.View()
			plain := stripControlSequences(view)
			if !strings.Contains(plain, "Side question") {
				t.Errorf("the title of the side modal is missing:\n%s", plain)
			}
			if !strings.Contains(plain, "╰") || !strings.Contains(plain, "╯") {
				t.Errorf("the bottom border of the side modal is missing:\n%s", plain)
			}
			lines := strings.Split(view, "\n")
			if len(lines) > size.height {
				t.Errorf("the view is %d lines tall, want at most %d", len(lines), size.height)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > size.width {
					t.Errorf("line %d is %d columns wide, want at most %d: %q", i+1, w, size.width, line)
				}
			}

			box := m.sideBox(size.width - 2)
			for i, line := range box {
				if w := lipgloss.Width(line); w > size.width-2 {
					t.Errorf("box line %d is %d columns wide, want at most %d: %q", i+1, w, size.width-2, line)
				}
			}
			if size.width == 24 && len(box) != 12 {
				t.Errorf("the narrow side modal is %d rows tall, want 12:\n%s",
					len(box), strings.Join(box, "\n"))
			}
		})
	}
}

// A /btw prompt while a run is active is noted and starts nothing.
func TestABtwCommandWhileARunIsActiveIsNotAsked(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/btw are we sure?")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.side != nil {
		t.Fatal("the side modal opened while a run is active")
	}
	if cmd != nil {
		t.Fatal("a side question command was returned while a run is active")
	}
	if got := m.input.value(); got != "/btw are we sure?" {
		t.Errorf("the prompt = %q, want it left untouched like the running guard", got)
	}
	if len(m.conv.entries) != 1 || m.conv.entries[0].kind != entryNote {
		t.Fatalf("the conversation entries = %#v, want one note", m.conv.entries)
	}
	if !strings.Contains(m.conv.entries[0].text, "not asked") {
		t.Errorf("the note = %q, want it to say the side question was not asked", m.conv.entries[0].text)
	}
}

// A failed side question is shown in the modal.
func TestASideQuestionErrorIsShownInTheModal(t *testing.T) {
	m := newTestModel(t)
	m.side = newSideState("the question", 5)

	m.Update(sideResultMsg{err: errors.New("the provider is down")})

	if m.side.loading {
		t.Fatal("the modal is still loading after the error")
	}
	box := strings.Join(m.sideBox(80), "\n")
	if !strings.Contains(box, "the provider is down") {
		t.Errorf("the modal does not show the error:\n%s", box)
	}
}

// The prompt hint suggests /btw when the prefix matches it.
func TestThePromptHintSuggestsBtw(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/bt")})

	hint := m.skillHint(80)
	if len(hint) != 1 || !strings.Contains(hint[0], "/btw") {
		t.Fatalf("hint = %v, want /btw suggested", hint)
	}

	m = newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/zz")})
	if hint := m.skillHint(80); len(hint) != 0 {
		t.Errorf("hint = %v, want none for an unmatched prefix", hint)
	}
}

// The help mentions /btw.
func TestTheHelpMentionsBtw(t *testing.T) {
	m := newTestModel(t)
	box := strings.Join(m.helpBox(80), "\n")
	if !strings.Contains(box, "/btw <question>") {
		t.Errorf("the help does not mention /btw <question>:\n%s", box)
	}
}
