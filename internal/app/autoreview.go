package app

import (
	"context"
	"errors"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// resolveAutoReview resolves the auto-review configuration of the
// configuration file into the form the loop and the modal use: whether it
// is on, the reviewer model, and the effective policy of every category
// with the defaults filled in.
//
// The defaults are resolved here, once, so the loop never has to know what
// an unset category means and the modal shows exactly the policy that would
// run.
func resolveAutoReview(cfg config.AutoReviewConfig) (enabled bool, reviewerModel string, categories map[string]string) {
	if cfg.Enabled != nil {
		enabled = *cfg.Enabled
	}
	return enabled, cfg.ReviewerModel, permission.EffectiveAutoReviewCategories(cfg.Categories)
}

// autoReviewOptions returns the loop option for auto-review. A disabled
// feature yields nil, which leaves the loop with zero behavior change.
func autoReviewOptions(cfg config.AutoReviewConfig) *agent.AutoReviewConfig {
	enabled, reviewerModel, categories := resolveAutoReview(cfg)
	if !enabled {
		return nil
	}
	return &agent.AutoReviewConfig{
		Enabled:       true,
		ReviewerModel: reviewerModel,
		Categories:    categories,
	}
}

// ApproveLast overrides the last auto-review denial: the call is approved
// for this session, so asking the model to retry it runs it without a
// second question. It returns the name of the tool that was approved.
func (s *Session) ApproveLast(ctx context.Context) (string, error) {
	if s == nil || s.Loop == nil {
		return "", errors.New("approve-last is not available in this session")
	}
	return s.Loop.ApproveLast(ctx)
}
