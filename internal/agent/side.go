package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// sideQuestionBlock tells the model what the aside is.
//
// The aside is not a turn of the session: the model reads the conversation
// for context but answers a throwaway question, and the harness offers no
// tools, so the block says that no tool can be called.
const sideQuestionBlock = "\n<side_question>\n" +
	"The user asked a side question in the middle of the session. " +
	"Answer it directly and briefly from the conversation context. " +
	"No tools are available to you and none should be assumed or called.\n" +
	"</side_question>\n"

// SideQuestion answers a throwaway question from the context of the session
// without changing the conversation.
//
// The aside is not a turn: the context of the session is read, the answer is
// returned to the interface, and nothing of the exchange reaches the
// conversation, the transcript, the sink, the hooks, the factories or the
// compaction. That is the promise of the feature: the main thread never sees
// the aside, not even after a resume.
func (l *Loop) SideQuestion(ctx context.Context, question string) (string, error) {
	// The aside reads the conversation, so it must not run while a turn is
	// rewriting it. Run already holds the slot for a /btw builtin and calls
	// the unlocked helper itself.
	if l.Busy() {
		return "", errLoopBusy
	}
	return l.sideQuestion(ctx, question)
}

// sideQuestion is SideQuestion with the busy guard left to the caller.
func (l *Loop) sideQuestion(ctx context.Context, question string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", fmt.Errorf("usage: /btw <question>")
	}
	if l.provider == nil {
		return "", fmt.Errorf("agent: no provider configured")
	}

	model, _, err := l.modelFor(skills.Invocation{}, "")
	if err != nil {
		return "", err
	}

	// The aside reads the conversation but never extends it: the request
	// carries a copy with the question last, and l.messages is untouched.
	messages := make([]provider.Message, 0, len(l.messages)+1)
	messages = append(messages, l.messages...)
	messages = append(messages, provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: question}},
	})

	// The static blocks and the aside's own block only: the skill block and
	// the factory playbooks are per-turn machinery, and trailingTexts reads
	// stateful factory state that an aside must not touch.
	systemBlocks := make([]provider.SystemBlock, 0, len(l.systemBlocks)+1)
	systemBlocks = append(systemBlocks, l.systemBlocks...)
	systemBlocks = append(systemBlocks, provider.SystemBlock{Text: sideQuestionBlock})

	// A loop configured with the SystemPrompt string alone has to carry
	// that prompt as the first block whenever the request carries blocks:
	// the aside always adds its own block, and SystemText reads the blocks
	// instead of the string.
	if len(systemBlocks) > 0 && len(l.systemBlocks) == 0 && l.systemPrompt != "" {
		systemBlocks = append([]provider.SystemBlock{{Text: l.systemPrompt}}, systemBlocks...)
	}

	req := provider.Request{
		Model:        model,
		System:       l.systemPrompt,
		SystemBlocks: systemBlocks,
		Messages:     messages,
		Effort:       l.effort,
		// No tools: the model cannot run anything on an aside, and a tool
		// it called would never be executed.
	}

	// One direct call, never the streaming path: the aside has no sink to
	// report to, no hook to fire and no event to record.
	resp, err := l.provider.Complete(ctx, req)
	if err != nil {
		return "", fmt.Errorf("side question: %w", err)
	}
	if resp == nil {
		return "", fmt.Errorf("the provider returned no response")
	}

	// The tokens were spent, so the spend of the session grows; the
	// measurement of the context does not move, because the context of the
	// conversation did not change.
	l.addUsage(resp.Usage)
	l.addModelUsage(l.qualifiedModel(model), resp.Usage)

	text := resp.Text()
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("the model returned no answer to the side question")
	}
	return text, nil
}

// ParseSideQuestion reports whether a message is a /btw command and returns
// the question that follows it. It is shared with the interface so the
// command is parsed in one place.
func ParseSideQuestion(text string) (string, bool) {
	name, args, ok := skills.ParseCommand(text)
	if !ok || name != "btw" {
		return "", false
	}
	return args, true
}
