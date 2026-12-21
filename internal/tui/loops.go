// The scheduled loops: /loop, /loops and the modal of the schedules.
//
// /loop asks the session to repeat a prompt later: on a fixed interval, on
// a cron expression, once at a given time, or self-paced until the work it
// watches is done. The modal lists the loops that exist — their kind, when
// they fire next, how many runs they have had and when they expire — and
// lets the user delete one. A loop the user cannot see is a loop the user
// cannot stop, and a loop is a token-burning machine with the user's
// credentials attached.
//
// The modal refreshes when it opens and after a delete. It does not poll:
// the list of loops changes only when the user or the model changes it, and
// the status bar carries the count between openings.

package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// minLoopInterval is the shortest interval /loop accepts. The scheduler
// enforces the same floor: the parser only classifies the first token, and
// a duration below the floor is a mistake of the user worth saying out loud
// before the loop reaches the scheduler.
const minLoopInterval = 5 * time.Second

// LoopView is one scheduled loop as the /loops modal shows it.
type LoopView struct {
	// ID is the identifier of the loop, as loop_create returned it.
	ID string

	// Kind is one of interval, once, cron or selfpaced.
	Kind string

	// Prompt is the prompt the loop re-enters with.
	Prompt string

	// Next is when the loop fires next.
	Next time.Time

	// Runs is how many times the loop has fired.
	Runs int

	// MaxRuns is the cap on the firings.
	MaxRuns int

	// ExpiresAt is when the loop expires and is dropped.
	ExpiresAt time.Time
}

// LoopSpec is a scheduled loop the user asked for with /loop.
type LoopSpec struct {
	// Kind is one of interval, once, cron or selfpaced.
	Kind string

	// Prompt is the prompt the loop re-enters with.
	Prompt string

	// Interval is the fixed spacing of an interval loop.
	Interval time.Duration

	// Cron is the expression of a cron loop.
	Cron string

	// At is the time of a one-shot reminder.
	At time.Time
}

// loopsState is what the modal of the scheduled loops shows.
type loopsState struct {
	// views are the loops as they were last read.
	views []LoopView

	// selectedID is the loop of the selected row. The selection follows
	// the loop across refreshes.
	selectedID string

	// status is the last outcome of a delete.
	status    string
	statusErr bool
}

// setStatus records the outcome of an action.
func (s *loopsState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// ensureSelection keeps the selection on an existing loop, or selects the
// first row when the selected loop is gone.
func (s *loopsState) ensureSelection() {
	if len(s.views) == 0 {
		s.selectedID = ""
		return
	}
	for _, view := range s.views {
		if view.ID == s.selectedID {
			return
		}
	}
	s.selectedID = s.views[0].ID
}

// move moves the selection by delta rows, wrapping at both ends.
func (s *loopsState) move(delta int) {
	if len(s.views) == 0 || delta == 0 {
		return
	}
	index := 0
	for i, view := range s.views {
		if view.ID == s.selectedID {
			index = i
			break
		}
	}
	n := len(s.views)
	index = ((index+delta)%n + n) % n
	s.selectedID = s.views[index].ID
	s.setStatus("", false)
}

// loopCommand is what a /loop prompt asks for.
type loopCommand struct {
	// action is create, list, stop, usage or bad.
	action string

	// spec is the loop to create.
	spec LoopSpec

	// id is the loop to stop.
	id string

	// errMsg is what a bad form tells the user.
	errMsg string
}

// parseLoopsCommand reports whether a prompt is the /loops command.
func parseLoopsCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "loops"
}

// parseLoopCommand parses a /loop prompt.
//
//	/loop <interval> <prompt>      repeat every interval (>= 5s)
//	/loop cron:<expr> <prompt>     repeat on a cron expression (one token here;
//	                               loop_create takes the full five fields)
//	/loop once <RFC3339> <prompt>  one-shot reminder
//	/loop <prompt>                 self-paced loop
//	/loop list                     open the loops modal
//	/loop stop <id>                cancel a loop
//
// ok is false when the prompt is another command. A form the parser cannot
// use still returns ok true with the reason in errMsg, so the caller shows
// the usage and keeps the prompt as it was.
func parseLoopCommand(text string) (loopCommand, bool) {
	name, args, ok := skills.ParseCommand(text)
	if !ok || name != "loop" {
		return loopCommand{}, false
	}
	args = strings.TrimSpace(args)
	if args == "" {
		return loopCommand{action: "usage"}, true
	}

	fields := strings.Fields(args)
	switch {
	case args == "list":
		return loopCommand{action: "list"}, true

	case fields[0] == "stop":
		if len(fields) != 2 {
			return loopCommand{action: "bad", errMsg: "usage: /loop stop <id>"}, true
		}
		return loopCommand{action: "stop", id: fields[1]}, true

	case fields[0] == "once":
		if len(fields) < 3 {
			return loopCommand{action: "bad", errMsg: "usage: /loop once <RFC3339> <prompt>"}, true
		}
		at, err := time.Parse(time.RFC3339, fields[1])
		if err != nil {
			return loopCommand{
				action: "bad",
				errMsg: fmt.Sprintf("invalid time %q: want RFC3339, e.g. 2026-12-21T15:04:05Z", fields[1]),
			}, true
		}
		prompt := restAfterToken(args, fields[0], fields[1])
		if prompt == "" {
			return loopCommand{action: "bad", errMsg: "usage: /loop once <RFC3339> <prompt>"}, true
		}
		return loopCommand{
			action: "create",
			spec:   LoopSpec{Kind: "once", Prompt: prompt, At: at},
		}, true

	case strings.HasPrefix(fields[0], "cron:"):
		expr := strings.TrimPrefix(fields[0], "cron:")
		prompt := restAfterToken(args, fields[0])
		if expr == "" || prompt == "" {
			return loopCommand{
				action: "bad",
				errMsg: "usage: /loop cron:<expr> <prompt> (the expression is one token here; loop_create takes the full five fields)",
			}, true
		}
		return loopCommand{
			action: "create",
			spec:   LoopSpec{Kind: "cron", Prompt: prompt, Cron: expr},
		}, true
	}

	if interval, err := time.ParseDuration(fields[0]); err == nil {
		if interval < minLoopInterval {
			return loopCommand{
				action: "bad",
				errMsg: fmt.Sprintf("interval %s is too short: the minimum is %s", interval, minLoopInterval),
			}, true
		}
		prompt := restAfterToken(args, fields[0])
		if prompt == "" {
			return loopCommand{action: "bad", errMsg: "usage: /loop <interval> <prompt>"}, true
		}
		return loopCommand{
			action: "create",
			spec:   LoopSpec{Kind: "interval", Prompt: prompt, Interval: interval},
		}, true
	}

	// The first token is not a duration: a self-paced loop on the whole
	// rest of the prompt.
	return loopCommand{
		action: "create",
		spec:   LoopSpec{Kind: "selfpaced", Prompt: args},
	}, true
}

// restAfterToken returns the part of args after the tokens it names, in
// order, with the whitespace trimmed. It reports "" when a token is not the
// next one, which cannot happen for the fields of a split.
func restAfterToken(args string, tokens ...string) string {
	rest := strings.TrimSpace(args)
	for _, token := range tokens {
		if !strings.HasPrefix(rest, token) {
			return ""
		}
		rest = strings.TrimSpace(strings.TrimPrefix(rest, token))
	}
	return rest
}

// runLoop runs a /loop command.
func (m *model) runLoop(cmd loopCommand) (tea.Model, tea.Cmd) {
	t := m.tab
	switch cmd.action {
	case "usage":
		m.conv.addNote("usage: /loop <interval> <prompt> | /loop <prompt> (self-paced) | " +
			"/loop cron:<expr> <prompt> | /loop once <RFC3339> <prompt> | /loop list | /loop stop <id>")
		m.scroll = 0
		return m, nil

	case "bad":
		m.conv.addNote(cmd.errMsg)
		m.scroll = 0
		return m, nil

	case "list":
		return m.openLoops()

	case "stop":
		m.input.pushHistory(m.input.value())
		m.input.reset()
		if t == nil || t.deleteLoopFn == nil {
			m.conv.addNote("the loop was not stopped: scheduled loops are not available in this session")
			m.scroll = 0
			return m, nil
		}
		if err := t.deleteLoopFn(cmd.id); err != nil {
			m.conv.addNote(fmt.Sprintf("the loop was not stopped: %v", err))
			m.scroll = 0
			return m, nil
		}
		m.conv.addNote(fmt.Sprintf("stopped loop %s", cmd.id))
		m.scroll = 0
		return m, nil

	case "create":
		if t == nil || t.createLoopFn == nil {
			m.conv.addNote("the loop was not scheduled: scheduled loops are not available in this session")
			m.scroll = 0
			return m, nil
		}
		m.input.pushHistory(m.input.value())
		m.input.reset()
		id, err := t.createLoopFn(cmd.spec)
		if err != nil {
			m.conv.addNote(fmt.Sprintf("the loop was not scheduled: %v", err))
			m.scroll = 0
			return m, nil
		}
		m.conv.addNote(fmt.Sprintf("scheduled loop %s (%s) — /loops to manage", id, cmd.spec.Kind))
		m.scroll = 0
		return m, nil
	}
	return m, nil
}

// openLoops opens the modal of the scheduled loops for the active tab.
func (m *model) openLoops() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.loopsFn == nil {
		m.conv.addNote("the loops panel was not opened: scheduled loops are not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &loopsState{views: t.loopsFn()}
	state.ensureSelection()
	m.loops = state
	m.input.blur()
	return m, nil
}

// refreshLoops re-reads the loops of the session for the open modal.
func (m *model) refreshLoops() {
	state := m.loops
	if state == nil {
		return
	}
	if t := m.tab; t != nil && t.loopsFn != nil {
		state.views = t.loopsFn()
	}
	state.ensureSelection()
}

// handleLoopsKey handles the keys of the loops modal.
func (m *model) handleLoopsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.loops
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "ctrl+c":
		m.stop()
		return m, tea.Quit
	case "esc":
		m.loops = nil
		return m, m.input.focus()
	case "up":
		state.move(-1)
	case "down":
		state.move(1)
	case "d":
		m.deleteSelectedLoop(state)
	}
	return m, nil
}

// deleteSelectedLoop deletes the selected loop and refreshes the list.
func (m *model) deleteSelectedLoop(state *loopsState) {
	if state == nil {
		return
	}
	id := state.selectedID
	if id == "" {
		return
	}
	t := m.tab
	if t == nil || t.deleteLoopFn == nil {
		state.setStatus("delete is not available in this session", true)
		return
	}
	if err := t.deleteLoopFn(id); err != nil {
		state.setStatus(fmt.Sprintf("delete failed: %v", err), true)
		return
	}
	state.setStatus("deleted "+id, false)
	m.refreshLoops()
}

// loopsBodyHeight is how many rows the modal may use.
func (m *model) loopsBodyHeight() int {
	height := m.availableHeight() - 8
	if height < 1 {
		height = 1
	}
	return height
}

// loopsBox renders the modal of the scheduled loops.
func (m *model) loopsBox(width int) []string {
	state := m.loops
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render(truncateEnd("Scheduled loops", contentWidth))}
	content = append(content, "")

	if len(state.views) == 0 {
		content = append(content, m.theme.dim.Render(truncateEnd(
			"no scheduled loops — add one with /loop <interval> <prompt>, or let the model call loop_create",
			contentWidth)))
	} else {
		now := time.Now()
		lines := make([]string, len(state.views))
		selectedLine := 0
		for i, view := range state.views {
			marker := "  "
			style := m.theme.assistant
			if view.ID == state.selectedID {
				marker = "> "
				style = m.theme.accent
				selectedLine = i
			}
			line := fmt.Sprintf("%s%s  %s  next %s  runs %d/%d  expires %s  %s",
				marker,
				stripControlSequences(view.ID),
				stripControlSequences(view.Kind),
				relativeWhen(now, view.Next),
				view.Runs,
				view.MaxRuns,
				relativeWhen(now, view.ExpiresAt),
				stripControlSequences(firstLine(view.Prompt)),
			)
			lines[i] = style.Render(truncateEnd(line, contentWidth))
		}

		height := m.loopsBodyHeight()
		if len(lines) > height {
			start := 0
			if selectedLine >= height {
				start = selectedLine - height + 1
			}
			if start+height > len(lines) {
				start = len(lines) - height
			}
			lines = lines[start : start+height]
			lines = append(lines, m.theme.dim.Render(truncateEnd(
				fmt.Sprintf("lines %d–%d of %d", start+1, start+height, len(state.views)), contentWidth)))
		}
		content = append(content, lines...)
	}
	content = append(content, "")

	if state.status != "" {
		style := m.theme.dim
		if state.statusErr {
			style = m.theme.failure
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content,
		m.theme.accent.Render("[esc]")+" "+m.theme.dim.Render("close")+"   "+
			m.theme.accent.Render("[up/down]")+" "+m.theme.dim.Render("select")+"   "+
			m.theme.accent.Render("[d]")+" "+m.theme.dim.Render("delete loop"))

	return boxLines(m.theme.box, content, width)
}

// relativeWhen renders a time relative to now: "in 4m" or "overdue". A
// zero time renders as a dash: the loop has no next run to speak of.
func relativeWhen(now, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := t.Sub(now)
	if d <= 0 {
		return "overdue"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("in %ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("in %dh%dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	default:
		return fmt.Sprintf("in %dd%dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
	}
}
