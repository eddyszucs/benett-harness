// The adapter between the ask_user tool and the modal of the interface.
//
// The tool speaks in tools.Question; the modal speaks in the primitives
// its Asker takes, so the interface never imports the tools package. This
// adapter is the one place the two signatures meet — the composition root
// is the only package that knows both.

package app

import (
	"context"

	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// askUserAdapter implements tools.Asker over the modal asker.
type askUserAdapter struct {
	asker *tui.Asker
}

var _ tools.Asker = (*askUserAdapter)(nil)

// AskUser implements tools.Asker.
func (a *askUserAdapter) AskUser(ctx context.Context, question tools.Question) (string, error) {
	return a.asker.AskUser(ctx, question.Text, question.Options, question.Multi, question.AllowText)
}
