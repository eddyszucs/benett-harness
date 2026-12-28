package agent

import (
	"strings"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// toolDefinitions describes the registered tools to the model.
//
// When the call carries the web search of the provider, the harness tool of
// the same name is left out: the provider exposes its own web_search, and a
// provider switch mid-session must never offer both under one name.
func (l *Loop) toolDefinitions(serverSearch bool) []provider.ToolDefinition {
	if l.tools == nil {
		return nil
	}

	list := l.tools.List()
	allToolNames := make(map[string]bool, len(list))
	for _, t := range list {
		allToolNames[t.Name()] = true
	}
	l.loadedTools.prune(allToolNames)

	defs := make([]provider.ToolDefinition, 0, len(list))
	for _, t := range list {
		// A hidden tool is runnable but not offered: the model does not
		// know it exists.
		if l.hiddenTools[t.Name()] {
			continue
		}
		// With the provider's own search on, the harness search tool
		// (the one declaring an unscoped approval: it has no target
		// a rule could scope) is hidden — offering both would pay
		// for the same search twice.
		if serverSearch {
			if pol, declared := l.toolPolicy(t.Name()); declared && pol.UnscopedApproval {
				continue
			}
		}
		// A deferred tool is offered only after its schema was loaded.
		if tools.IsDeferred(t) && !l.loadedTools.has(t.Name()) {
			continue
		}
		// A gated tool is offered only while it applies: a factory tool
		// with no active playbook is a call the model wastes.
		if !tools.Offered(t) {
			continue
		}
		defs = append(defs, provider.ToolDefinition{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		})
	}
	return defs
}

// hasUsableText reports whether the content carries a text block that is
// more than whitespace. It is the final-turn report check: an opaque block
// or whitespace alone is not a status report.
func hasUsableText(content []provider.Content) bool {
	for _, c := range content {
		if c.Type == provider.BlockText && strings.TrimSpace(c.Text) != "" {
			return true
		}
	}
	return false
}

// normalizeContent returns the content of an assistant turn in the order
// the conversation uses: the text first, then the calls of the tools.
//
// The transcript records the text of a turn and its tool calls as separate
// events, and the rebuild puts the text back before the tool calls. The
// live conversation has to use the same order, or a resumed session would
// not be the conversation the live one had.
//
// The order of the provider wins when the turn holds a block the harness
// does not model. The result of a search answers the call of the turn
// before it, and the provider checks that the two follow each other: a
// text in front of the result breaks the pair, and the provider refuses
// the request. The reasoning of a provider that thinks is in the same
// category — it belongs to the turn, and it is not the harness's to move.
//
// A turn with such a block is not the turn of the transcript: the blocks
// are not recorded, so a resumed session does not have them. That is a
// known gap, and it is the price of the order of the protocol.
func normalizeContent(content []provider.Content) []provider.Content {
	for _, c := range content {
		switch c.Type {
		case provider.BlockServerToolUse, provider.BlockServerToolResult, provider.BlockOpaque:
			return append([]provider.Content(nil), content...)
		}
	}

	out := make([]provider.Content, 0, len(content))

	for _, c := range content {
		if c.Type == provider.BlockText {
			out = append(out, c)
		}
	}
	for _, c := range content {
		if c.Type == provider.BlockToolUse {
			out = append(out, c)
		}
	}

	return out
}

// reasoningText returns the reasoning of a response: every block's
// ReasoningContent concatenated, the same aggregation the OpenAI wire
// performs when the turn is replayed to the provider.
func reasoningText(content []provider.Content) string {
	var out strings.Builder
	for _, c := range content {
		out.WriteString(c.ReasoningContent)
	}
	return out.String()
}

// textBlocks returns the text blocks of the content of a turn.
func textBlocks(content []provider.Content) []string {
	var blocks []string
	for _, c := range content {
		if c.Type == provider.BlockText && c.Text != "" {
			blocks = append(blocks, c.Text)
		}
	}
	return blocks
}
