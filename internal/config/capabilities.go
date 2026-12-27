package config

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// normalizeModelCapabilities validates and canonicalizes the capability
// fields every declared model carries: EffortLevels and DefaultEffort.
//
// An unknown effort word fails the load loudly, like an unknown top-level
// effort does, instead of silently leaving the model with a capability the
// user did not ask for. "off" (or an empty entry) in an effort-level list
// is meaningless and is rejected; "off" as DefaultEffort normalizes to
// empty. The pass is deterministic: providers and models are visited in
// sorted order so the first error reported is stable.
func normalizeModelCapabilities(cfg *Config) error {
	providerNames := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		providerNames = append(providerNames, name)
	}
	sort.Strings(providerNames)

	for _, name := range providerNames {
		pc := cfg.Providers[name]
		if len(pc.Models) == 0 {
			continue
		}
		modelNames := make([]string, 0, len(pc.Models))
		for model := range pc.Models {
			modelNames = append(modelNames, model)
		}
		sort.Strings(modelNames)

		for _, model := range modelNames {
			mc := pc.Models[model]
			defaultEffort, err := NormalizeEffort(mc.DefaultEffort)
			if err != nil {
				return fmt.Errorf("provider %q model %q default_effort: %w", name, model, err)
			}
			mc.DefaultEffort = defaultEffort

			cacheTTL, err := normalizeCacheTTL(mc.CacheTTL)
			if err != nil {
				return fmt.Errorf("provider %q model %q cache_ttl: %w", name, model, err)
			}
			mc.CacheTTL = cacheTTL

			if len(mc.EffortLevels) > 0 {
				levels := make([]string, 0, len(mc.EffortLevels))
				seen := make(map[string]bool, len(mc.EffortLevels))
				for _, raw := range mc.EffortLevels {
					level, err := NormalizeEffort(raw)
					if err != nil {
						return fmt.Errorf("provider %q model %q effort_levels: %w", name, model, err)
					}
					if level == "" {
						return fmt.Errorf("provider %q model %q effort_levels: %q is not a level (omit it or clear the list for off)", name, model, raw)
					}
					if seen[level] {
						continue
					}
					seen[level] = true
					levels = append(levels, level)
				}
				mc.EffortLevels = levels
			}
			pc.Models[model] = mc
		}
		cfg.Providers[name] = pc
	}
	return nil
}

// normalizeCacheTTL canonicalizes the prompt-cache lifetime of a model.
//
// An empty value and "5m" both mean the default five-minute cache; "1h"
// asks for the extended lifetime (which sends the extended-cache-ttl beta
// header). Any other value fails the load loudly instead of silently running
// with a lifetime the user did not ask for.
func normalizeCacheTTL(raw string) (string, error) {
	switch ttl := strings.ToLower(strings.TrimSpace(raw)); ttl {
	case "":
		return "", nil
	case "5m", "1h":
		return ttl, nil
	default:
		return "", fmt.Errorf("unknown cache TTL %q (want 5m or 1h)", raw)
	}
}

// CacheTTLFor returns the canonical prompt-cache TTL declared for a model of
// a provider, or "" when none is declared.
//
// The lookup walks the same candidate keys as the capability override:
// providerModelCandidates(providerName, model) — the provider-qualified key
// first, then the model string, then its bare part — and returns the first
// non-empty cache_ttl found, so a slash-bearing model id such as
// "vendor/model" resolves a declaration stored under "provider/vendor/model".
func (c Config) CacheTTLFor(providerName, model string) string {
	pc, ok := c.Providers[providerName]
	if !ok {
		return ""
	}
	for _, candidate := range providerModelCandidates(providerName, model) {
		mc, ok := pc.Models[candidate]
		if !ok || mc.CacheTTL == "" {
			continue
		}
		ttl, err := normalizeCacheTTL(mc.CacheTTL)
		if err != nil {
			return ""
		}
		return ttl
	}
	return ""
}

// CapabilityOverrideFor returns the capability override declared in the
// configuration for a (provider, model) pair.
//
// The candidate resolution follows ContextWindowFor: when providerName is
// empty a qualified model names its own provider and a bare one resolves
// through the default provider and then a unique declaration across
// providers (an ambiguous bare declaration returns false). With an explicit
// provider only that provider's declarations are considered, with the
// provider-qualified key (provider/model) ahead of the model id and its
// bare part: a provider whose model ids themselves contain a slash (an
// OpenRouter model "anthropic/claude-sonnet-4.5") may store the declaration
// under "openrouter/anthropic/claude-sonnet-4.5", which is the same full
// string ContextWindowFor("openrouter/anthropic/claude-sonnet-4.5") walks.
// Each capability field is resolved independently across the candidate
// keys in that order: the first positive context window, the first
// non-empty effort-level list and the first non-empty default effort.
// ok is false when no candidate sets any of the three fields.
func (c Config) CapabilityOverrideFor(providerName, model string) (provider.CapabilityOverride, bool) {
	if providerName == "" {
		if strings.Contains(model, "/") {
			name, _, _ := strings.Cut(model, "/")
			pc, ok := c.Providers[name]
			if !ok {
				return provider.CapabilityOverride{}, false
			}
			return declaredOverride(pc, model, modelName(model))
		}

		if _, pc, ok := c.providerForBareModel(model); ok {
			if override, ok := declaredOverride(pc, model, model); ok {
				return override, true
			}
		}
		// A bare model may not be declared by the default provider. A
		// declaration by exactly one provider is still unambiguous; two
		// declarations are not, and return false rather than a random one.
		var found provider.CapabilityOverride
		count := 0
		for _, pc := range c.Providers {
			if override, ok := declaredOverride(pc, model, model); ok {
				found = override
				count++
			}
		}
		if count == 1 {
			return found, true
		}
		return provider.CapabilityOverride{}, false
	}

	pc, ok := c.Providers[providerName]
	if !ok {
		return provider.CapabilityOverride{}, false
	}
	return declaredOverride(pc, providerModelCandidates(providerName, model)...)
}

// providerModelCandidates mirrors declaredWindow's candidate walk for an
// explicit provider:
//
//   - a bare model id is tried as the qualified "provider/model" key first,
//     then as the bare key;
//   - a model id that already contains a slash (e.g. an OpenRouter model
//     "anthropic/claude-sonnet-4.5") is tried under "provider/" + model
//     (the full string ContextWindowFor walks when given
//     "openrouter/anthropic/claude-sonnet-4.5"), then as the model string
//     itself, then as its bare part.
//
// Duplicates are removed preserving order: a model already carrying the
// provider prefix does not get it prepended twice, and a bare model's bare
// part is not appended a second time.
func providerModelCandidates(providerName, model string) []string {
	candidates := make([]string, 0, 3)
	appendUnique := func(candidate string) {
		for _, existing := range candidates {
			if existing == candidate {
				return
			}
		}
		candidates = append(candidates, candidate)
	}
	if !strings.Contains(model, "/") {
		appendUnique(providerName + "/" + model)
		appendUnique(model)
		return candidates
	}
	if !strings.HasPrefix(model, providerName+"/") {
		appendUnique(providerName + "/" + model)
	}
	appendUnique(model)
	appendUnique(modelName(model))
	return candidates
}

// declaredOverride resolves each capability field independently across the
// candidate keys in precedence order, mirroring declaredWindow's candidate
// walk (first candidate with a positive field).
//
// A qualified key that declares only a context window therefore does not
// hide effort levels declared by the bare key: ContextWindow comes from
// the first candidate with ContextWindow > 0, EffortLevels from the first
// candidate with a non-empty list, DefaultEffort from the first candidate
// with a non-empty value. found is true iff any field came from any
// candidate.
//
// After Load, DefaultEffort is already normalized per key (a file's "off"
// became empty) and mergeProvider resolved an explicit higher-layer "off"
// against a lower layer before normalization, so this walk only sees the
// final per-key values. A Config built by hand may still carry "off"; it
// is non-empty, wins the walk by the same precedence, and ResolveCapabilities
// normalizes it to empty at resolution time.
func declaredOverride(pc ProviderConfig, candidates ...string) (provider.CapabilityOverride, bool) {
	var override provider.CapabilityOverride
	for _, candidate := range candidates {
		mc, ok := pc.Models[candidate]
		if !ok {
			continue
		}
		if override.ContextWindow == 0 && mc.ContextWindow > 0 {
			override.ContextWindow = mc.ContextWindow
		}
		if len(override.EffortLevels) == 0 && len(mc.EffortLevels) > 0 {
			override.EffortLevels = append([]string(nil), mc.EffortLevels...)
		}
		if override.DefaultEffort == "" && mc.DefaultEffort != "" {
			override.DefaultEffort = mc.DefaultEffort
		}
	}
	if override.ContextWindow == 0 && len(override.EffortLevels) == 0 && override.DefaultEffort == "" {
		return provider.CapabilityOverride{}, false
	}
	return override, true
}
