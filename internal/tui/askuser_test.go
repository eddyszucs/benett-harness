package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func askMsg(multi bool) askUserRequestMsg {
	return askUserRequestMsg{
		question:  "Which color?",
		options:   []string{"red", "blue", "green"},
		multi:     multi,
		allowText: true,
		respond:   make(chan askResult, 1),
	}
}

func keyRunes(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestTheAskerCarriesTheAnswerToTheTool(t *testing.T) {
	a := NewAsker()
	a.setSend(func(msg tea.Msg) {
		request := msg.(askUserRequestMsg)
		request.respond <- askResult{answer: "blue"}
	})

	answer, err := a.AskUser(context.Background(), "Which color?", []string{"red", "blue"}, false, true)
	if err != nil {
		t.Fatalf("the asker failed: %v", err)
	}
	if answer != "blue" {
		t.Fatalf("answer = %q, want blue", answer)
	}
}

func TestTheAskerRefusesWithoutAProgram(t *testing.T) {
	a := NewAsker()

	answer, err := a.AskUser(context.Background(), "Which color?", []string{"red", "blue"}, false, true)
	if err == nil {
		t.Fatal("the asker did not fail without a program")
	}
	if answer != "" {
		t.Fatalf("answer = %q, want no fabricated answer", answer)
	}
}

func TestTheAskUserRequestOpensTheModal(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.height = 40

	msg := askMsg(false)
	m.Update(msg)

	if m.askUser == nil {
		t.Fatal("the modal did not open")
	}
	box := strings.Join(m.askUserBoxFor(80, 20), "\n")
	if !strings.Contains(box, "Which color?") || !strings.Contains(box, "blue") {
		t.Errorf("the modal does not show the question and options:\n%s", box)
	}
	if m.activeModal() == nil {
		t.Errorf("the ask_user modal is not registered as the active modal")
	}
}

func TestAskUserEnterAnswersTheSelection(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.height = 40

	msg := askMsg(false)
	m.Update(msg)
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.askUser != nil {
		t.Fatal("the modal stayed open after the answer")
	}
	select {
	case result := <-msg.respond:
		if result.refused || result.answer != "blue" {
			t.Fatalf("result = %+v, want the blue answer", result)
		}
	default:
		t.Fatal("the question was not answered")
	}
}

func TestAskUserMultiSelectAndFreeText(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.height = 40

	msg := askMsg(true)
	m.Update(msg)
	m.Update(tea.KeyMsg{Type: tea.KeySpace}) // toggle red
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeySpace}) // toggle blue
	m.Update(keyRunes("t"))                  // free text
	m.Update(keyRunes("mostly"))             // typed
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	select {
	case result := <-msg.respond:
		if result.refused || result.answer != "red, blue: mostly" {
			t.Fatalf("result = %+v, want 'red, blue: mostly'", result)
		}
	default:
		t.Fatal("the question was not answered")
	}
}

func TestAskUserEscapeRefuses(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.height = 40

	msg := askMsg(false)
	m.Update(msg)
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	select {
	case result := <-msg.respond:
		if !result.refused {
			t.Fatalf("result = %+v, want a refusal", result)
		}
	default:
		t.Fatal("the question was not answered")
	}
}

func TestASecondAskUserQuestionIsRefusedWhileOneIsOpen(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.height = 40

	first := askMsg(false)
	m.Update(first)
	if m.askUser == nil {
		t.Fatal("the first modal did not open")
	}

	second := askMsg(false)
	m.Update(second)
	select {
	case result := <-second.respond:
		if !result.refused {
			t.Fatalf("second result = %+v, want an immediate refusal", result)
		}
	default:
		t.Fatal("the second question was not answered at once")
	}
	if m.askUser == nil {
		t.Fatal("the second question replaced the first modal")
	}

	// The first caller is still answerable.
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	select {
	case result := <-first.respond:
		if result.refused || result.answer != "red" {
			t.Fatalf("first result = %+v, want the red answer", result)
		}
	default:
		t.Fatal("the first question was stranded by the second")
	}
}

func TestAskUserStatusIsShownWhenNothingIsChosen(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.height = 40

	msg := askMsg(true)
	m.Update(msg)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // multi-select, nothing toggled

	if m.askUser == nil {
		t.Fatal("the modal closed without an answer")
	}
	box := strings.Join(m.askUserBoxFor(80, 20), "\n")
	if !strings.Contains(box, "choose at least one option") {
		t.Errorf("the modal does not show why enter did nothing:\n%s", box)
	}
}

func TestActivateTabClearsNeedsInputForAPendingQuestion(t *testing.T) {
	m := newTestModel(t)
	msg := askMsg(false)
	m.askRequest = &msg
	m.askUser = newAskUserState(msg)
	m.needsInput = true

	m.activateTab(m.active)

	if m.needsInput {
		t.Errorf("needsInput stayed set for a tab whose question modal is on screen")
	}
}

func TestAStaleAskUserRequestIsRefused(t *testing.T) {
	m := newTestModel(t)

	msg := askMsg(false)
	m.Update(msg)

	if m.askUser != nil {
		t.Fatal("the modal opened for a question of a run that is over")
	}
	select {
	case result := <-msg.respond:
		if !result.refused {
			t.Fatalf("result = %+v, want a refusal", result)
		}
	default:
		t.Fatal("the stale question was not answered")
	}
}
