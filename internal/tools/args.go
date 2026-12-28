package tools

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

// Argument coercion helpers shared by the tools: the tolerant readers
// every tool uses to take its arguments apart. They live in their own
// file, not inside a tool implementation, because a new tool should
// not have to find them buried in the filesystem tools.

// requireString returns a required string argument. An empty value is only
// rejected when the argument must carry a value.
func requireString(tool string, args map[string]any, key string, allowEmpty ...bool) (string, error) {
	value, ok := args[key]
	if !ok {
		return "", fmt.Errorf("%s: missing required argument %q", tool, key)
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s: %s: expected a string, got %T", tool, key, value)
	}
	if s == "" && !allowsEmpty(allowEmpty) {
		return "", fmt.Errorf("%s: %s: must not be empty", tool, key)
	}
	return s, nil
}

// optionalString returns an optional string argument, or the default.
func optionalString(tool string, args map[string]any, key, def string) (string, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return def, nil
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s: %s: expected a string, got %T", tool, key, value)
	}
	if s == "" {
		return def, nil
	}
	return s, nil
}

// optionalStringSlice returns an optional list of strings. A missing
// argument yields an empty list.
func optionalStringSlice(tool string, args map[string]any, key string) ([]string, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return nil, nil
	}

	switch list := value.(type) {
	case []string:
		return list, nil
	case []any:
		out := make([]string, 0, len(list))
		for i, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s: %s[%d]: expected a string, got %T", tool, key, i, item)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%s: %s: expected a list of strings, got %T", tool, key, value)
	}
}

// optionalInt returns an optional integer argument.
func optionalInt(tool string, args map[string]any, key string) (int, bool, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return 0, false, nil
	}
	switch n := value.(type) {
	case int:
		return n, true, nil
	case int64:
		return int(n), true, nil
	case float64:
		if n != math.Trunc(n) {
			return 0, false, fmt.Errorf("%s: %s: expected an integer, got %v", tool, key, n)
		}
		return int(n), true, nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false, fmt.Errorf("%s: %s: expected an integer, got %q", tool, key, n.String())
		}
		return int(i), true, nil
	default:
		return 0, false, fmt.Errorf("%s: %s: expected an integer, got %T", tool, key, value)
	}
}

// optionalBool returns an optional boolean argument.
func optionalBool(tool string, args map[string]any, key string) (bool, bool, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return false, false, nil
	}
	switch b := value.(type) {
	case bool:
		return b, true, nil
	case string:
		parsed, err := strconv.ParseBool(b)
		if err != nil {
			return false, false, fmt.Errorf("%s: %s: expected a boolean, got %q", tool, key, b)
		}
		return parsed, true, nil
	default:
		return false, false, fmt.Errorf("%s: %s: expected a boolean, got %T", tool, key, value)
	}
}

// allowsEmpty reports whether the caller tolerates an empty string.
func allowsEmpty(allowEmpty []bool) bool {
	return len(allowEmpty) > 0 && allowEmpty[0]
}
