package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
)

func TestThinkingEntryIsHiddenUntilToggled(t *testing.T) {
	m := newTestModel(t)
	m.conv.addThinking("the reasoning of the model")

	if lines := conversationLines(m); strings.Contains(lines, "the reasoning of the model") {
		t.Fatalf("the reasoning is shown while the display is off:\n%s", lines)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if !m.showThinking || !m.conv.showThinking {
		t.Fatal("ctrl+t did not switch the thinking display on")
	}
	lines := conversationLines(m)
	if !strings.Contains(lines, "the reasoning of the model") {
		t.Errorf("the existing reasoning entry is not shown after the toggle:\n%s", lines)
	}
	if !strings.Contains(lines, "thinking:") {
		t.Errorf("the reasoning line does not say thinking:\n%s", lines)
	}

	// /thinking toggles it back off; the entry disappears again.
	sendPrompt(t, m, "/thinking")
	if m.showThinking {
		t.Fatal("/thinking did not switch the display off")
	}
	if lines := conversationLines(m); strings.Contains(lines, "the reasoning of the model") {
		t.Errorf("the reasoning is still shown after switching off:\n%s", lines)
	}
	if lines := conversationLines(m); !strings.Contains(lines, "thinking display off") {
		t.Errorf("the toggle is not noted:\n%s", lines)
	}
}

func TestThinkingDisplayDefaultFromOptions(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:         loop,
		Model:        "stub/model",
		ShowThinking: true,
	})
	m.conv.addThinking("shown from the start")
	if lines := conversationLines(m); !strings.Contains(lines, "shown from the start") {
		t.Errorf("the configured default did not show the reasoning:\n%s", lines)
	}
}

func TestThinkingMessageFromSinkFollowsTheToggle(t *testing.T) {
	m := newTestModel(t)
	// The default table binds ctrl+t; the handler reads the effective map.
	if action, ok := m.km.actionOf("ctrl+t"); !ok || action != ActionToggleThinking {
		t.Fatalf("ctrl+t = %v/%v, want toggle-thinking", action, ok)
	}
	m.Update(thinkingMsg{text: "a block from the sink"})
	if lines := conversationLines(m); strings.Contains(lines, "a block from the sink") {
		t.Fatalf("the sink block is shown while the display is off:\n%s", lines)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if lines := conversationLines(m); !strings.Contains(lines, "a block from the sink") {
		t.Errorf("the sink block is not shown after the toggle:\n%s", lines)
	}
}

func TestRedactedThinkingShowsPlaceholder(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:         loop,
		Model:        "stub/model",
		ShowThinking: true,
	})
	m.conv.addThinking(agent.ThinkingRedacted)

	lines := conversationLines(m)
	if !strings.Contains(lines, agent.ThinkingRedacted) {
		t.Errorf("the redacted placeholder is not shown:\n%s", lines)
	}
	if strings.Contains(lines, "thinking: thinking") {
		t.Errorf("the redacted line repeats the word thinking:\n%s", lines)
	}
}

func TestSinkCarriesThinkingBlocks(t *testing.T) {
	sink := newEventSink()
	sink.ThinkingBlock("why")

	select {
	case msg := <-sink.ch:
		thinking, ok := msg.(thinkingMsg)
		if !ok || thinking.text != "why" {
			t.Fatalf("the sink pushed %#v, want the thinking block", msg)
		}
	default:
		t.Fatal("the sink pushed no thinking event")
	}
}
