package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// maxToolNameLength is the OpenAI function-name limit. Anthropic currently
// allows a larger name, but a name that is valid for both is the only name
// the harness can expose without depending on the provider.
const maxToolNameLength = 64

// providerToolName returns a deterministic name that both supported wire
// formats accept.
//
// The model sees this name. The original server/tool spelling is kept for
// display, diagnostics and permission explanations. A slash is replaced by
// an underscore, any other unsupported character by an underscore, and a
// truncated or rewritten name gets a short hash of the original so two
// different tools cannot collide.
func providerToolName(server, tool string) string {
	original := server + "/" + tool
	var b strings.Builder
	for _, r := range original {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	candidate := b.String()
	if candidate != original || len(candidate) > maxToolNameLength {
		sum := sha256.Sum256([]byte(original))
		suffix := "_" + hex.EncodeToString(sum[:3])
		keep := maxToolNameLength - len(suffix)
		if len(candidate) > keep {
			candidate = candidate[:keep]
		}
		candidate += suffix
	}
	return candidate
}
