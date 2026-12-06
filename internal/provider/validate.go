package provider

import (
	"fmt"
	"regexp"
)

// toolNamePattern is the intersection of the name constraints of the two
// supported wire formats. Anthropic currently accepts a larger name, but a
// name that is valid for both is the only one the harness can expose without
// depending on the provider.
var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidateToolName reports whether a name is valid for both providers.
func ValidateToolName(name string) bool {
	return toolNamePattern.MatchString(name)
}

// ValidateTools checks the tool definitions before a request is encoded.
//
// A tool with an invalid name must be repaired at the MCP boundary, not sent
// to a provider where it rejects the whole request. This check catches a
// wiring mistake locally and keeps the failure close to its cause.
func ValidateTools(tools []ToolDefinition) error {
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if !ValidateToolName(tool.Name) {
			return fmt.Errorf("tool name %q is not valid for the provider", tool.Name)
		}
		if seen[tool.Name] {
			return fmt.Errorf("tool name %q is registered twice", tool.Name)
		}
		seen[tool.Name] = true
	}
	return nil
}
