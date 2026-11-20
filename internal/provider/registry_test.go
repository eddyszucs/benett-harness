package provider

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// registryStubProvider is a provider that only knows its own name. The
// registry is about the routing, not about the model call.
type registryStubProvider struct {
	name string
}

// Name implements Provider.
func (p *registryStubProvider) Name() string { return p.name }

// Complete implements Provider.
func (p *registryStubProvider) Complete(context.Context, Request) (*Response, error) {
	return nil, errors.New("the stub provider does not talk to a model")
}

// ContextWindow implements Provider.
func (p *registryStubProvider) ContextWindow(string) int { return 0 }

func TestRegistryGetResolvesTheProviderOfAModel(t *testing.T) {
	anthropic := &registryStubProvider{name: "anthropic"}
	openrouter := &registryStubProvider{name: "openrouter"}
	r := NewRegistry(map[string]Provider{
		"anthropic":  anthropic,
		"openrouter": openrouter,
	})

	tests := []struct {
		name  string
		model string
		want  Provider
	}{
		{name: "a qualified model", model: "anthropic/claude-sonnet-4-5", want: anthropic},
		{name: "a model whose name holds a slash", model: "openrouter/meta/llama-3", want: openrouter},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.Get(tt.model)
			if err != nil {
				t.Fatalf("Get(%q): %v", tt.model, err)
			}
			if got != tt.want {
				t.Errorf("Get(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

func TestRegistryGetResolvesABareModelAgainstTheOnlyProvider(t *testing.T) {
	only := &registryStubProvider{name: "anthropic"}
	r := NewRegistry(map[string]Provider{"anthropic": only})

	got, err := r.Get("claude-sonnet-4-5")
	if err != nil {
		t.Fatalf("Get of a model without a provider prefix: %v (it must resolve against the only registered provider)", err)
	}
	if got != only {
		t.Errorf("Get = %v, want the only registered provider", got)
	}
}

func TestRegistryGetRejectsABareModelWhenSeveralProvidersAreRegistered(t *testing.T) {
	r := NewRegistry(map[string]Provider{
		"anthropic":  &registryStubProvider{name: "anthropic"},
		"openrouter": &registryStubProvider{name: "openrouter"},
	})

	got, err := r.Get("claude-sonnet-4-5")
	if err == nil {
		t.Fatalf("Get returned the provider %v: without a prefix the model is ambiguous", got)
	}

	var unknown *UnknownModelError
	if !errors.As(err, &unknown) {
		t.Fatalf("error = %v, want an *UnknownModelError", err)
	}
	if unknown.Model != "claude-sonnet-4-5" {
		t.Errorf("UnknownModelError.Model = %q, want %q", unknown.Model, "claude-sonnet-4-5")
	}
}

func TestRegistryGetRejectsAnUnknownModel(t *testing.T) {
	r := NewRegistry(map[string]Provider{"anthropic": &registryStubProvider{name: "anthropic"}})

	got, err := r.Get("nosuch/model")
	if err == nil {
		t.Fatalf("Get returned the provider %v for an unknown model", got)
	}

	var unknown *UnknownModelError
	if !errors.As(err, &unknown) {
		t.Fatalf("error = %v, want an *UnknownModelError", err)
	}
	if unknown.Model != "nosuch/model" {
		t.Errorf("UnknownModelError.Model = %q, want %q", unknown.Model, "nosuch/model")
	}
	if !slices.Equal(unknown.Known, []string{"anthropic"}) {
		t.Errorf("UnknownModelError.Known = %v, want [anthropic]", unknown.Known)
	}
	if !strings.Contains(err.Error(), "anthropic") {
		t.Errorf("error = %q, want it to name the known providers", err)
	}
}

func TestRegistryGetRejectsAnEmptyModel(t *testing.T) {
	r := NewRegistry(map[string]Provider{"anthropic": &registryStubProvider{name: "anthropic"}})

	got, err := r.Get("")
	if err == nil {
		t.Fatalf("Get returned the provider %v for an empty model", got)
	}
	if !strings.Contains(err.Error(), "no model") {
		t.Errorf("error = %q, want it to say that no model was given", err)
	}
}

func TestRegistryNamesAreSorted(t *testing.T) {
	r := NewRegistry(map[string]Provider{
		"openrouter": &registryStubProvider{name: "openrouter"},
		"anthropic":  &registryStubProvider{name: "anthropic"},
		"minimax":    &registryStubProvider{name: "minimax"},
	})

	want := []string{"anthropic", "minimax", "openrouter"}
	if got := r.Names(); !slices.Equal(got, want) {
		t.Errorf("Names = %v, want %v", got, want)
	}
}

func TestRegistryWithoutProviders(t *testing.T) {
	r := NewRegistry(nil)

	if _, err := r.Get("anthropic/claude-sonnet-4-5"); err == nil {
		t.Fatal("Get returned no error although no provider is registered")
	} else if !strings.Contains(err.Error(), "no providers are configured") {
		t.Errorf("error = %q, want it to say that no provider is configured", err)
	}
}
