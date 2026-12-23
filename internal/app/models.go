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

// ModelList returns the models of the session for the /models picker.
//
// The list is the union of the models declared by the configured providers
// and the models of the embedded catalog: a declared model carries the
// window of the configuration (which always wins), a catalog model fills
// the gaps, and the models of a catalog provider that is not configured
// are listed as unconfigured so the user sees what /connect would unlock.
// The provider is marked configured only when it is in the running
// registry, so a key saved after launch needs a restart.
func (s *Session) ModelList() []tui.ModelInfo {
	var entries []tui.ModelInfo
	seen := map[string]bool{}

	windowFor := func(providerName, model string, declared int) int {
		if declared > 0 {
			return declared
		}
		if window, ok := provider.CatalogWindow(providerName, model); ok {
			return window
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
	add := func(providerName, model string, window int, configured bool, source string) {
		qualified := providerName + "/" + model
		if seen[qualified] {
			return
		}
		seen[qualified] = true
		entries = append(entries, tui.ModelInfo{
			Qualified:  qualified,
			Provider:   providerName,
			Model:      model,
			Window:     window,
			Configured: configured,
			Source:     source,
		})
	}

	for _, providerName := range sortedProviderNames(s.Config.Providers) {
		pc := s.Config.Providers[providerName]
		configured := s.hasProvider(providerName)
		declared := map[string]bool{}
		for _, model := range sortedModelNames(pc.Models) {
			mc := pc.Models[model]
			declared[model] = true
			add(providerName, model, windowFor(providerName, model, mc.ContextWindow), configured, "config")
		}
		for _, cm := range provider.CatalogModels {
			if cm.Provider != providerName || declared[cm.Model] {
				continue
			}
			add(providerName, cm.Model, windowFor(providerName, cm.Model, 0), configured, modelSourceCatalogue)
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
			add(cp.Name, cm.Model, cm.ContextWindow, false, modelSourceCatalogue)
		}
	}

	// The model in use is always listed, even when the configuration
	// selected a bare or undeclared model.
	current := ""
	if s.Loop != nil {
		current = s.Loop.Model()
		if current != "" && !seen[current] {
			providerName, model := splitQualifiedModel(current)
			add(providerName, model, s.Loop.ContextWindow(), s.hasProvider(providerName), "config")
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
func (s *Session) SetEffort(level string) (supported bool, err error) {
	if s.Loop == nil {
		return false, fmt.Errorf("no agent loop configured")
	}
	supported, err = s.Loop.SetEffort(level)
	if err != nil {
		return false, err
	}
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
