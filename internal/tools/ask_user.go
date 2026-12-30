// The ask_user tool: a structured question to the user.
//
// Prose questions end the turn and bury the choices in text the user has to
// answer in kind. This tool presents one question with fixed options (and,
// optionally, several selections or free text) in a modal of its own, and
// returns the answer as the result of the call. The answer is the decision
// of the user, taken in that modal; the call and its result are recorded in
// the transcript like every call.
//
// An unanswered question is a refusal, never a fabricated answer. When
// nobody can ask (an unattended run, a headless session), the tool fails
// with an error the model reads, and the run continues without an answer it
// invented. Escape in the modal is the same refusal, in the room.
//
// The tool is self-approved and plan-mode-safe: asking a question changes
// nothing, and a plan-mode session still needs to clarify. The interface
// lives here, in the package that consumes it; the modal knows nothing
// about the tool.

package tools

import (
	"context"
	"fmt"
	"strings"
)

// AskLimits bound one question: a modal the user can actually read.
const (
	// MaxAskOptions caps the options of one question.
	MaxAskOptions = 6
	// MaxAskQuestionRunes caps the question text.
	MaxAskQuestionRunes = 2000
	// MaxAskOptionRunes caps one option text.
	MaxAskOptionRunes = 200
)

// Question is one structured question for ask_user.
type Question struct {
	// Text is the question itself.
	Text string
	// Options are the fixed choices, in display order.
	Options []string
	// Multi reports whether several options may be selected.
	Multi bool
	// AllowText reports whether a free-text answer is offered.
	AllowText bool
}

// Asker shows a question to the user and returns the answer.
//
// The answer is the text of the chosen option(s) — joined with ", " for a
// multi-select — plus the free text when the user typed some, joined with
// ": ". An error means the question was not answered (nobody could ask, the
// run was canceled, or the user refused): the caller must not treat it as
// an answer.
type Asker interface {
	AskUser(ctx context.Context, question Question) (string, error)
}

// AskUser is the structured-question tool.
type AskUser struct {
	asker Asker
}

var _ Tool = (*AskUser)(nil)

// NewAskUser returns the ask_user tool. A nil asker makes every call fail
// loudly with the refusal an unattended run owes the model.
func NewAskUser(asker Asker) *AskUser {
	return &AskUser{asker: asker}
}

// Name returns the tool name the model calls.
func (a *AskUser) Name() string { return "ask_user" }

// Policy implements PolicyProvider.
func (a *AskUser) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		PlanAllowed:  true,
		Category:     "other",
		Subagent:     SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (a *AskUser) Description() string {
	return "Ask the user one structured question and wait for the answer. Use it when a " +
		"decision of the user is needed before continuing: present the question with two to " +
		"six options in plain words. The answer comes back as the result of this call. If " +
		"nobody answers (an unattended run), the call fails instead of inventing an answer: " +
		"then say plainly that no answer arrived, and which assumption you took instead."
}

// Schema returns the JSON Schema of the arguments.
func (a *AskUser) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"question": map[string]any{
				"type":        "string",
				"description": "The question, in one or two sentences.",
			},
			"options": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "The fixed choices, two to six, shortest first. One option per choice.",
			},
			"multi_select": map[string]any{
				"type":        "boolean",
				"description": "True when the user may pick several options at once.",
			},
			"allow_text": map[string]any{
				"type":        "boolean",
				"description": "Offer a free-text answer next to the options. Defaults to true.",
			},
		},
		"required":             []string{"question", "options"},
		"additionalProperties": false,
	}
}

// Run asks the question and returns the answer of the user.
func (a *AskUser) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "ask_user"); err != nil {
		return "", err
	}

	text, err := requireString("ask_user", args, "question")
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("ask_user: the question is empty")
	}
	if len([]rune(text)) > MaxAskQuestionRunes {
		return "", fmt.Errorf("ask_user: the question is longer than %d characters", MaxAskQuestionRunes)
	}

	options, err := optionalStringSlice("ask_user", args, "options")
	if err != nil {
		return "", err
	}
	options, err = cleanAskOptions(options)
	if err != nil {
		return "", err
	}

	multi, _, err := optionalBool("ask_user", args, "multi_select")
	if err != nil {
		return "", err
	}
	allowText, present, err := optionalBool("ask_user", args, "allow_text")
	if err != nil {
		return "", err
	}
	if !present {
		allowText = true
	}

	if a.asker == nil {
		return "", fmt.Errorf("ask_user: nobody can answer questions in this session (unattended run)")
	}

	answer, err := a.asker.AskUser(ctx, Question{
		Text: text, Options: options, Multi: multi, AllowText: allowText,
	})
	if err != nil {
		return "", fmt.Errorf("ask_user: %w", err)
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "", fmt.Errorf("ask_user: the question was not answered")
	}
	return "The user answered: " + answer, nil
}

// cleanAskOptions validates and normalizes the options of a question:
// trimmed, non-empty, distinct, and between two and MaxAskOptions.
func cleanAskOptions(options []string) ([]string, error) {
	out := make([]string, 0, len(options))
	seen := map[string]bool{}
	for _, option := range options {
		option = strings.TrimSpace(option)
		if option == "" {
			continue
		}
		if len([]rune(option)) > MaxAskOptionRunes {
			return nil, fmt.Errorf("ask_user: an option is longer than %d characters", MaxAskOptionRunes)
		}
		if seen[option] {
			continue
		}
		seen[option] = true
		out = append(out, option)
	}
	if len(out) < 2 {
		return nil, fmt.Errorf("ask_user: options must name at least two distinct choices")
	}
	if len(out) > MaxAskOptions {
		return nil, fmt.Errorf("ask_user: options must name at most %d choices", MaxAskOptions)
	}
	return out, nil
}
