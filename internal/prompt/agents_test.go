package prompt

import (
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/subagent"
)

func TestSystemListsTheAgents(t *testing.T) {
	built, err := System(Options{
		Agents: []subagent.Agent{
			{Name: "reviewer", Description: "Reviews code for defects"},
			{Name: "scout", Description: "Finds the files that matter"},
		},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	text := built.Text()

	if !strings.Contains(text, `<agent name="reviewer">Reviews code for defects</agent>`) {
		t.Errorf("the prompt does not list the agent reviewer:\n%s", text)
	}
	if !strings.Contains(text, `<agent name="scout">Finds the files that matter</agent>`) {
		t.Errorf("the prompt does not list the agent scout:\n%s", text)
	}

	// The catalog belongs to the part of the prompt that does not change
	// from session to session, so it is read once and served from the
	// cache.
	if !strings.Contains(built.Static, `<agent name="reviewer">`) {
		t.Errorf("the catalog is not in the static part of the prompt:\n%s", built.Static)
	}
}

func TestSystemWithoutAgents(t *testing.T) {
	built, err := System(Options{})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if strings.Contains(built.Text(), "<agents>") {
		t.Errorf("the prompt has an agents section without any agent:\n%s", built.Text())
	}
}

func TestSystemCarriesTheBodyOfNoAgent(t *testing.T) {
	built, err := System(Options{
		Agents: []subagent.Agent{
			{Name: "reviewer", Description: "Reviews code for defects", Body: "You review code."},
		},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	// The body of a subagent is injected into the system prompt of the
	// subagent, when it runs. The catalog of the parent carries the name
	// and the description and nothing else.
	if strings.Contains(built.Text(), "You review code.") {
		t.Errorf("the catalog of the agents carries the body of one:\n%s", built.Text())
	}
}
