package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestParseLoopCommand(t *testing.T) {
	at := time.Date(2026, 12, 21, 15, 4, 5, 0, time.UTC)

	cases := []struct {
		name   string
		text   string
		ok     bool
		action string
		kind   string
		prompt string
		// interval is the interval of an interval loop, if any.
		interval time.Duration
		cron     string
		at       time.Time
		id       string
		errPart  string
	}{
		{
			name: "interval", text: "/loop 5m check the deploy", ok: true, action: "create",
			kind: "interval", prompt: "check the deploy", interval: 5 * time.Minute,
		},
		{
			name: "interval hours", text: "/loop 1h ping", ok: true, action: "create",
			kind: "interval", prompt: "ping", interval: time.Hour,
		},
		{
			name: "self-paced", text: "/loop check the deploy", ok: true, action: "create",
			kind: "selfpaced", prompt: "check the deploy",
		},
		{
			name: "once", text: "/loop once 2026-12-21T15:04:05Z stretch", ok: true, action: "create",
			kind: "once", prompt: "stretch", at: at,
		},
		{
			name: "cron", text: "/loop cron:*/5 ping the service", ok: true, action: "create",
			kind: "cron", prompt: "ping the service", cron: "*/5",
		},
		{
			name: "cron without a prompt", text: "/loop cron:*/5", ok: true, action: "bad",
			errPart: "usage: /loop cron:",
		},
		{
			name: "list", text: "/loop list", ok: true, action: "list",
		},
		{
			name: "stop", text: "/loop stop 3", ok: true, action: "stop", id: "3",
		},
		{
			name: "stop without an id", text: "/loop stop", ok: true, action: "bad",
			errPart: "usage: /loop stop",
		},
		{
			name: "stop with extra words", text: "/loop stop 3 now", ok: true, action: "bad",
			errPart: "usage: /loop stop",
		},
		{
			name: "usage when empty", text: "/loop", ok: true, action: "usage",
		},
		{
			name: "interval without a prompt", text: "/loop 5m", ok: true, action: "bad",
			errPart: "usage: /loop <interval> <prompt>",
		},
		{
			name: "interval below the floor", text: "/loop 2s ping", ok: true, action: "bad",
			errPart: "too short",
		},
		{
			name: "once with a bad time", text: "/loop once tomorrow stretch", ok: true, action: "bad",
			errPart: "RFC3339",
		},
		{
			name: "once without a prompt", text: "/loop once 2026-12-21T15:04:05Z", ok: true, action: "bad",
			errPart: "usage: /loop once",
		},
		{
			name: "another command", text: "/loops", ok: false,
		},
		{
			name: "a plain prompt", text: "check the deploy", ok: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, ok := parseLoopCommand(tc.text)
			if ok != tc.ok {
				t.Fatalf("parseLoopCommand(%q) ok = %v, want %v", tc.text, ok, tc.ok)
			}
			if !ok {
				return
			}
			if cmd.action != tc.action {
				t.Errorf("action = %q, want %q", cmd.action, tc.action)
			}
			if tc.errPart != "" && !strings.Contains(cmd.errMsg, tc.errPart) {
				t.Errorf("errMsg = %q, want it to contain %q", cmd.errMsg, tc.errPart)
			}
			if tc.action != "create" {
				if cmd.id != tc.id {
					t.Errorf("id = %q, want %q", cmd.id, tc.id)
				}
				return
			}
			if cmd.spec.Kind != tc.kind {
				t.Errorf("kind = %q, want %q", cmd.spec.Kind, tc.kind)
			}
			if cmd.spec.Prompt != tc.prompt {
				t.Errorf("prompt = %q, want %q", cmd.spec.Prompt, tc.prompt)
			}
			if cmd.spec.Interval != tc.interval {
				t.Errorf("interval = %s, want %s", cmd.spec.Interval, tc.interval)
			}
			if cmd.spec.Cron != tc.cron {
				t.Errorf("cron = %q, want %q", cmd.spec.Cron, tc.cron)
			}
			if !cmd.spec.At.Equal(tc.at) {
				t.Errorf("at = %s, want %s", cmd.spec.At, tc.at)
			}
		})
	}
}

func TestLoopCommandSchedulesAndStopsThroughTheTab(t *testing.T) {
	m := newTestModel(t)
	var got []LoopSpec
	m.createLoopFn = func(spec LoopSpec) (string, error) {
		got = append(got, spec)
		return "1", nil
	}
	m.deleteLoopFn = func(id string) error {
		if id != "1" {
			return fmt.Errorf("unknown loop %q", id)
		}
		return nil
	}

	sendPrompt(t, m, "/loop 5m check the deploy")
	view := strings.Join(m.conv.render(120, ""), "\n")
	if !strings.Contains(view, "scheduled loop 1 (interval) — /loops to manage") {
		t.Errorf("the scheduled note is missing:\n%s", view)
	}
	if len(got) != 1 || got[0].Kind != "interval" || got[0].Interval != 5*time.Minute || got[0].Prompt != "check the deploy" {
		t.Errorf("created specs = %+v, want one interval loop", got)
	}
	if m.input.value() != "" {
		t.Errorf("the prompt still holds %q after scheduling", m.input.value())
	}
	if m.running {
		t.Error("scheduling a loop raised the running flag")
	}

	sendPrompt(t, m, "/loop stop 1")
	view = strings.Join(m.conv.render(120, ""), "\n")
	if !strings.Contains(view, "stopped loop 1") {
		t.Errorf("the stop note is missing:\n%s", view)
	}

	// An unknown id is reported and does not panic.
	sendPrompt(t, m, "/loop stop 9")
	view = strings.Join(m.conv.render(120, ""), "\n")
	if !strings.Contains(view, "the loop was not stopped: unknown loop") {
		t.Errorf("the stop failure is not noted:\n%s", view)
	}

	// A bad form explains itself and keeps the prompt as typed.
	sendPrompt(t, m, "/loop 2s ping")
	view = strings.Join(m.conv.render(120, ""), "\n")
	if !strings.Contains(view, "too short") {
		t.Errorf("the short-interval note is missing:\n%s", view)
	}
	if m.input.value() != "/loop 2s ping" {
		t.Errorf("the prompt holds %q after a bad form, want it kept", m.input.value())
	}
}

func TestLoopsModalShowsTheLoopsAndDeletesTheSelectedOne(t *testing.T) {
	now := time.Now()
	views := []LoopView{
		{ID: "1", Kind: "interval", Prompt: "check the deploy", Next: now.Add(4*time.Minute + 30*time.Second), Runs: 2, MaxRuns: 100, ExpiresAt: now.Add(29 * 24 * time.Hour)},
		{ID: "2", Kind: "once", Prompt: "stretch", Next: now.Add(-time.Minute), Runs: 0, MaxRuns: 1, ExpiresAt: now.Add(30 * 24 * time.Hour)},
	}
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.loopsFn = func() []LoopView { return views }
	var deleted []string
	m.deleteLoopFn = func(id string) error {
		deleted = append(deleted, id)
		kept := views[:0]
		for _, view := range views {
			if view.ID != id {
				kept = append(kept, view)
			}
		}
		views = kept
		return nil
	}

	sendPrompt(t, m, "/loops")
	if m.loops == nil {
		t.Fatal("the loops modal did not open")
	}
	if m.input.ta.Focused() {
		t.Error("the prompt still has the keyboard while the modal is open")
	}

	box := strings.Join(m.loopsBox(120), "\n")
	for _, want := range []string{
		"Scheduled loops", "1", "interval", "in 4m", "runs 2/100", "check the deploy",
		"2", "once", "overdue", "runs 0/1", "stretch",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the modal does not show %q:\n%s", want, box)
		}
	}
	if view := m.View(); !strings.Contains(view, "Scheduled loops") {
		t.Errorf("the screen does not draw the modal:\n%s", view)
	}

	// Move the selection to the second loop and delete it.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.loops.selectedID != "2" {
		t.Fatalf("the selection = %q, want 2", m.loops.selectedID)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if len(deleted) != 1 || deleted[0] != "2" {
		t.Fatalf("deleted = %v, want [2]", deleted)
	}
	box = strings.Join(m.loopsBox(120), "\n")
	if strings.Contains(box, "stretch") {
		t.Errorf("the deleted loop is still shown:\n%s", box)
	}
	if !strings.Contains(box, "deleted 2") {
		t.Errorf("the modal does not report the delete:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.loops != nil {
		t.Error("escape did not close the loops modal")
	}
}

func TestLoopsModalExplainsAnEmptyList(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.loopsFn = func() []LoopView { return nil }

	sendPrompt(t, m, "/loops")
	if m.loops == nil {
		t.Fatal("the loops modal did not open")
	}
	box := strings.Join(m.loopsBox(120), "\n")
	if !strings.Contains(box, "no scheduled loops") {
		t.Errorf("the empty modal does not explain itself:\n%s", box)
	}
}

func TestStatusLineCountsTheScheduledLoops(t *testing.T) {
	m := newTestModel(t)
	if line := m.statusLine(200); strings.Contains(line, "loops ") {
		t.Errorf("the status line shows loops with none scheduled: %q", line)
	}

	m.loopsFn = func() []LoopView {
		return []LoopView{
			{ID: "1", Kind: "interval", Prompt: "a", Next: time.Now().Add(time.Minute)},
			{ID: "2", Kind: "cron", Prompt: "b", Next: time.Now().Add(time.Hour)},
		}
	}
	if line := m.statusLine(200); !strings.Contains(line, "loops 2") {
		t.Errorf("the status line = %q, want it to show loops 2", line)
	}
}

func TestLoopHintHelpAndCommandNames(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/loop")})
	hint := m.skillHint(120)
	if len(hint) != 1 {
		t.Fatalf("skillHint = %v, want one line", hint)
	}
	for _, want := range []string{"/loop", "/loops"} {
		if !strings.Contains(hint[0], want) {
			t.Errorf("skillHint = %q, want %q suggested", hint[0], want)
		}
	}

	help := strings.Join(m.helpBox(160), "\n")
	for _, want := range []string{"/loop <interval> <prompt>", "/loop list | stop <id>", "/loops"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not list %q:\n%s", want, help)
		}
	}
}
