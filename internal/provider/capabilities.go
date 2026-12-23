package provider

import "strings"

// CapabilityOverride carries the capability values declared in the user's
// configuration for one model. A zero field leaves the embedded value in
// place; a non-zero field replaces it.
type CapabilityOverride struct {
	// ContextWindow replaces the catalog context window when positive.
	ContextWindow int `json:"context_window,omitempty"`
	// EffortLevels replaces the catalog effort levels when non-empty.
	// Values are normalized, filtered to the canonical vocabulary and
	// sorted in canonical order.
	EffortLevels []string `json:"effort_levels,omitempty"`
	// DefaultEffort replaces the informational default effort when
	// non-empty. "off" clears it. It is never auto-sent.
	DefaultEffort string `json:"default_effort,omitempty"`
}

// canonicalEffortLevels returns the effort vocabulary in ascending order.
//
// "off" is not a level: it is the empty requested value (nothing sent).
// "none" is a distinct explicit level some providers accept.
func canonicalEffortLevels() []string {
	return []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
}

// effortRank returns the canonical position of an effort level.
func effortRank(level string) (int, bool) {
	for i, candidate := range canonicalEffortLevels() {
		if level == candidate {
			return i, true
		}
	}
	return 0, false
}

// normalizeEffortToken lowercases and trims an effort token. "off" and the
// empty string normalize to "", true (meaning off); a canonical level is
// returned verbatim; anything else is reported invalid.
func normalizeEffortToken(value string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" || normalized == "off" {
		return "", true
	}
	if _, ok := effortRank(normalized); ok {
		return normalized, true
	}
	return "", false
}

// canonicalizeLevels filters levels to the canonical vocabulary, dedupes
// them and returns them in ascending canonical order. Unknown values and
// the empty/off token are dropped; nil means no valid level was given.
func canonicalizeLevels(levels []string) []string {
	seen := make(map[string]bool, len(levels))
	for _, raw := range levels {
		level, ok := normalizeEffortToken(raw)
		if !ok || level == "" {
			continue
		}
		seen[level] = true
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for _, level := range canonicalEffortLevels() {
		if seen[level] {
			out = append(out, level)
		}
	}
	return out
}

// CapabilitiesFor returns the capabilities of a model.
//
// The search order is: an embedded snapshot record (exact pair, qualified
// or OpenRouter mirror alias, canonical id), then the legacy family
// heuristic as a demoted fallback. ok is true only when a snapshot record
// was found; a heuristic record and the zero record return ok false. A
// heuristic record still carries ReasoningKind "budget" or "effort" with
// the legacy low/medium/high levels when the family is a known reasoning
// family, and "none" otherwise, so callers can tell a guess from an
// unknown model without a separate provenance field.
//
// The heuristic never invents levels beyond the legacy low/medium/high,
// and an Ollama model is always "none". Configured is always false here;
// only ResolveCapabilities applies a configuration override and sets it.
func CapabilitiesFor(providerName, model string) (CatalogModel, bool) {
	if entry, ok := lookupSnapshot(providerName, model); ok {
		return entry, true
	}
	return heuristicCapabilities(providerName, model), false
}

// heuristicCapabilities is the legacy family guess used when the snapshot
// has no record. It detects only the reasoning kind and the legacy levels;
// it carries no window or price.
func heuristicCapabilities(providerName, model string) CatalogModel {
	record := CatalogModel{
		Provider:      providerName,
		Model:         model,
		ReasoningKind: "none",
	}
	if providerName == "ollama" || !legacyFamilySupportsEffort(providerName, model) {
		return record
	}
	record.EffortLevels = []string{"low", "medium", "high"}
	if IsClaudeModel(model) {
		record.ReasoningKind = "budget"
	} else {
		record.ReasoningKind = "effort"
	}
	return record
}

// ResolveCapabilities resolves the capabilities of a model and applies a
// configuration override.
//
// A non-positive ContextWindow leaves the resolved window untouched; a
// positive one replaces it. A non-empty EffortLevels replaces the effort
// levels (normalized to the canonical vocabulary), marks the record
// Configured, and sets ReasoningKind to "effort" when it was "none",
// empty or "toggle"; a "budget" or "effort" kind is preserved, because
// Claude is a budget model that still carries effort levels. A non-empty
// DefaultEffort is normalized and recorded on the returned record only: an
// empty requested effort stays off and ClampEffort still returns "". ok
// keeps the CapabilitiesFor meaning: true iff a snapshot record was found
// (an override on an unknown model is applied to the heuristic record but
// does not make ok true); Configured is orthogonal to ok and is true only
// when override EffortLevels were applied.
func ResolveCapabilities(providerName, model string, override *CapabilityOverride) (CatalogModel, bool) {
	record, found := CapabilitiesFor(providerName, model)
	if override == nil {
		return record, found
	}
	if override.ContextWindow > 0 {
		record.ContextWindow = override.ContextWindow
	}
	if levels := canonicalizeLevels(override.EffortLevels); len(levels) > 0 {
		record.EffortLevels = levels
		record.Configured = true
		if record.ReasoningKind == "" || record.ReasoningKind == "none" || record.ReasoningKind == "toggle" {
			record.ReasoningKind = "effort"
		}
	}
	if override.DefaultEffort != "" {
		if normalized, ok := normalizeEffortToken(override.DefaultEffort); ok {
			record.DefaultEffort = normalized
		}
	}
	return record, found
}

// ClampEffort returns the highest effort level the model supports at or
// below the requested level, or "" when no level may be sent.
//
// The requested value is normalized ("off" and empty mean off and yield
// ""); "none" is an explicit level. An unknown requested value yields "".
// Levels below the lowest supported level yield "" (nothing is sent). When
// EffortLevels is empty the result is "" regardless of ReasoningKind:
// this function answers which level string may be sent on the wire, and
// the wire code must inspect ReasoningKind itself (for example a "toggle"
// model has no level string to send).
func ClampEffort(providerName, model, requested string) string {
	return ClampEffortWithOverride(providerName, model, requested, nil)
}

// ClampEffortFor returns the highest effort level the record supports at
// or below the requested level, or "" when no level may be sent.
//
// Unlike ClampEffort it clamps against an already resolved record, so a
// caller that needs other fields of the record (the reasoning kind, the
// output limit) can resolve it once. The requested value is normalized
// ("off" and empty mean off and yield ""); "none" is an explicit level. An
// unknown requested value yields "". Levels below the lowest supported
// level yield "" (nothing is sent). When EffortLevels is empty the result
// is "" regardless of ReasoningKind: this function answers which level
// string may be sent on the wire, and the wire code must inspect
// ReasoningKind itself (for example a "toggle" model has no level string to
// send).
func ClampEffortFor(record CatalogModel, requested string) string {
	requestedLevel := CanonicalEffortLevel(requested)
	if requestedLevel == "" {
		return ""
	}
	requestedRank, ok := effortRank(requestedLevel)
	if !ok {
		return ""
	}
	if len(record.EffortLevels) == 0 {
		return ""
	}
	best := ""
	bestRank := -1
	for _, supported := range record.EffortLevels {
		rank, ok := effortRank(supported)
		if !ok || rank > requestedRank || rank <= bestRank {
			continue
		}
		best = supported
		bestRank = rank
	}
	return best
}

// CanonicalEffortLevel returns the canonical effort level a requested value
// names: "", "none", "minimal", "low", "medium", "high", "xhigh" or "max".
//
// Empty, "off" and an unknown value return "". "none" is a distinct
// explicit level, not an alias for off.
func CanonicalEffortLevel(requested string) string {
	level, ok := normalizeEffortToken(requested)
	if !ok {
		return ""
	}
	return level
}

// ClampEffortWithOverride is ClampEffort with a configuration override
// applied first through ResolveCapabilities.
func ClampEffortWithOverride(providerName, model, requested string, override *CapabilityOverride) string {
	record, _ := ResolveCapabilities(providerName, model, override)
	return ClampEffortFor(record, requested)
}

// LegacyThinkingBudget maps an effort level to the legacy Anthropic thinking
// budget of the heuristic translation: low 2048, medium 8192, high 32768.
// Zero means no budget: off, none, or a level the legacy map does not know.
//
// It is the single source of the legacy mapping: both the Anthropic client
// and the format-aware effort sendability check call it.
func LegacyThinkingBudget(level string) int {
	switch level {
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 32768
	default:
		return 0
	}
}

// LegacyMappedEffort maps an effort level to the legacy scaled effort of the
// Anthropic-wire GLM and Kimi endpoints: low→low, medium→high, high→max.
// Empty means no mapped level: off, none, or a value outside that scale.
func LegacyMappedEffort(level string) string {
	switch level {
	case "low":
		return "low"
	case "medium":
		return "high"
	case "high":
		return "max"
	default:
		return ""
	}
}

// LegacyReasoningEffortValue maps an effort level to the value the legacy
// OpenAI-wire heuristic sends for a model family: GLM and Kimi accept low,
// high and max, so low→low, medium→high and high→max while every other
// level is sent verbatim; every other family takes the level verbatim.
func LegacyReasoningEffortValue(model, level string) string {
	if IsGLMModel(model) || IsKimiModel(model) {
		if mapped := LegacyMappedEffort(level); mapped != "" {
			return mapped
		}
	}
	return level
}

// EffortSendableFor reports whether the wire layer would send a reasoning
// setting for requested on the resolved capabilities of a model, with a
// configuration override applied first through ResolveCapabilities.
//
// It infers the wire format from the embedded catalog by providerName, then
// by the resolved record's provider, and falls back to "" (unknown, which
// takes the conservative answer) when neither names a catalog provider. The
// agent loop has no configuration and uses this form; the session layer
// owns the override-aware answer and the wire format of a configured
// provider, so it calls EffortSendableForFormat with the configured
// api_type.
func EffortSendableFor(providerName, model, requested string, override *CapabilityOverride) bool {
	record, found := ResolveCapabilities(providerName, model, override)
	apiType := catalogAPIType(providerName)
	if apiType == "" {
		apiType = catalogAPIType(record.Provider)
	}
	return EffortSendable(record, found, providerName, apiType, model, requested)
}

// EffortSendableForFormat is EffortSendableFor with an explicit wire format:
// "anthropic" or "openai", and "" when the format is unknown.
//
// The session layer calls it with the api_type of the configured provider
// (falling back to the catalog by providerName, else ""), because a custom
// provider's wire format is not visible in the embedded catalog.
func EffortSendableForFormat(providerName, apiType, model, requested string, override *CapabilityOverride) bool {
	record, found := ResolveCapabilities(providerName, model, override)
	return EffortSendable(record, found, providerName, apiType, model, requested)
}

// catalogAPIType returns the wire format of a catalog provider, or "" when
// the name is not in the embedded catalog.
func catalogAPIType(providerName string) string {
	if providerName == "" {
		return ""
	}
	if cat, ok := CatalogProviderByName(providerName); ok {
		return cat.APIType
	}
	return ""
}

// EffortSendable reports whether the wire layer would send a reasoning
// setting for requested on an already resolved capability record.
//
// found is the second result of CapabilitiesFor or ResolveCapabilities:
// true for a record from the embedded snapshot, false for the legacy family
// heuristic. record.Configured moves a heuristic record whose effort levels
// came from a configuration override onto the capability path, like the wire
// clients do. apiType is the wire format ("anthropic", "openai" or ""
// unknown) and model is the model id the family predicates read.
//
// The rules mirror the wire translation of the clients exactly:
//
//   - off (empty or "off") is always allowed: nothing is sent by
//     definition, so every model supports it;
//   - an Ollama provider never receives an effort, whatever its record
//     says;
//   - on the capability path (a snapshot record or a configured one):
//     an "effort" record, and a "budget" record that carries levels, send
//     the clamped level when there is one, except that "none" is suppressed
//     on every wire but OpenAI (the Anthropic wire sends no block for it, an
//     unknown format is conservative); a "budget" record without levels
//     derives a thinking budget from the requested level on the Anthropic
//     wire only (the OpenAI wire sends nothing for it); a "toggle" record
//     sends only on the Anthropic wire of Z.ai, for a non-none level;
//   - on the legacy heuristic path: the Anthropic wire mirrors the family
//     branches of applyHeuristicReasoning (Claude budget through
//     LegacyThinkingBudget, GLM/Kimi through LegacyMappedEffort, nothing
//     else); the OpenAI wire mirrors the client gate (SupportsEffortFor,
//     Claude excluded, LegacyReasoningEffortValue non-empty); an unknown
//     format sends nothing.
func EffortSendable(record CatalogModel, found bool, providerName, apiType, model, requested string) bool {
	level, ok := normalizeEffortToken(requested)
	if !ok {
		return false
	}
	if level == "" {
		return true
	}
	if providerName == "ollama" {
		return false
	}
	if model == "" {
		model = record.Model
	}
	if found || record.Configured {
		switch record.ReasoningKind {
		case "effort":
			return effortLevelSendable(record, level, apiType)
		case "budget":
			if len(record.EffortLevels) > 0 {
				return effortLevelSendable(record, level, apiType)
			}
			return apiType == "anthropic" && level != "none"
		case "toggle":
			return apiType == "anthropic" && providerName == "zai" && level != "none"
		default:
			return false
		}
	}
	switch apiType {
	case "anthropic":
		if record.ReasoningKind != "budget" && record.ReasoningKind != "effort" {
			return false
		}
		switch {
		case IsClaudeModel(model):
			return LegacyThinkingBudget(level) > 0
		case IsGLMModel(model):
			return LegacyMappedEffort(level) != ""
		case IsKimiModel(model):
			return LegacyMappedEffort(level) != ""
		default:
			return false
		}
	case "openai":
		return SupportsEffortFor(providerName, model) &&
			!IsClaudeModel(model) &&
			LegacyReasoningEffortValue(model, level) != ""
	default:
		return false
	}
}

// effortLevelSendable reports whether a clamped level is sent for a
// capability record on the given wire format.
func effortLevelSendable(record CatalogModel, level, apiType string) bool {
	clamp := ClampEffortFor(record, level)
	if clamp == "" {
		return false
	}
	if clamp == "none" && apiType != "openai" {
		return false
	}
	return true
}
