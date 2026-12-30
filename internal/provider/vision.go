// What is known about the vision capability of a model id.
//
// The bundled capability snapshot carries context windows and prices, not
// modalities, and no provider interface is widened to ask (the Provider
// interface is compatibility surface). What remains is the honest middle:
// a small, explicit table of model families whose image support is settled
// fact — vision-capable families, and families that are text-only — read
// from the bare model id. KnownVision answers (vision, known): a model the
// table does not know is (false, false), and callers must not pretend
// otherwise. The loop rejects an image only for a model the table knows is
// text-only; an unknown model goes to the provider, whose own error is the
// loud failure for the rest.
//
// The table is deliberately short and conservative. A family joins the
// text-only side only when no member of it accepts images, and the vision
// side only when every member does.

package provider

import "strings"

// KnownVision reports whether the bare model family of model is known to
// accept image input. The second value is false when the table does not
// know the model at all.
func KnownVision(model string) (vision, known bool) {
	name := bareModelName(model)

	// Families that accept images, every member of them.
	switch {
	case strings.HasPrefix(name, "claude-") && !strings.Contains(name, "instant"):
		return true, true
	case strings.HasPrefix(name, "gemini-"):
		return true, true
	case strings.HasPrefix(name, "gpt-4o"), strings.HasPrefix(name, "gpt-4.1"),
		strings.HasPrefix(name, "gpt-4-turbo"), strings.HasPrefix(name, "gpt-5"):
		return true, true
	case strings.HasPrefix(name, "chatgpt-4o"), strings.HasPrefix(name, "o3"), strings.HasPrefix(name, "o4-mini"):
		return true, true
	case strings.Contains(name, "-vl"), strings.HasSuffix(name, "-v"):
		// The vision-language variants (qwen-vl and kin) exist to read images.
		return true, true
	}

	// Families that are text-only, no member of them accepting images.
	switch {
	case strings.HasPrefix(name, "deepseek-"):
		return false, true
	case strings.HasPrefix(name, "gpt-3.5"), strings.HasPrefix(name, "gpt-4-") && !strings.Contains(name, "turbo") && !strings.Contains(name, "vision"):
		return false, true
	case strings.HasPrefix(name, "claude-instant"), strings.HasPrefix(name, "text-embedding"), strings.HasPrefix(name, "text-davinci"):
		return false, true
	case strings.HasPrefix(name, "llama-2"), strings.HasPrefix(name, "llama-3.1"), strings.HasPrefix(name, "llama-3.2"):
		return false, true
	}

	return false, false
}

// bareModelName strips the provider prefix of a qualified model id:
// everything up to the last slash is the provider or the vendor path.
func bareModelName(model string) string {
	name := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	return name
}
