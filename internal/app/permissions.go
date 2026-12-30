package app

import (
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// SetMode switches the permission mode of the session.
//
// The mode lives in the permission policy, because the policy is the one
// thing every part of the session asks when a tool call is decided.
func (s *Session) SetMode(mode string) error {
	if s == nil {
		return fmt.Errorf("no session")
	}
	policy, ok := s.Permission.(*permission.Policy)
	if !ok || policy == nil {
		return fmt.Errorf("permission mode is not configurable")
	}
	parsed, err := permission.ParseMode(mode)
	if err != nil {
		return fmt.Errorf("permission mode %q: %w", mode, err)
	}
	policy.SetMode(parsed)
	// The cached answer about the search of the provider was given
	// under the old mode: forget it, so the next request asks again
	// (and plan mode is forced off at request build regardless).
	if s.Loop != nil {
		s.Loop.ResetServerSearchDecision()
	}
	return nil
}

// PermissionsInfo returns the permission configuration of the session for
// the /permissions modal: the current mode, the global ordered rules and
// the number of allow and deny entries of the allowlists. It is read-only.
func (s *Session) PermissionsInfo() tui.PermissionsInfo {
	info := tui.PermissionsInfo{}
	if s == nil {
		return info
	}
	if s.Mode != nil {
		info.Mode = s.Mode()
	}
	info.SandboxLevel = s.sandboxLevel
	info.SandboxCapability = s.sandboxCapability
	info.AutoReviewEnabled, info.ReviewerModel, info.AutoReviewCategories =
		resolveAutoReview(s.Config.Permissions.AutoReview)
	policy, ok := s.Permission.(*permission.Policy)
	if !ok || policy == nil {
		return info
	}
	info.Rules = policy.Rules()
	info.AllowRules, info.DenyRules = policy.AllowlistCounts()
	return info
}
