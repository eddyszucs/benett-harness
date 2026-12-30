package agent

import (
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// This file holds the text rendering of a conversation for the summary
// call and the whole-group helpers its overflow retry drops by: the
// rendering the fork falls back to when the structured prefix does not
// fit, with tool results clipped head-and-tail.

// addUsageValues sums two usage records, keeping Unmeasured when either
// side was unmeasured.
func addUsageValues(a, b provider.Usage) provider.Usage {
	return provider.Usage{
		InputTokens:         a.InputTokens + b.InputTokens,
		OutputTokens:        a.OutputTokens + b.OutputTokens,
		CacheReadTokens:     a.CacheReadTokens + b.CacheReadTokens,
		CacheCreationTokens: a.CacheCreationTokens + b.CacheCreationTokens,
		Unmeasured:          a.Unmeasured || b.Unmeasured,
	}
}

// cloneMessages copies a conversation's message and content slices, so a
// fork can be shortened or clipped without touching the stored history.
func cloneMessages(messages []provider.Message) []provider.Message {
	out := make([]provider.Message, len(messages))
	for i, msg := range messages {
		content := make([]provider.Content, len(msg.Content))
		copy(content, msg.Content)
		out[i] = provider.Message{Role: msg.Role, Content: content}
	}
	return out
}

// groupStarts returns the indices at which round groups begin: index 0,
// and every later user message that is not a tool result. A group is one
// typed prompt and everything that followed it until the next one.
func groupStarts(messages []provider.Message) []int {
	starts := []int{0}
	for i := 1; i < len(messages); i++ {
		if messages[i].Role == provider.RoleUser && !startsWithToolResult(messages[i]) {
			starts = append(starts, i)
		}
	}
	return starts
}

// dropOldestGroup removes the oldest round group from a conversation
// copy. Whole groups only, so a tool_use and its tool_result are never
// separated; the newest group is never dropped.
func dropOldestGroup(messages []provider.Message) ([]provider.Message, bool) {
	starts := groupStarts(messages)
	if len(messages) == 0 || len(starts) < 2 {
		return messages, false
	}
	return append([]provider.Message(nil), messages[starts[1]:]...), true
}

// renderConversation writes a conversation as text.
//
// It is what the rendered summarizer reads: the messages with their roles,
// so the model can tell what the human asked from what the tools said.
// Tool results are clipped head-and-tail: the first and last halves of the
// budget survive, because a build log explains itself at both ends.
func renderConversation(messages []provider.Message) string {
	var b strings.Builder

	for _, msg := range messages {
		switch msg.Role {
		case provider.RoleUser:
			b.WriteString("## user\n")
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					b.WriteString(c.Text)
					b.WriteString("\n")
				case provider.BlockImage:
					// The summarizer reads text: an image enters the
					// summary as the placeholder the transcript keeps,
					// not as bytes on its way to a text-only model.
					b.WriteString(imagePlaceholder(c))
					b.WriteString("\n")
				}
			}

		case provider.RoleAssistant:
			b.WriteString("## assistant\n")
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					b.WriteString(c.Text)
					b.WriteString("\n")
				case provider.BlockToolUse:
					fmt.Fprintf(&b, "called the tool %s with %v\n", c.Name, c.Input)
				}
			}

		case provider.RoleTool:
			b.WriteString("## tool\n")
			for _, c := range msg.Content {
				if c.Type == provider.BlockToolResult {
					b.WriteString(clipRenderedResult(c.Text))
					b.WriteString("\n")
				}
			}
		}
	}

	return b.String()
}

// clipRenderedResult bounds one tool result in a rendered transcript to
// summaryClipChars, keeping its head and its tail.
func clipRenderedResult(text string) string {
	if len(text) <= summaryClipChars {
		return text
	}
	half := summaryClipChars / 2
	return limit.Prefix(text, half) +
		"\n… [tool result clipped for the summary transcript; the middle is omitted] …\n" +
		limit.Suffix(text, half)
}
