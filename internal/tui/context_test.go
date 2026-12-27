package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestContextPickerOpensWithAutoAndPresets(t *testing.T) {
	m := featureModel(t, Options{
		ContextWindow:    1_000_000,
		SetContextWindow: func(int) (int, int, error) { return 1_000_000, 0, nil },
		ContextOverride:  func() int { return 0 },
	})

	enterCommand(t, m, "/context")
	if m.contextPicker == nil {
		t.Fatal("/context did not open the picker")
	}
	box := strings.Join(m.contextBox(120), "\n")
	for _, want := range []string{
		"auto (resolved 1M) (current)",
		"32k",
		"64k",
		"128k",
		"200k",
		"256k",
		"512k",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the picker box does not contain %q:\n%s", want, box)
		}
	}
	if got := m.contextPicker.selected; got != 0 {
		t.Errorf("selected = %d, want auto at 0", got)
	}
}

func TestContextPickerSelectsPreset(t *testing.T) {
	var calls []int
	m := featureModel(t, Options{
		ContextWindow: 1_000_000,
		SetContextWindow: func(tokens int) (int, int, error) {
			calls = append(calls, tokens)
			return tokens, tokens, nil
		},
		ContextOverride: func() int { return 0 },
	})

	enterCommand(t, m, "/context")
	if m.contextPicker == nil {
		t.Fatal("/context did not open the picker")
	}
	pressKey(m, tea.KeyMsg{Type: tea.KeyDown})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})

	if len(calls) != 1 || calls[0] != 32_000 {
		t.Fatalf("SetContextWindow calls = %v, want [32000]", calls)
	}
	if m.contextPicker != nil {
		t.Error("the picker stayed open after setting the context window")
	}
	if m.contextWindow != 32_000 || m.contextOverride != 32_000 {
		t.Errorf("window/override = %d/%d, want 32000/32000", m.contextWindow, m.contextOverride)
	}
	view := m.View()
	if !strings.Contains(view, "context window set to 32k (override)") {
		t.Errorf("the view does not report the override:\n%s", view)
	}
}

func TestContextAutoClearsTheOverride(t *testing.T) {
	var calls []int
	override := 32_000
	effective := 32_000
	m := featureModel(t, Options{
		ContextWindow: 32_000,
		SetContextWindow: func(tokens int) (int, int, error) {
			calls = append(calls, tokens)
			if tokens == 0 {
				override = 0
				effective = 1_000_000
			} else {
				override = tokens
				effective = tokens
			}
			return effective, override, nil
		},
		ContextOverride: func() int { return override },
	})

	enterCommand(t, m, "/context auto")
	if len(calls) != 1 || calls[0] != 0 {
		t.Fatalf("SetContextWindow calls = %v, want [0]", calls)
	}
	if m.contextWindow != 1_000_000 || m.contextOverride != 0 {
		t.Errorf("window/override = %d/%d, want 1000000/0", m.contextWindow, m.contextOverride)
	}
	if !strings.Contains(m.View(), "context window auto (1M)") {
		t.Errorf("the view does not report auto:\n%s", m.View())
	}
}

func TestContextDirectSetsTokens(t *testing.T) {
	var calls []int
	m := featureModel(t, Options{
		SetContextWindow: func(tokens int) (int, int, error) {
			calls = append(calls, tokens)
			return tokens, tokens, nil
		},
		ContextOverride: func() int { return 0 },
	})

	enterCommand(t, m, "/context 50000")
	if len(calls) != 1 || calls[0] != 50_000 {
		t.Fatalf("SetContextWindow calls = %v, want [50000]", calls)
	}
	if m.contextWindow != 50_000 || m.contextOverride != 50_000 {
		t.Errorf("window/override = %d/%d, want 50000/50000", m.contextWindow, m.contextOverride)
	}
	if !strings.Contains(m.View(), "context window set to 50k (override)") {
		t.Errorf("the view does not report the override:\n%s", m.View())
	}
}

func TestContextDirectAcceptsSuffixes(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want int
	}{
		{"128k", 128_000},
		{"512K", 512_000},
		{"1M", 1_000_000},
		{"1m", 1_000_000},
		{"131072", 131_072},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			var calls []int
			m := featureModel(t, Options{
				SetContextWindow: func(tokens int) (int, int, error) {
					calls = append(calls, tokens)
					return tokens, tokens, nil
				},
				ContextOverride: func() int { return 0 },
			})

			enterCommand(t, m, "/context "+tc.arg)
			if len(calls) != 1 || calls[0] != tc.want {
				t.Fatalf("SetContextWindow calls = %v, want [%d]", calls, tc.want)
			}
		})
	}
}

func TestParseContextTokensRejectsOverflow(t *testing.T) {
	huge := strings.Repeat("9", 30)
	for _, text := range []string{huge, huge + "k", huge + "m"} {
		if got, ok := parseContextTokens(text); ok {
			t.Errorf("parseContextTokens(%q) = %d, want rejected as invalid", text, got)
		}
	}
}

func TestContextInvalidArgumentsShowUsage(t *testing.T) {
	called := false
	m := featureModel(t, Options{
		SetContextWindow: func(int) (int, int, error) {
			called = true
			return 0, 0, nil
		},
		ContextOverride: func() int { return 0 },
	})

	for _, command := range []string{"/context banana", "/context 0", "/context -5", "/context k", "/context 1.5M"} {
		t.Run(command, func(t *testing.T) {
			m.input.reset()
			enterCommand(t, m, command)
			if called {
				t.Fatal("SetContextWindow was called for an invalid argument")
			}
			view := m.View()
			if !strings.Contains(view, "usage: /context [auto|<tokens>[k|m]]") {
				t.Errorf("the view does not carry the usage note:\n%s", view)
			}
		})
	}
}

func TestContextRefusesWhileBusy(t *testing.T) {
	called := false
	m := featureModel(t, Options{
		SetContextWindow: func(int) (int, int, error) {
			called = true
			return 0, 0, nil
		},
		ContextOverride: func() int { return 0 },
	})
	m.running = true

	enterCommand(t, m, "/context")
	if m.contextPicker != nil {
		t.Error("the context picker opened while a request was running")
	}
	if !strings.Contains(m.View(), "finish the current request first") {
		t.Errorf("the view does not carry the guard note:\n%s", m.View())
	}

	m.input.reset()
	enterCommand(t, m, "/context 50000")
	if called {
		t.Error("SetContextWindow ran while a request was running")
	}
	if !strings.Contains(m.View(), "finish the current request first") {
		t.Errorf("the view does not carry the guard note:\n%s", m.View())
	}
}

func TestContextUnavailableWithoutSetter(t *testing.T) {
	m := featureModel(t, Options{})

	enterCommand(t, m, "/context")
	if m.contextPicker != nil {
		t.Error("the picker opened without a context setter")
	}
	if !strings.Contains(m.View(), "context window is not available in this session") {
		t.Errorf("the view does not carry the unavailable note:\n%s", m.View())
	}
}

func TestModelsRowMarksContextOverride(t *testing.T) {
	m := featureModel(t, Options{
		ModelList:       sampleModels,
		ContextOverride: func() int { return 128_000 },
	})
	if m.contextOverride != 128_000 {
		t.Fatalf("context override = %d, want 128000 from the options", m.contextOverride)
	}
	m.contextWindow = 128_000

	enterCommand(t, m, "/models")
	if m.models == nil {
		t.Fatal("/models did not open the picker")
	}
	box := strings.Join(m.modelsBox(160), "\n")
	if !strings.Contains(box, "(current) (override)") {
		t.Errorf("the current row does not carry the override marker:\n%s", box)
	}
	if !strings.Contains(box, "[config 128k]") {
		t.Errorf("the current row does not show the override window:\n%s", box)
	}
}

func TestUsageShowsContextOverrideMarker(t *testing.T) {
	t.Run("measured", func(t *testing.T) {
		m := newTestModel(t)
		m.sessionUsageFn = func() []ModelUsageView { return nil }
		m.contextWindow = 128_000
		m.contextOverride = 128_000
		m.contextTokens = 45_000

		sendPrompt(t, m, "/usage")
		if m.usageModal == nil {
			t.Fatal("the usage modal did not open")
		}
		box := strings.Join(m.usageBox(120), "\n")
		if !strings.Contains(box, "context: 45k/128k (35%) (override)") {
			t.Errorf("the usage modal does not mark the override:\n%s", box)
		}
	})

	t.Run("unmeasured", func(t *testing.T) {
		m := newTestModel(t)
		m.sessionUsageFn = func() []ModelUsageView { return nil }
		m.contextWindow = 128_000
		m.contextOverride = 128_000
		m.contextUnmeasured = true

		sendPrompt(t, m, "/usage")
		if m.usageModal == nil {
			t.Fatal("the usage modal did not open")
		}
		box := strings.Join(m.usageBox(120), "\n")
		if !strings.Contains(box, "context: ?/128k (override)") {
			t.Errorf("the usage modal does not mark the unmeasured override:\n%s", box)
		}
	})
}

func TestContextUsesTheActiveTabsSetter(t *testing.T) {
	var callsA, callsB []int
	m := featureModel(t, Options{
		ContextWindow: 1_000_000,
		SetContextWindow: func(tokens int) (int, int, error) {
			callsA = append(callsA, tokens)
			return tokens, tokens, nil
		},
		ContextOverride: func() int { return 0 },
	})
	two := m.newOpenedTab(&OpenedSession{
		Loop:          newTestLoop(),
		SessionID:     "two",
		Title:         "two",
		WorkDir:       "/work/two",
		ContextWindow: 200_000,
		SetContextWindow: func(tokens int) (int, int, error) {
			callsB = append(callsB, tokens)
			return tokens, tokens, nil
		},
		ContextOverride: func() int { return 0 },
	}, "two")
	m.tabs = append(m.tabs, two)
	t.Cleanup(func() {
		m.stop()
		m.waitForAllRuns(2 * time.Second)
	})
	m.activateTab(1)
	if m.active != 1 {
		t.Fatalf("active = %d, want the opened tab", m.active)
	}

	enterCommand(t, m, "/context 64000")
	if len(callsB) != 1 || callsB[0] != 64_000 {
		t.Fatalf("opened tab SetContextWindow calls = %v, want [64000]", callsB)
	}
	if len(callsA) != 0 {
		t.Errorf("the first tab's SetContextWindow was called: %v", callsA)
	}
	if two.contextWindow != 64_000 {
		t.Errorf("opened tab context window = %d, want 64000", two.contextWindow)
	}

	m.activateTab(0)
	if m.active != 0 {
		t.Fatalf("active = %d, want the first tab", m.active)
	}
	enterCommand(t, m, "/context 128000")
	if len(callsA) != 1 || callsA[0] != 128_000 {
		t.Fatalf("first tab SetContextWindow calls = %v, want [128000]", callsA)
	}
	if len(callsB) != 1 {
		t.Errorf("the opened tab's SetContextWindow was called again: %v", callsB)
	}
	if m.contextWindow != 128_000 {
		t.Errorf("first tab context window = %d, want 128000", m.contextWindow)
	}
}

func TestStatusLineMarksContextOverride(t *testing.T) {
	m := newTestModel(t)
	m.contextWindow = 128_000
	m.contextOverride = 128_000
	m.contextTokens = 53_760

	line := m.statusLine(160)
	if !strings.Contains(line, "42% ctx (override)") {
		t.Errorf("the status line = %q, want the override marker", line)
	}
}
