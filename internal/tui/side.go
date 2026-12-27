// The modal of a side question.
//
// A side question is asked with /btw and answered from the context of the
// session. The modal shows the question, the answer, and the keys to copy
// it or dismiss it. Nothing of the exchange enters the conversation or the
// transcript: the aside is not a turn.

package tui

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// sideResultMsg carries the answer of a side question back to the modal.
type sideResultMsg struct {
	// id names the modal the call belongs to, so a result that arrives
	// after its modal was dismissed never lands on the next one.
	id     int
	answer string
	err    error
}

// sideState is what the modal of a side question shows.
type sideState struct {
	// id is the identity of this modal, unique within the session.
	id int

	// question is what the user asked.
	question string

	// answer is the answer of the model as it was returned.
	answer string

	// lines are the wrapped lines of the answer.
	lines []string

	// scroll is the first line that is shown.
	scroll int

	// height is how many lines of the answer fit.
	height int

	// loading reports whether the model is still being asked.
	loading bool

	// err is the error of the call, if it failed.
	err string

	// copied reports that the answer reached the clipboard.
	copied bool

	// copyErr is why the copy failed.
	copyErr string

	// cancel cancels the call in flight.
	cancel context.CancelFunc
}

// newSideState opens the modal in the loading state for a question.
func newSideState(question string, height int) *sideState {
	return &sideState{question: question, height: height, loading: true}
}

// setAnswer fills the modal with the answer of the model.
func (s *sideState) setAnswer(answer string, width int) {
	s.loading = false
	s.answer = answer
	s.err = ""
	s.scroll = 0
	s.lines = wrapText(stripControlSequences(answer), width)
}

// setError reports that the call failed.
func (s *sideState) setError(err error) {
	s.loading = false
	if err != nil {
		s.err = err.Error()
	}
}

// visible returns the lines of the answer that fit in the modal.
func (s *sideState) visible() []string {
	if s.height < 1 {
		return nil
	}

	end := s.scroll + s.height
	if end > len(s.lines) {
		end = len(s.lines)
	}
	if s.scroll > end {
		return nil
	}
	return s.lines[s.scroll:end]
}

// scrollBy moves through the answer.
func (s *sideState) scrollBy(delta int) {
	s.scroll += delta

	if s.scroll > len(s.lines)-1 {
		s.scroll = len(s.lines) - 1
	}
	if s.scroll < 0 {
		s.scroll = 0
	}
}

// atEnd reports whether the whole answer is on the screen.
func (s *sideState) atEnd() bool {
	return s.scroll+s.height >= len(s.lines)
}

// sideHeight is how many lines of the answer the modal shows.
func (m *model) sideHeight() int {
	height := m.height - 12
	if height < 3 {
		height = 3
	}
	return height
}

// parseSideQuestion reports whether a prompt is a /btw command and returns
// the question that follows it.
func parseSideQuestion(text string) (string, bool) {
	name, args, ok := skills.ParseCommand(text)
	if !ok || name != "btw" {
		return "", false
	}
	return args, true
}

// askSide starts a side question: the prompt is cleared, the question goes
// to the prompt history, and the modal opens in the loading state while the
// loop answers from the context. Nothing enters the conversation, and the
// main run flag is not raised: an aside is not a turn.
func (m *model) askSide(question string) (tea.Model, tea.Cmd) {
	text := m.input.value()

	if m.running || m.loopBusy() {
		// One request at a time: the aside waits for the run to end, the
		// same way a second request does. A scheduled run is a turn of the
		// loop too, even though it never raises the running flag.
		m.conv.addNote("the side question was not asked: a request is running")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(text)
	m.input.reset()

	ctx, cancel := context.WithCancel(m.ctx)
	m.sideSeq++
	state := newSideState(strings.TrimSpace(question), m.sideHeight())
	state.id = m.sideSeq
	state.cancel = cancel
	m.side = state
	m.input.blur()

	loop := m.loop
	id := state.id
	return m, func() tea.Msg {
		answer, err := loop.SideQuestion(ctx, question)
		return sideResultMsg{id: id, answer: answer, err: err}
	}
}

// sideBox renders the modal of a side question.
func (m *model) sideBox(width int) []string {
	state := m.side
	if state == nil {
		return nil
	}

	contentWidth := boxContentWidth(width)
	content := []string{m.theme.boxTitle.Render(truncateEnd("Side question", contentWidth))}
	for _, line := range wrapText(stripControlSequences(state.question), contentWidth) {
		content = append(content, m.theme.dim.Render(line))
	}
	content = append(content, "")

	switch {
	case state.loading:
		content = append(content, m.theme.dim.Render(truncateEnd("… asking", contentWidth)))
	case state.err != "":
		for _, line := range wrapText(stripControlSequences(state.err), contentWidth) {
			content = append(content, m.theme.errText.Render(line))
		}
	default:
		for _, line := range state.visible() {
			content = append(content, m.theme.assistant.Render(line))
		}
		if !state.atEnd() {
			remaining := len(state.lines) - state.scroll - state.height
			if remaining < 0 {
				remaining = 0
			}
			content = append(content, m.theme.dim.Render(truncateEnd(fmt.Sprintf("… %d more lines", remaining), contentWidth)))
		}
	}

	if state.copied {
		content = append(content, m.theme.success.Render(truncateEnd("copied to clipboard", contentWidth)))
	}
	if state.copyErr != "" {
		content = append(content, m.theme.errText.Render(truncateEnd(stripControlSequences(state.copyErr), contentWidth)))
	}

	content = append(content, "")
	content = append(content,
		m.footerStyle(truncateEnd(
			"[esc/enter/q] dismiss   [c] copy   [up/down/pgup/pgdn] scroll", contentWidth)))

	return boxLines(m.theme.box, content, width)
}

// handleSideKey handles the keys of the modal of a side question.
//
// The modal owns the keyboard while it is open: escape dismisses the aside
// instead of quitting, and the copy and scroll keys work on the answer.
func (m *model) handleSideKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.side
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc", "enter", "q":
		if state.cancel != nil {
			state.cancel()
		}
		m.side = nil
		return m, m.input.focus()

	case "c":
		if state.answer == "" {
			return m, nil
		}
		if err := m.copyText(state.answer); err != nil {
			state.copied = false
			state.copyErr = fmt.Sprintf("copy failed: %v", err)
		} else {
			state.copied = true
			state.copyErr = ""
		}
		return m, nil

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "pgup":
		state.scrollBy(-state.height)
		return m, nil
	case "pgdown":
		state.scrollBy(state.height)
		return m, nil
	case "up":
		state.scrollBy(-1)
		return m, nil
	case "down":
		state.scrollBy(1)
		return m, nil
	default:
		return m, nil
	}
}

// copyToClipboard copies text to the system clipboard with the command of
// the platform. It is the default of the copy seam of the model.
func copyToClipboard(text string) error {
	cmd, err := clipboardCommand()
	if err != nil {
		return err
	}
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copy to clipboard: %w", err)
	}
	return nil
}

// clipboardCommand returns the command that writes stdin to the clipboard
// of the platform.
func clipboardCommand() (*exec.Cmd, error) {
	switch runtime.GOOS {
	case "windows":
		path, err := exec.LookPath("clip")
		if err != nil {
			return nil, fmt.Errorf("clipboard: clip not found: %w", err)
		}
		return exec.Command(path), nil

	case "darwin":
		path, err := exec.LookPath("pbcopy")
		if err != nil {
			return nil, fmt.Errorf("clipboard: pbcopy not found: %w", err)
		}
		return exec.Command(path), nil

	default:
		// Linux and the other Unix-likes: the first of the clipboard
		// commands that is installed.
		candidates := []struct {
			name string
			args []string
		}{
			{name: "wl-copy"},
			{name: "xclip", args: []string{"-selection", "clipboard"}},
			{name: "xsel", args: []string{"--clipboard", "--input"}},
		}
		for _, candidate := range candidates {
			path, err := exec.LookPath(candidate.name)
			if err != nil {
				continue
			}
			return exec.Command(path, candidate.args...), nil
		}
		return nil, fmt.Errorf("clipboard: no clipboard command found (tried wl-copy, xclip, xsel)")
	}
}
