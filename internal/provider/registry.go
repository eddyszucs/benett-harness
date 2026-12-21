package provider

import (
	"fmt"
	"sort"
	"strings"
)

// Registry routes a model to the provider that serves it.
//
// The registry is built explicitly and injected; there is no global
// registry, so a test can wire two providers and assert the routing.
type Registry struct {
	providers map[string]Provider
}

// NewRegistry returns a registry over the given providers, keyed by their
// routing name.
func NewRegistry(providers map[string]Provider) *Registry {
	if providers == nil {
		providers = map[string]Provider{}
	}
	return &Registry{providers: providers}
}

// Get returns the provider that serves a model.
//
// A model is "provider/model". A model without a prefix resolves against
// the default provider, which is the only provider of the registry.
//
// An unknown model is an error that names the known ones: a silent
// fallback would send the session to a model the user did not choose.
func (r *Registry) Get(model string) (Provider, error) {
	if model == "" {
		return nil, fmt.Errorf("provider: no model given")
	}

	name := model
	if idx := strings.Index(model, "/"); idx >= 0 {
		name = model[:idx]
	}

	p, ok := r.providers[name]
	if ok {
		return p, nil
	}

	// A bare model names no provider. When the registry holds exactly
	// one provider, that provider is the one that serves it.
	if !strings.Contains(model, "/") && len(r.providers) == 1 {
		for _, only := range r.providers {
			return only, nil
		}
	}

	return nil, &UnknownModelError{Model: model, Known: r.Names()}
}

// Lookup returns the provider registered under a routing name.
func (r *Registry) Lookup(name string) (Provider, bool) {
	p, ok := r.providers[name]
	return p, ok
}

// Names returns the routing names of the registered providers, sorted.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.providers))
	for name := range r.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// UnknownModelError is returned when a model names a provider that is not
// registered.
type UnknownModelError struct {
	// Model is the model that was asked for.
	Model string
	// Known are the registered provider names.
	Known []string
}

// Error implements the error interface.
func (e *UnknownModelError) Error() string {
	if len(e.Known) == 0 {
		return "unknown model " + e.Model + ": no providers are configured"
	}
	return "unknown model " + e.Model + ": known providers are " + strings.Join(e.Known, ", ")
}
