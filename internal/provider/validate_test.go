package provider

import (
	"strings"
	"testing"
)

func TestValidateToolNames(t *testing.T) {
	valid := []string{"read_file", "filesystem_read_text_file", "tool-1", strings.Repeat("a", 64)}
	for _, name := range valid {
		if !ValidateToolName(name) {
			t.Errorf("ValidateToolName(%q) = false", name)
		}
	}
	invalid := []string{"server/tool", "tool.name", strings.Repeat("a", 65), ""}
	for _, name := range invalid {
		if ValidateToolName(name) {
			t.Errorf("ValidateToolName(%q) = true", name)
		}
	}
}

func TestValidateToolsRejectsDuplicates(t *testing.T) {
	err := ValidateTools([]ToolDefinition{{Name: "same"}, {Name: "same"}})
	if err == nil {
		t.Fatal("a duplicate tool name was accepted")
	}
}
