// Argument validation against the subset of JSON Schema the harness uses.
//
// The tools declare their arguments in JSON Schema, and a model that calls a
// tool with a wrong type or a missing argument is reported before the tool
// runs. The validator covers what the schemas of the harness and of the MCP
// servers declare — required, type, enum, nested properties, items and
// additionalProperties: false — and ignores everything else: a schema key the
// validator does not understand is not a reason to refuse a call.

package tools

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// ValidateArgs checks the arguments of a tool call against a JSON Schema.
//
// An empty or unknown schema is a no-op. A nil args map is treated as an
// empty one, so a missing required argument is reported. The error messages
// are bare, without the name of the tool: the caller adds it.
func ValidateArgs(schema map[string]any, args map[string]any) error {
	if len(schema) == 0 {
		return nil
	}
	if args == nil {
		args = map[string]any{}
	}
	return validateValue(schema, args, "")
}

// validateValue checks one value against its subschema. path is the dotted
// location of the value ("config.retries", "paths[1]"), empty at the root.
func validateValue(schema map[string]any, value any, path string) error {
	if len(schema) == 0 {
		return nil
	}

	if want, ok := schemaType(schema); ok {
		if !matchesType(want, value) {
			return fmt.Errorf("%sexpected %s, got %s", pathPrefix(path), article(want), jsonTypeWord(value))
		}
	}

	if allowed, ok := enumValues(schema["enum"]); ok {
		if !inEnum(value, allowed) {
			return fmt.Errorf("%svalue %s is not one of %s",
				pathPrefix(path), renderEnumValue(value), renderAllowed(allowed))
		}
	}

	switch v := value.(type) {
	case map[string]any:
		if err := validateObject(schema, v, path); err != nil {
			return err
		}
	case []any:
		if err := validateItems(schema, v, path); err != nil {
			return err
		}
	}

	return nil
}

// validateObject applies required, additionalProperties and properties to a
// value that is an object.
func validateObject(schema map[string]any, value map[string]any, path string) error {
	required, _ := stringList(schema["required"])
	requiredSet := make(map[string]bool, len(required))
	for _, name := range required {
		requiredSet[name] = true
		if _, present := value[name]; !present {
			if path == "" {
				return fmt.Errorf("missing required argument %q", name)
			}
			return fmt.Errorf("%s: missing required argument %q", path, name)
		}
	}

	props, _ := schema["properties"].(map[string]any)

	// A schema that declares its fields inside a composition keyword
	// (allOf, anyOf, oneOf, $ref) may have no top-level properties although
	// it does declare fields; the validator does not read those, so
	// rejecting every key would refuse a valid call.
	skipAdditional := len(props) == 0 && hasComposition(schema)

	if additional, ok := schema["additionalProperties"].(bool); ok && !additional && !skipAdditional {
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if _, declared := props[key]; declared {
				continue
			}
			if path == "" {
				return fmt.Errorf("unexpected argument %q", key)
			}
			return fmt.Errorf("%s: unexpected argument %q", path, key)
		}
	}

	if len(props) == 0 {
		return nil
	}
	keys := make([]string, 0, len(props))
	for key := range props {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		sub, ok := props[key].(map[string]any)
		if !ok {
			continue
		}
		present, exists := value[key]
		if !exists {
			continue
		}
		if present == nil && !requiredSet[key] {
			// An optional argument the model sent as null is treated as
			// absent, matching the argument accessors (optionalString,
			// optionalInt, optionalBool), which read nil as not given.
			continue
		}
		if err := validateValue(sub, present, joinPath(path, key)); err != nil {
			return err
		}
	}
	return nil
}

// hasComposition reports whether a schema carries a composition keyword the
// validator does not resolve.
func hasComposition(schema map[string]any) bool {
	for _, key := range []string{"allOf", "anyOf", "oneOf", "$ref"} {
		if _, ok := schema[key]; ok {
			return true
		}
	}
	return false
}

// validateItems applies the items subschema to every element of an array.
func validateItems(schema map[string]any, value []any, path string) error {
	items, ok := schema["items"].(map[string]any)
	if !ok {
		return nil
	}
	for i, item := range value {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		if err := validateValue(items, item, itemPath); err != nil {
			return err
		}
	}
	return nil
}

// schemaType returns the declared type when it is one the validator knows.
func schemaType(schema map[string]any) (string, bool) {
	want, ok := schema["type"].(string)
	if !ok {
		return "", false
	}
	switch want {
	case "string", "number", "integer", "boolean", "array", "object":
		return want, true
	default:
		return "", false
	}
}

// matchesType reports whether a value satisfies a JSON Schema type.
func matchesType(want string, value any) bool {
	switch want {
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		return isNumber(value)
	case "integer":
		return isInteger(value)
	case "boolean":
		if _, ok := value.(bool); ok {
			return true
		}
		// A model sometimes sends a boolean as the string "true" or
		// "false". The argument accessors (optionalBool) parse those
		// strings, so the validator accepts them too rather than refusing
		// a call the tool would handle.
		if s, ok := value.(string); ok {
			_, err := strconv.ParseBool(s)
			return err == nil
		}
		return false
	case "array":
		return isArray(value)
	case "object":
		_, ok := value.(map[string]any)
		return ok
	default:
		return true
	}
}

// isArray reports whether a value is an array. Arguments decoded from JSON
// are []any; a caller that builds arguments in Go may pass []string.
func isArray(value any) bool {
	switch value.(type) {
	case []any, []string:
		return true
	default:
		return false
	}
}

// isNumber reports whether a value is a number.
func isNumber(value any) bool {
	_, ok := numberValue(value)
	return ok
}

// isInteger reports whether a value is a number with no fractional part.
func isInteger(value any) bool {
	n, ok := numberValue(value)
	if !ok {
		return false
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return false
	}
	return n == math.Trunc(n)
}

// numberValue converts the number shapes an argument may carry to float64.
func numberValue(value any) (float64, bool) {
	switch n := value.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := strconv.ParseFloat(n.String(), 64)
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

// jsonTypeWord is the JSON-ish name of the type of a value for an error
// message: string, number, boolean, array, object or null.
func jsonTypeWord(value any) string {
	if value == nil {
		return "null"
	}
	switch v := value.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, int, int64:
		return "number"
	case json.Number:
		if _, err := strconv.ParseFloat(v.String(), 64); err == nil {
			return "number"
		}
		return "string"
	case []any, []string:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// article renders a type with its article for an error message.
func article(want string) string {
	switch want {
	case "integer", "object", "array":
		return "an " + want
	default:
		return "a " + want
	}
}

// pathPrefix renders the location of a value as "path: ", or nothing at the
// root.
func pathPrefix(path string) string {
	if path == "" {
		return ""
	}
	return path + ": "
}

// joinPath extends a dotted path with one property.
func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// enumValues returns the allowed values of an enum constraint.
func enumValues(raw any) ([]any, bool) {
	switch list := raw.(type) {
	case []any:
		return list, len(list) > 0
	case []string:
		out := make([]any, len(list))
		for i, s := range list {
			out[i] = s
		}
		return out, len(list) > 0
	default:
		return nil, false
	}
}

// inEnum reports whether a value equals one of the allowed values. Numbers
// are compared as float64, so an int and a float64 of the same value are the
// same enum member. A string matches a string member ignoring case and
// surrounding spaces, and a boolean member accepts the boolean strings the
// argument accessors parse; both mirror the normalization the tools apply.
func inEnum(value any, allowed []any) bool {
	actual := normalizeForCompare(value)
	valueStr, valueIsString := value.(string)
	var parsedBool bool
	boolParsed := false
	if valueIsString {
		if parsed, err := strconv.ParseBool(valueStr); err == nil {
			parsedBool = parsed
			boolParsed = true
		}
	}
	for _, candidate := range allowed {
		if reflect.DeepEqual(actual, normalizeForCompare(candidate)) {
			return true
		}
		if !valueIsString {
			continue
		}
		if candidateStr, ok := candidate.(string); ok &&
			strings.EqualFold(strings.TrimSpace(valueStr), strings.TrimSpace(candidateStr)) {
			return true
		}
		if candidateBool, ok := candidate.(bool); ok && boolParsed && parsedBool == candidateBool {
			return true
		}
	}
	return false
}

// normalizeForCompare turns a number into float64 and leaves other values
// alone.
func normalizeForCompare(value any) any {
	if n, ok := numberValue(value); ok {
		return n
	}
	return value
}

// renderEnumValue renders the rejected value of an enum error.
func renderEnumValue(value any) string {
	if s, ok := value.(string); ok {
		return strconv.Quote(s)
	}
	return fmt.Sprint(value)
}

// renderAllowed renders the allowed values of an enum error, like
// ["files" "content"].
func renderAllowed(allowed []any) string {
	parts := make([]string, 0, len(allowed))
	for _, v := range allowed {
		if s, ok := v.(string); ok {
			parts = append(parts, strconv.Quote(s))
			continue
		}
		parts = append(parts, fmt.Sprint(v))
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// stringList reads a list of strings from a schema field. The schemas built
// in Go use []string and a schema decoded from JSON uses []any.
func stringList(raw any) ([]string, bool) {
	switch list := raw.(type) {
	case []string:
		return list, true
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	default:
		return nil, false
	}
}
