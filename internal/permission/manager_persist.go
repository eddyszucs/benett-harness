package permission

// Persisting an "allow always" approval: the one place a
// decision writes back to the allowlist file.

import (
	"context"
	"fmt"
)

// Remember records the outcome of a user decision.
func (p *Policy) Remember(_ context.Context, call ToolCall, allow bool, scope Scope) error {
	key := p.callKey(call)

	if !allow {
		// A refusal applies to this session only; it is never written
		// to disk, because the user may change their mind.
		p.rememberSessionDeny(key)
		return nil
	}

	switch scope {
	case ScopeOnce:
		return nil
	case ScopeSession:
		p.rememberSessionAllow(key)
		return nil
	case ScopeAlways:
		if p.localPath == "" {
			p.rememberSessionAllow(key)
			return nil
		}
		if p.shellHasSubstitution(call) || p.shellUnclassified(call) || p.shellRedirectClass(call) != redirectInside {
			// A rule persisted for a command with a substitution or an
			// unclassifiable shell construct would be matched against
			// the outer and the inner segments and would never approve
			// the command again (or could not be evaluated at all),
			// and a command whose redirection leaves the allowed area
			// prompts at the redirection guard before any rule runs,
			// so a persisted rule could never approve it either.
			// "Allow always" degrades to this session, like a memory
			// write.
			p.rememberSessionAllow(key)
			return nil
		}
		rules := p.rulesFor(call)
		if len(rules) == 0 {
			if p.tables().MemoryWrite[call.Name] {
				// A memory write has no scope a rule can carry, and
				// an unscoped rule would approve every future note
				// unseen. "Allow always" is honored for this session
				// only.
				p.rememberSessionAllow(key)
				return nil
			}
			// The call has no target to scope the rule to, and an
			// unscoped rule would approve every future call of the
			// tool. Failing loudly is better than persisting a rule
			// that means more than the user approved.
			return fmt.Errorf(
				"permission: cannot persist the approval for %s: the call has no target to scope the rule to",
				call.Name)
		}
		// Serialize the read-modify-write so two concurrent "allow
		// always" decisions cannot lose each other's entry.
		p.persistMu.Lock()
		list, err := LoadAllowlist(p.localPath)
		if err != nil {
			p.persistMu.Unlock()
			return err
		}
		list.Allow = append(list.Allow, rules...)
		err = SaveAllowlist(p.localPath, list)
		p.persistMu.Unlock()
		if err != nil {
			return err
		}
		p.rememberSessionAllow(key)
		return nil
	default:
		return fmt.Errorf("permission: unknown scope %d", scope)
	}
}
