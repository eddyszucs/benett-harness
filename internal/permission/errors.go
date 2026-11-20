package permission

import "errors"

// ErrUnknownMode is returned when a permission mode string is not one of the
// four known modes.
var ErrUnknownMode = errors.New("unknown permission mode")
