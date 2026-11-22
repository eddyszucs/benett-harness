package config

import "errors"

// ErrNoModel is returned when no model is configured anywhere.
var ErrNoModel = errors.New("no model configured")
