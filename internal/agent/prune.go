package agent

import (
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

const (
	// pruneMinBytes is the smallest result that is worth replacing with a
	// placeholder. A short result is cheap to keep and may still be what the
	// model needs.
	pruneMinBytes = 4096

	// pruneKeepRecent is how many of the most recent tool results of earlier
	// turns are kept verbatim. The results of the latest turn are always
	// kept whole, so the model still sees what the tools just returned.
	pruneKeepRecent = 5
)

// pruneToolResults replaces the text of old, large tool results with a short
// placeholder that names the tool and the size of the omitted result. It does
// not mutate the input messages or their contents: the returned slice and
// any message content it changes are copies.
//
// Only the results of earlier turns are candidates. The boundary is the last
// assistant message that carries a tool_use block, and every result at or
// after it belongs to the latest turn, which is kept whole so the model sees
// what the tools just returned. Among the earlier results the five most
// recent are kept verbatim and the older ones are replaced when they are
// larger than pruneMinBytes.
func pruneToolResults(messages []provider.Message) []provider.Message {
	out := make([]provider.Message, len(messages))
	copy(out, messages)

	toolNames := make(map[string]string)
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == provider.BlockToolUse && block.ID != "" && block.Name != "" {
				toolNames[block.ID] = block.Name
			}
		}
	}

	boundary := len(messages)
	found := false
	for mi := len(messages) - 1; mi >= 0 && !found; mi-- {
		if messages[mi].Role != provider.RoleAssistant {
			continue
		}
		for _, block := range messages[mi].Content {
			if block.Type == provider.BlockToolUse {
				boundary = mi
				found = true
				break
			}
		}
	}

	type resultPos struct {
		msg   int
		block int
	}
	var positions []resultPos
	for mi := 0; mi < boundary; mi++ {
		for bi, block := range messages[mi].Content {
			if block.Type == provider.BlockToolResult {
				positions = append(positions, resultPos{msg: mi, block: bi})
			}
		}
	}

	cutoff := len(positions) - pruneKeepRecent
	if cutoff <= 0 {
		return out
	}

	copied := make(map[int]bool)
	for i := 0; i < cutoff; i++ {
		pos := positions[i]
		block := messages[pos.msg].Content[pos.block]
		originalLen := len(block.Text)
		if originalLen <= pruneMinBytes {
			continue
		}

		name := toolNames[block.ToolUseID]
		if name == "" {
			name = "a tool"
		}

		if !copied[pos.msg] {
			content := make([]provider.Content, len(out[pos.msg].Content))
			copy(content, out[pos.msg].Content)
			out[pos.msg].Content = content
			copied[pos.msg] = true
		}
		out[pos.msg].Content[pos.block].Text = fmt.Sprintf(
			"[tool result from %s pruned (%d bytes); call it again if needed]",
			name, originalLen)
	}

	return out
}
