package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestDoctorModalShowsLoadingThenResults(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.doctorFn = func(context.Context) []DoctorCheck {
		return []DoctorCheck{
			{Status: DoctorOK, Name: "config", Detail: "loaded"},
			{Status: DoctorWarn, Name: "provider local key", Detail: "no key (auth none)"},
			{Status: DoctorFail, Name: "provider anthropic key", Detail: "set ANTHROPIC_API_KEY or paste one with /connect"},
		}
	}

	cmd := sendPrompt(t, m, "/doctor")
	if m.doctor == nil {
		t.Fatal("the doctor modal did not open")
	}
	if !m.doctor.loading {
		t.Fatal("the doctor modal is not in the loading state")
	}
	loading := strings.Join(m.doctorBox(120), "\n")
	if !strings.Contains(loading, "checking… (providers, MCP)") {
		t.Errorf("the loading state is not shown:\n%s", loading)
	}

	if cmd == nil {
		t.Fatal("opening the doctor modal returned no command")
	}
	msg := cmd()
	result, ok := msg.(doctorResultMsg)
	if !ok {
		t.Fatalf("the doctor command returned %T, want doctorResultMsg", msg)
	}
	m.Update(result)

	if m.doctor.loading {
		t.Error("the doctor modal is still loading after the result")
	}
	box := strings.Join(m.doctorBox(120), "\n")
	for _, want := range []string{
		"Doctor",
		"✓ config: loaded",
		"! provider local key: no key (auth none)",
		"✗ provider anthropic key: set ANTHROPIC_API_KEY",
		"[esc]",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the doctor modal does not show %q:\n%s", want, box)
		}
	}

	view := m.View()
	if !strings.Contains(view, "✓ config: loaded") {
		t.Errorf("the screen does not draw the doctor modal:\n%s", view)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.doctor != nil {
		t.Error("escape did not close the doctor modal")
	}
}

func TestDoctorModalUnavailable(t *testing.T) {
	m := newTestModel(t)
	sendPrompt(t, m, "/doctor")
	if m.doctor != nil {
		t.Fatal("the doctor modal opened without a doctor function")
	}
	view := strings.Join(m.conv.render(100, ""), "\n")
	if !strings.Contains(view, "doctor is not available") {
		t.Errorf("the refusal is not noted:\n%s", view)
	}
}

func TestDoctorResultAfterCloseIsIgnored(t *testing.T) {
	m := newTestModel(t)
	m.Update(doctorResultMsg{checks: []DoctorCheck{{Status: DoctorOK, Name: "config", Detail: "loaded"}}})
	if m.doctor != nil {
		t.Fatal("a late result opened a closed doctor modal")
	}
}
