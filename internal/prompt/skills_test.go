package prompt

import (
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/skills"
)

func TestSystemListsTheSkills(t *testing.T) {
	built, err := System(Options{
		Skills: []skills.Skill{
			{Name: "review", Description: "Review a diff for correctness and style"},
			{Name: "deploy", Description: "Deploy the app to the staging environment"},
		},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	text := built.Text()

	if !strings.Contains(text, `<skill name="review">Review a diff for correctness and style</skill>`) {
		t.Errorf("the prompt does not list the skill review:\n%s", text)
	}
	if !strings.Contains(text, `<skill name="deploy">Deploy the app to the staging environment</skill>`) {
		t.Errorf("the prompt does not list the skill deploy:\n%s", text)
	}

	// The block carries the model-side nudge for the skill tool, and
	// opens cleanly: a stray leading "<" here would corrupt the static
	// prompt of every session.
	if !strings.Contains(text, "load a skill yourself with the skill tool") {
		t.Errorf("the prompt does not nudge toward the skill tool:\n%s", text)
	}
	if strings.Contains(text, "<The user invokes") {
		t.Errorf("the skills block opens with a stray '<':\n%s", text)
	}

	// The catalog belongs to the part of the prompt that does not change
	// from session to session, so it is read once and served from the
	// cache.
	if !strings.Contains(built.Static, `<skill name="review">`) {
		t.Errorf("the catalog is not in the static part of the prompt:\n%s", built.Static)
	}
}

func TestSystemWithoutSkills(t *testing.T) {
	built, err := System(Options{})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if strings.Contains(built.Text(), "<skills>") {
		t.Errorf("the prompt has a skills section without any skill:\n%s", built.Text())
	}
}
