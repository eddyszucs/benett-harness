package cli

import (
	"github.com/eddyszucs/benett-harness/internal/config"
)

// LoadConfig loads the configuration of a session for a trust
// decision: a trusted project loads with the project layer, an
// untrusted one without it.
func LoadConfig(paths config.Paths, trusted bool, profile string) (config.Config, error) {
	if trusted {
		return config.LoadWithProfile(paths, profile)
	}
	return config.LoadSafeWithProfile(paths, profile)
}
