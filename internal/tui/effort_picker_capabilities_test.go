package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestEffortPickerFromEffortInfo checks that the effort picker and its
// notes follow the resolved EffortInfo of the current model instead of the
// static legacy choices.
func TestEffortPickerFromEffortInfo(t *testing.T) {
	t.Run("picker choices follow the EffortInfo levels", func(t *testing.T) {
		info := EffortInfo{
			Model:         "deepseek/deepseek-flash",
			Levels:        []string{"low", "high", "max"},
			ReasoningKind: "effort",
		}
		var calls []string
		m := featureModel(t, Options{
			Model:      "deepseek/deepseek-flash",
			EffortInfo: func() EffortInfo { return info },
			Effort:     func() string { return "" },
			SetEffort: func(level string) (bool, error) {
				calls = append(calls, level)
				return true, nil
			},
		})

		enterCommand(t, m, "/effort")
		if m.effortPicker == nil {
			t.Fatal("/effort did not open the picker")
		}
		want := []string{"off", "low", "high", "max"}
		if !slices.Equal(m.effortPicker.choices, want) {
			t.Fatalf("picker choices = %v, want %v", m.effortPicker.choices, want)
		}
		if m.effortPicker.selected != 0 {
			t.Errorf("selected = %d, want the off row at 0", m.effortPicker.selected)
		}
		box := strings.Join(m.effortBox(100), "\n")
		for _, choice := range want {
			if !strings.Contains(box, choice) {
				t.Errorf("the picker box does not show %q:\n%s", choice, box)
			}
		}
		for _, absent := range []string{"medium", "xhigh", "minimal", "none"} {
			if strings.Contains(box, absent) {
				t.Errorf("the picker box shows the unavailable level %q:\n%s", absent, box)
			}
		}
		if len(calls) != 0 {
			t.Errorf("opening the picker called SetEffort: %v", calls)
		}
	})

	t.Run("stored effort medium preselects the clamped low", func(t *testing.T) {
		info := EffortInfo{
			Model:         "deepseek/deepseek-flash",
			Levels:        []string{"low", "high", "max"},
			ReasoningKind: "effort",
		}
		stored := "medium"
		var calls []string
		m := featureModel(t, Options{
			Model:      "deepseek/deepseek-flash",
			EffortInfo: func() EffortInfo { return info },
			Effort:     func() string { return stored },
			SetEffort: func(level string) (bool, error) {
				calls = append(calls, level)
				if level == "off" {
					stored = ""
				} else {
					stored = level
				}
				return true, nil
			},
		})

		enterCommand(t, m, "/effort")
		if m.effortPicker == nil {
			t.Fatal("/effort did not open the picker")
		}
		// choices are [off, low, high, max]; medium clamps to low at 1.
		if m.effortPicker.selected != 1 || m.effortPicker.choices[1] != "low" {
			t.Fatalf("selected = %d (%q), want the clamped low row at 1",
				m.effortPicker.selected, m.effortPicker.choices[m.effortPicker.selected])
		}
		if len(calls) != 0 {
			t.Errorf("opening the picker called SetEffort: %v", calls)
		}
		if got := m.effort(); got != "medium" {
			t.Errorf("preselecting changed the stored effort to %q, want medium", got)
		}

		pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if len(calls) != 1 || calls[0] != "low" {
			t.Fatalf("SetEffort calls = %v, want [low]", calls)
		}
		if m.effortPicker != nil {
			t.Error("the picker stayed open after setting the effort")
		}
		if got := m.effort(); got != "low" {
			t.Errorf("stored effort = %q, want low", got)
		}
	})

	t.Run("DefaultEffort preselects high when stored effort is off", func(t *testing.T) {
		info := EffortInfo{
			Model:         "deepseek/deepseek-flash",
			Levels:        []string{"low", "high"},
			ReasoningKind: "effort",
			DefaultEffort: "high",
		}
		stored := ""
		var calls []string
		m := featureModel(t, Options{
			Model:      "deepseek/deepseek-flash",
			EffortInfo: func() EffortInfo { return info },
			Effort:     func() string { return stored },
			SetEffort: func(level string) (bool, error) {
				calls = append(calls, level)
				if level == "off" {
					stored = ""
				} else {
					stored = level
				}
				return true, nil
			},
		})

		enterCommand(t, m, "/effort")
		if m.effortPicker == nil {
			t.Fatal("/effort did not open the picker")
		}
		// choices are [off, low, high]; the default high is at 2.
		if m.effortPicker.selected != 2 || m.effortPicker.choices[2] != "high" {
			t.Fatalf("selected = %d (%q), want the default high row at 2",
				m.effortPicker.selected, m.effortPicker.choices[m.effortPicker.selected])
		}
		if len(calls) != 0 {
			t.Errorf("opening the picker called SetEffort: %v", calls)
		}
		if got := m.effort(); got != "" {
			t.Errorf("preselecting changed the stored effort to %q, want empty", got)
		}

		pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if len(calls) != 1 || calls[0] != "high" {
			t.Fatalf("SetEffort calls = %v, want [high]", calls)
		}
		if got := m.effort(); got != "high" {
			t.Errorf("stored effort = %q, want high", got)
		}
	})

	t.Run("stored effort wins over DefaultEffort", func(t *testing.T) {
		info := EffortInfo{
			Model:         "deepseek/deepseek-flash",
			Levels:        []string{"low", "high"},
			ReasoningKind: "effort",
			DefaultEffort: "high",
		}
		stored := "low"
		var calls []string
		m := featureModel(t, Options{
			Model:      "deepseek/deepseek-flash",
			EffortInfo: func() EffortInfo { return info },
			Effort:     func() string { return stored },
			SetEffort: func(level string) (bool, error) {
				calls = append(calls, level)
				if level == "off" {
					stored = ""
				} else {
					stored = level
				}
				return true, nil
			},
		})

		enterCommand(t, m, "/effort")
		if m.effortPicker == nil {
			t.Fatal("/effort did not open the picker")
		}
		// choices are [off, low, high]; the stored low is at 1, not the
		// default high at 2.
		if m.effortPicker.selected != 1 || m.effortPicker.choices[1] != "low" {
			t.Fatalf("selected = %d (%q), want the stored low row at 1",
				m.effortPicker.selected, m.effortPicker.choices[m.effortPicker.selected])
		}

		pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if len(calls) != 1 || calls[0] != "low" {
			t.Fatalf("SetEffort calls = %v, want [low]", calls)
		}
		if got := m.effort(); got != "low" {
			t.Errorf("stored effort = %q, want low", got)
		}
	})

	t.Run("DefaultEffort above the offered levels is clamped", func(t *testing.T) {
		info := EffortInfo{
			Model:         "deepseek/deepseek-flash",
			Levels:        []string{"low", "high"},
			ReasoningKind: "effort",
			DefaultEffort: "max",
		}
		stored := ""
		var calls []string
		m := featureModel(t, Options{
			Model:      "deepseek/deepseek-flash",
			EffortInfo: func() EffortInfo { return info },
			Effort:     func() string { return stored },
			SetEffort: func(level string) (bool, error) {
				calls = append(calls, level)
				if level == "off" {
					stored = ""
				} else {
					stored = level
				}
				return true, nil
			},
		})

		enterCommand(t, m, "/effort")
		if m.effortPicker == nil {
			t.Fatal("/effort did not open the picker")
		}
		// choices are [off, low, high]; the default max clamps to high at 2.
		if m.effortPicker.selected != 2 || m.effortPicker.choices[2] != "high" {
			t.Fatalf("selected = %d (%q), want the clamped default high row at 2",
				m.effortPicker.selected, m.effortPicker.choices[m.effortPicker.selected])
		}

		pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if len(calls) != 1 || calls[0] != "high" {
			t.Fatalf("SetEffort calls = %v, want [high]", calls)
		}
		if got := m.effort(); got != "high" {
			t.Errorf("stored effort = %q, want high", got)
		}
	})

	t.Run("toggle EffortInfo offers off only", func(t *testing.T) {
		info := EffortInfo{
			Model:         "minimax/MiniMax-M3",
			Levels:        nil,
			ReasoningKind: "toggle",
		}
		var calls []string
		m := featureModel(t, Options{
			Model:      "minimax/MiniMax-M3",
			EffortInfo: func() EffortInfo { return info },
			Effort:     func() string { return "" },
			SetEffort: func(level string) (bool, error) {
				calls = append(calls, level)
				return true, nil
			},
		})

		enterCommand(t, m, "/effort")
		if m.effortPicker == nil {
			t.Fatal("/effort did not open the picker")
		}
		want := []string{"off"}
		if !slices.Equal(m.effortPicker.choices, want) {
			t.Fatalf("picker choices = %v, want %v", m.effortPicker.choices, want)
		}
		if m.effortPicker.selected != 0 {
			t.Errorf("selected = %d, want 0", m.effortPicker.selected)
		}
		box := strings.Join(m.effortBox(100), "\n")
		if !strings.Contains(box, "off (current)") {
			t.Errorf("the picker box does not mark off as current:\n%s", box)
		}
		for _, absent := range []string{"low", "medium", "high", "xhigh", "max"} {
			if strings.Contains(box, absent) {
				t.Errorf("the toggle picker box shows the level %q:\n%s", absent, box)
			}
		}
		if len(calls) != 0 {
			t.Errorf("opening the picker called SetEffort: %v", calls)
		}
	})
}

// TestEffortDirectUnsupportedNoteUsesEffortInfoLevels checks that a refused
// direct /effort names the model-supported levels from EffortInfo.
func TestEffortDirectUnsupportedNoteUsesEffortInfoLevels(t *testing.T) {
	info := EffortInfo{
		Model:         "deepseek/deepseek-flash",
		Levels:        []string{"low", "high", "max"},
		ReasoningKind: "effort",
	}
	var calls []string
	m := featureModel(t, Options{
		Model:      "deepseek/deepseek-flash",
		EffortInfo: func() EffortInfo { return info },
		Effort:     func() string { return "" },
		SetEffort: func(level string) (bool, error) {
			calls = append(calls, level)
			return false, nil
		},
	})

	enterCommand(t, m, "/effort minimal")
	if len(calls) != 1 || calls[0] != "minimal" {
		t.Fatalf("SetEffort calls = %v, want [minimal]", calls)
	}
	// The view wraps long notes, so compare the note with whitespace
	// collapsed instead of against a single physical line.
	view := strings.Join(strings.Fields(m.View()), " ")
	want := "effort minimal is not supported by deepseek/deepseek-flash (supported: low, high, max, or off)"
	if !strings.Contains(view, want) {
		t.Errorf("the view does not carry the unsupported effort note %q:\n%s", want, view)
	}
}
