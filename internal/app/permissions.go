package app

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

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
