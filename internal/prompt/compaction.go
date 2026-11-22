package prompt

import (
	"fmt"
)

// CompactionOptions describes the compaction prompt.
type CompactionOptions struct {
	// Template is the file that replaces the built-in template. Empty
	// means the built-in one.
	Template string
}

// Compaction builds the system prompt of the compaction call.
//
// The compaction call is the one call that summarizes a conversation
// instead of answering a request, so it has its own prompt: it has to ask
// for a record that preserves the task, the decisions, the paths and the
// plan, and it has to be told not to guess.
//
// The user may replace the template: the file named on the command line
// wins over the file in the prompts directory of the user.
func Compaction(opts CompactionOptions) (string, error) {
	text, err := templateText(opts.Template, "compaction.md.tpl")
	if err != nil {
		return "", err
	}

	rendered, err := renderTemplate(text, Data{})
	if err != nil {
		return "", fmt.Errorf("render the compaction prompt: %w", err)
	}
	return rendered, nil
}
