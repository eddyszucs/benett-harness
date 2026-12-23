package app

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// modelSourceCatalogue is the source tag of a model that comes from the
// embedded model table and not from the configuration of the user.
const modelSourceCatalogue = "catalogue" //nolint:misspell // the feature contract names this tag "catalogue"

// capabilityOverrideFor returns the configuration capability override of a
// model, or nil when the configuration declares none.
func (s *Session) capabilityOverrideFor(providerName, model string) *provider.CapabilityOverride {
	if o, ok := s.Config.CapabilityOverrideFor(providerName, model); ok {
		return &o
	}
	return nil
}

// resolvedCapabilities returns the capability record of a model with the
// configuration override applied: the embedded snapshot record or the
// legacy family heuristic, with declared context_window, effort_levels and
// default_effort values replacing the resolved ones.
func (s *Session) resolvedCapabilities(providerName, model string) (provider.CatalogModel, bool) {
	return provider.ResolveCapabilities(providerName, model, s.capabilityOverrideFor(providerName, model))
}

// apiTypeFor returns the wire format of a provider: the api_type of its
// configuration when declared, else the embedded catalog entry, else ""
// for an unknown format.
func (s *Session) apiTypeFor(providerName string) string {
	if pc, ok := s.Config.Providers[providerName]; ok && pc.APIType != "" {
		return pc.APIType
	}
	if cat, ok := provider.CatalogProviderByName(providerName); ok {
		return cat.APIType
	}
	return ""
}

// effortDisplayLevels returns the effort levels the picker offers for a
// model on a wire format. The structural source depends on the reasoning
// kind: the recorded levels of an "effort" record, or of a "budget" record
// that carries levels, dropping "none" whenever the wire does not send it
// (every format but OpenAI); a "budget" record without levels derives the
// legacy low/medium/high levels on the Anthropic wire only; a toggle-only or
// reasoning-less record has no candidates. Every candidate is then filtered
// through EffortSendableForFormat, so the picker never offers a level the
// wire would not send: a custom OpenAI-format provider serving a heuristic
// Claude model, an Anthropic-format provider serving a heuristic model the
// legacy translation has no branch for, or an Ollama provider with declared
// levels all show no levels instead of contradicting the supported note.
func effortDisplayLevels(providerName, apiType, model string, record provider.CatalogModel, override *provider.CapabilityOverride) []string {
	var candidates []string
	switch record.ReasoningKind {
	case "effort":
		candidates = record.EffortLevels
	case "budget":
		if len(record.EffortLevels) > 0 {
			candidates = record.EffortLevels
		} else if apiType == config.APITypeAnthropic {
			candidates = []string{"low", "medium", "high"}
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	out := make([]string, 0, len(candidates))
	for _, level := range candidates {
		if level == "none" && apiType != config.APITypeOpenAI {
			continue
		}
		if !provider.EffortSendableForFormat(providerName, apiType, model, level, override) {
			continue
		}
		out = append(out, level)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// EffortInfo returns the reasoning capability of the current model for the
// effort picker and its notes. The capabilities are resolved with the
// configuration override applied, and the levels are format-aware: the
// picker never offers a level the model's wire format would not send. The
// loop owns the effort setting; the session owns the override-aware and
// wire-format-aware capability answer.
func (s *Session) EffortInfo() tui.EffortInfo {
	if s.Loop == nil {
		return tui.EffortInfo{}
	}
	model := s.Loop.Model()
	providerName, bare := splitQualifiedModel(model)
	override := s.capabilityOverrideFor(providerName, bare)
	record, _ := s.resolvedCapabilities(providerName, bare)
	apiType := s.apiTypeFor(providerName)
	return tui.EffortInfo{
		Model:         model,
		Levels:        effortDisplayLevels(providerName, apiType, bare, record, override),
		ReasoningKind: record.ReasoningKind,
		DefaultEffort: record.DefaultEffort,
	}
}

// ModelList returns the models of the session for the /models picker.
//
// The list is the union of the models declared by the configured providers
// and the models of the embedded catalog: a declared model carries the
// window of the configuration (which always wins), a catalog model fills
// the gaps, and the models of a catalog provider that is not configured
// are listed as unconfigured so the user sees what /connect would unlock.
// The provider is marked configured only when it is in the running
// registry, so a key saved after launch needs a restart.
//
// The window of each row is the context window — declared config, then
// snapshot context, then the provider table — never the compaction window
// of a model with a separate input limit. The effort levels are the display
// levels of the row's wire format, filtered to the levels the wire would
// send (the same computation as the /effort picker); the reasoning kind is
// the resolved capability kind.
func (s *Session) ModelList() []tui.ModelInfo {
	var entries []tui.ModelInfo
	seen := map[string]bool{}

	windowFor := func(providerName, model string, record provider.CatalogModel) int {
		if record.ContextWindow > 0 {
			return record.ContextWindow
		}
		if s.providers != nil {
			if p, ok := s.providers.Lookup(providerName); ok {
				if window := p.ContextWindow(model); window > 0 {
					return window
				}
			}
		}
		return 0
	}
	add := func(providerName, model string, window int, configured bool, source string, record provider.CatalogModel, found bool) {
		qualified := providerName + "/" + model
		if seen[qualified] {
			return
		}
		seen[qualified] = true
		apiType := s.apiTypeFor(providerName)
		override := s.capabilityOverrideFor(providerName, model)
		entries = append(entries, tui.ModelInfo{
			Qualified:       qualified,
			Provider:        providerName,
			Model:           model,
			Window:          window,
			Configured:      configured,
			Source:          source,
			APIType:         apiType,
			EffortLevels:    effortDisplayLevels(providerName, apiType, model, record, override),
			ReasoningKind:   record.ReasoningKind,
			EffortHeuristic: !found && !record.Configured,
		})
	}

	for _, providerName := range sortedProviderNames(s.Config.Providers) {
		pc := s.Config.Providers[providerName]
		configured := s.hasProvider(providerName)
		declared := map[string]bool{}
		for _, model := range sortedModelNames(pc.Models) {
			mc := pc.Models[model]
			declared[model] = true
			record, found := s.resolvedCapabilities(providerName, model)
			// The declared window always wins over the resolved record.
			if mc.ContextWindow > 0 {
				record.ContextWindow = mc.ContextWindow
			}
			add(providerName, model, windowFor(providerName, model, record), configured, "config", record, found)
		}
		for _, cm := range provider.CatalogModels {
			if cm.Provider != providerName || declared[cm.Model] {
				continue
			}
			record, found := s.resolvedCapabilities(providerName, cm.Model)
			add(providerName, cm.Model, windowFor(providerName, cm.Model, record), configured, modelSourceCatalogue, record, found)
		}
	}
	for _, cp := range provider.CatalogProviders {
		if _, ok := s.Config.Providers[cp.Name]; ok {
			continue
		}
		for _, cm := range provider.CatalogModels {
			if cm.Provider != cp.Name {
				continue
			}
			add(cp.Name, cm.Model, cm.ContextWindow, false, modelSourceCatalogue, cm, true)
		}
	}

	// The model in use is always listed, even when the configuration
	// selected a bare or undeclared model.
	current := ""
	if s.Loop != nil {
		current = s.Loop.Model()
		if current != "" && !seen[current] {
			providerName, model := splitQualifiedModel(current)
			record, found := s.resolvedCapabilities(providerName, model)
			add(providerName, model, s.Loop.ContextWindow(), s.hasProvider(providerName), "config", record, found)
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Provider != entries[j].Provider {
			return entries[i].Provider < entries[j].Provider
		}
		return entries[i].Model < entries[j].Model
	})
	for i := range entries {
		entries[i].Current = entries[i].Qualified == current
	}
	// The current entry shows the effective window, which carries a
	// session-only override over the configured value.
	if s.Loop != nil && current != "" {
		for i := range entries {
			if entries[i].Current {
				if window := s.Loop.ContextWindow(); window > 0 {
					entries[i].Window = window
				}
				break
			}
		}
	}
	return entries
}

// SetModel switches the running session to another model mid-session and
// records the switch in the transcript. The conversation is untouched.
func (s *Session) SetModel(model string) (prev string, window int, err error) {
	if s.Loop == nil {
		return "", 0, fmt.Errorf("no agent loop configured")
	}
	prev, window, err = s.Loop.SetModel(model)
	if err != nil {
		return prev, window, err
	}
	if err := s.Loop.AppendEvent(session.Event{
		Type: session.EventModelSwitch,
		ModelSwitch: &session.ModelSwitchInfo{
			Model:         s.Loop.Model(),
			Effort:        s.Loop.Effort(),
			ContextWindow: s.Loop.ContextOverride(),
		},
	}); err != nil {
		return prev, window, fmt.Errorf("record the model switch: %w", err)
	}
	s.Model = s.Loop.Model()
	_, s.ModelName = splitQualifiedModel(s.Model)
	s.ContextWindow = window
	return prev, window, nil
}

// SetEffort sets the reasoning effort level of the running session and
// records the change in the transcript.
//
// The loop validates and stores the normalized request; the supported flag
// returned here is the override-aware and wire-format-aware answer of the
// session, computed with the configuration override applied and the
// api_type of the provider (a declared effort_levels list and the wire
// format both change what the wire would send). The loop's own SetEffort
// answer infers the format from the embedded catalog only.
func (s *Session) SetEffort(level string) (supported bool, err error) {
	if s.Loop == nil {
		return false, fmt.Errorf("no agent loop configured")
	}
	if _, err = s.Loop.SetEffort(level); err != nil {
		return false, err
	}
	providerName, model := splitQualifiedModel(s.Loop.Model())
	var override *provider.CapabilityOverride
	if o, ok := s.Config.CapabilityOverrideFor(providerName, model); ok {
		override = &o
	}
	supported = provider.EffortSendableForFormat(
		providerName, s.apiTypeFor(providerName), model, s.Loop.Effort(), override)
	if err := s.Loop.AppendEvent(session.Event{
		Type: session.EventModelSwitch,
		ModelSwitch: &session.ModelSwitchInfo{
			Model:         s.Loop.Model(),
			Effort:        s.Loop.Effort(),
			ContextWindow: s.Loop.ContextOverride(),
		},
	}); err != nil {
		return supported, fmt.Errorf("record the effort change: %w", err)
	}
	return supported, nil
}

// SetContextWindow sets a session-only context-window override in tokens
// and records the change in the transcript. Zero clears the override.
func (s *Session) SetContextWindow(tokens int) (effective int, override int, err error) {
	if s.Loop == nil {
		return 0, 0, fmt.Errorf("no agent loop configured")
	}
	effective, err = s.Loop.SetContextWindow(tokens)
	if err != nil {
		return 0, s.Loop.ContextOverride(), err
	}
	if err := s.Loop.AppendEvent(session.Event{
		Type: session.EventModelSwitch,
		ModelSwitch: &session.ModelSwitchInfo{
			Model:         s.Loop.Model(),
			Effort:        s.Loop.Effort(),
			ContextWindow: s.Loop.ContextOverride(),
		},
	}); err != nil {
		return effective, s.Loop.ContextOverride(), fmt.Errorf("record the context-window change: %w", err)
	}
	s.ContextWindow = effective
	return effective, s.Loop.ContextOverride(), nil
}

// ContextOverride returns the session-only context-window override in
// tokens, or 0 when there is none.
func (s *Session) ContextOverride() int {
	if s.Loop == nil {
		return 0
	}
	return s.Loop.ContextOverride()
}

// Effort returns the reasoning effort level of the running session, empty
// when it is off.
func (s *Session) Effort() string {
	if s.Loop == nil {
		return ""
	}
	return s.Loop.Effort()
}

// Providers returns the providers of the /connect picker: the embedded
// catalog plus the providers declared in the configuration and absent
// from the catalog, marked custom. Every credential value is a presence
// flag only; no value is ever read into the picker.
func (s *Session) Providers() []tui.ProviderInfo {
	var list []tui.ProviderInfo
	inCatalog := map[string]bool{}
	for _, cp := range provider.CatalogProviders {
		inCatalog[cp.Name] = true
		pc, hasConfig := s.Config.Providers[cp.Name]
		keyEnv := cp.KeyEnv
		baseURL := cp.BaseURL
		apiType := cp.APIType
		auth := cp.Auth
		if hasConfig {
			if pc.APIKeyEnv != "" {
				keyEnv = pc.APIKeyEnv
			}
			if pc.BaseURL != "" {
				baseURL = pc.BaseURL
			}
			if pc.APIType != "" {
				apiType = pc.APIType
			}
			if pc.Auth != "" {
				auth = pc.Auth
			}
		}
		if override := s.Config.OverrideBaseURL(cp.Name); override != "" {
			baseURL = override
		}
		list = append(list, tui.ProviderInfo{
			Name:        cp.Name,
			Label:       cp.Label,
			BaseURL:     baseURL,
			APIType:     apiType,
			KeyEnv:      keyEnv,
			Auth:        auth,
			EnvSet:      keyEnv != "" && os.Getenv(keyEnv) != "",
			KeyInConfig: apiKeyInUserConfig(s.Paths, cp.Name) || (hasConfig && pc.APIKey != ""),
			Configured:  s.hasProvider(cp.Name),
		})
	}
	for _, name := range sortedProviderNames(s.Config.Providers) {
		if inCatalog[name] {
			continue
		}
		pc := s.Config.Providers[name]
		keyEnv := pc.APIKeyEnv
		if keyEnv == "" {
			keyEnv = config.KeyEnvName(name)
		}
		baseURL := pc.BaseURL
		if override := s.Config.OverrideBaseURL(name); override != "" {
			baseURL = override
		}
		list = append(list, tui.ProviderInfo{
			Name:        name,
			Label:       "custom",
			BaseURL:     baseURL,
			APIType:     pc.APIType,
			KeyEnv:      keyEnv,
			Auth:        pc.Auth,
			EnvSet:      keyEnv != "" && os.Getenv(keyEnv) != "",
			KeyInConfig: apiKeyInUserConfig(s.Paths, name) || pc.APIKey != "",
			Configured:  s.hasProvider(name),
			Custom:      true,
		})
	}
	return list
}

// Connect saves an API key for a provider to the user configuration.
func (s *Session) Connect(providerName, key string) error {
	return SaveAPIKey(providerName, key)
}

// hasProvider reports whether a provider is in the running registry.
func (s *Session) hasProvider(name string) bool {
	if s.providers == nil {
		return false
	}
	_, ok := s.providers.Lookup(name)
	return ok
}

// lastModelSwitch returns the last model_switch event of a resumed
// transcript, or nil when there is none or it cannot be read.
func lastModelSwitch(paths config.Paths, ref, workDir string) *session.ModelSwitchInfo {
	store := session.NewStore(paths.SessionsDir())
	id, err := resolveSessionRef(store, ref, workDir)
	if err != nil {
		return nil
	}
	transcript, err := store.Open(id)
	if err != nil {
		return nil
	}
	return transcript.LastModelSwitch()
}

// splitQualifiedModel splits "provider/model" into its provider and model.
// A bare model has an empty provider and is its own model.
func splitQualifiedModel(qualified string) (providerName, model string) {
	if idx := strings.Index(qualified, "/"); idx >= 0 {
		return qualified[:idx], qualified[idx+1:]
	}
	return "", qualified
}

// sortedProviderNames returns the provider names of a provider map, sorted.
func sortedProviderNames(providers map[string]config.ProviderConfig) []string {
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// sortedModelNames returns the model names of a model map, sorted.
func sortedModelNames(models map[string]config.ModelConfig) []string {
	names := make([]string, 0, len(models))
	for name := range models {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
