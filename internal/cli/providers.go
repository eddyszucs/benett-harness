package cli

import (
	"sort"

	"github.com/eddyszucs/benett-harness/internal/config"
)

// SortedProviderNames returns the provider names of a provider map, sorted.
func SortedProviderNames(providers map[string]config.ProviderConfig) []string {
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// KeyEnvName returns the environment variable the API key is read from.
func KeyEnvName(pc config.ProviderConfig, providerName string) string {
	if pc.APIKeyEnv != "" {
		return pc.APIKeyEnv
	}
	// The name is the one the configuration reads, so the message that
	// tells the user which variable to set names a variable that exists.
	return config.KeyEnvName(providerName)
}
