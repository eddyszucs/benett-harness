package provider

import (
	"encoding/json"
	"fmt"
	"sort"
)

// EstimateTokens estimates the number of tokens the tool definitions cost in
// a request, as the number of bytes of the JSON encoding divided by four.
// It is an estimate, not a tokenizer: the real count belongs to the model.
// Zero is returned for no definitions or a definition that cannot be encoded.
func EstimateTokens(defs []ToolDefinition) int {
	if len(defs) == 0 {
		return 0
	}
	data, err := json.Marshal(defs)
	if err != nil {
		return 0
	}
	return len(data) / 4
}

// EstimateTextTokens estimates the tokens of one text as its byte length
// divided by four, rounded up so a short non-empty text never estimates to
// zero. It is the one text estimator every full-request estimate builds on.
func EstimateTextTokens(text string) int {
	if text == "" {
		return 0
	}
	return (len(text) + 3) / 4
}

// EstimateContentTokens estimates the tokens of one content block: its text,
// a tool call's name and arguments, a tool result's text, reasoning content
// and raw provider blocks. An image costs by its encoded size where it
// carries bytes, and by its placeholder text where it does not.
func EstimateContentTokens(c Content) int {
	tokens := EstimateTextTokens(c.Text) + EstimateTextTokens(c.ReasoningContent)
	switch c.Type {
	case BlockToolUse, BlockServerToolUse:
		tokens += EstimateTextTokens(c.Name)
		if len(c.Input) > 0 {
			if data, err := json.Marshal(c.Input); err == nil {
				tokens += EstimateTextTokens(string(data))
			} else {
				tokens += EstimateTextTokens(fmt.Sprintf("%v", c.Input))
			}
		}
		tokens += EstimateTextTokens(c.InputError)
	case BlockImage:
		if len(c.Data) > 0 {
			// Wire formats send the bytes base64-encoded, about four
			// bytes of text per three bytes of image.
			tokens += len(c.Data) * 4 / 3 / 4
		}
	}
	if len(c.Raw) > 0 {
		tokens += len(c.Raw) / 4
	}
	if len(c.ExtraContent) > 0 {
		tokens += len(c.ExtraContent) / 4
	}
	return tokens
}

// EstimateMessageTokens estimates the tokens of one message: its blocks plus
// a small per-message overhead for the role and the block framing the wire
// formats add around every message.
func EstimateMessageTokens(m Message) int {
	tokens := 4
	for _, c := range m.Content {
		tokens += EstimateContentTokens(c)
	}
	return tokens
}

// EstimateMessagesTokens estimates the tokens of a conversation.
func EstimateMessagesTokens(messages []Message) int {
	tokens := 0
	for _, m := range messages {
		tokens += EstimateMessageTokens(m)
	}
	return tokens
}

// ToolResultTokens is the estimated size of one tool result in a request.
type ToolResultTokens struct {
	// ToolUseID links the result to its call, as far as the result itself
	// carries it.
	ToolUseID string
	// Tokens is the estimated size of the result block.
	Tokens int
}

// RequestBreakdown is the estimated size of a request by component: the
// system prompt, the tool definitions and the conversation, with the
// largest tool results named so a window that refilled can be diagnosed
// instead of guessed at.
type RequestBreakdown struct {
	SystemTokens  int
	ToolTokens    int
	MessageTokens int
	Total         int
	// LargestToolResults holds at most five results, largest first.
	LargestToolResults []ToolResultTokens
}

// EstimateRequestTokens estimates the tokens of a whole outgoing request:
// the system blocks (or the system string), the messages and the tool
// definitions. It is the preflight estimate for a provider that reports no
// usage: byte length over four throughout, never a tokenizer.
func EstimateRequestTokens(req Request) int {
	return BreakdownRequest(req).Total
}

// BreakdownRequest splits the estimate of a request by component.
func BreakdownRequest(req Request) RequestBreakdown {
	out := RequestBreakdown{
		SystemTokens: EstimateTextTokens(req.SystemText()),
		ToolTokens:   EstimateTokens(req.Tools),
	}
	for _, msg := range req.Messages {
		out.MessageTokens += EstimateMessageTokens(msg)
		for _, c := range msg.Content {
			if c.Type == BlockToolResult {
				out.LargestToolResults = append(out.LargestToolResults, ToolResultTokens{
					ToolUseID: c.ToolUseID,
					Tokens:    EstimateContentTokens(c),
				})
			}
		}
	}
	sort.Slice(out.LargestToolResults, func(i, j int) bool {
		if out.LargestToolResults[i].Tokens != out.LargestToolResults[j].Tokens {
			return out.LargestToolResults[i].Tokens > out.LargestToolResults[j].Tokens
		}
		return out.LargestToolResults[i].ToolUseID < out.LargestToolResults[j].ToolUseID
	})
	if len(out.LargestToolResults) > 5 {
		out.LargestToolResults = out.LargestToolResults[:5]
	}
	out.Total = out.SystemTokens + out.ToolTokens + out.MessageTokens
	return out
}
