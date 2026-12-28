package permission

import (
	"path/filepath"
	"testing"
)

func TestCategoryOf(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name string
		call ToolCall
		want string
	}{
		{
			name: "shell",
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "go test ./..."}},
			want: CategoryShell,
		},
		{
			name: "shell_output travels with shell",
			call: ToolCall{Name: "shell_output", Args: map[string]any{"id": "job-1"}},
			want: CategoryShell,
		},
		{
			name: "shell_stop travels with shell",
			call: ToolCall{Name: "shell_stop", Args: map[string]any{"id": "job-1"}},
			want: CategoryShell,
		},
		{
			name: "a write inside the working directory",
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": "notes.txt"}},
			want: CategoryWrite,
		},
		{
			name: "an edit inside the working directory",
			call: ToolCall{Name: "edit_file", Args: map[string]any{"path": filepath.Join(work, "src", "a.go")}},
			want: CategoryWrite,
		},
		{
			name: "a write outside the working directory",
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join("..", "elsewhere.txt")}},
			want: CategoryExternal,
		},
		{
			name: "a patch inside the working directory",
			call: ToolCall{
				Name: "apply_patch",
				Args: map[string]any{"patch": "*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** End Patch\n"},
			},
			want: CategoryWrite,
		},
		{
			name: "a patch outside the working directory",
			call: ToolCall{
				Name: "apply_patch",
				Args: map[string]any{"patch": "*** Begin Patch\n*** Add File: ../escape.txt\n+x\n*** End Patch\n"},
			},
			want: CategoryExternal,
		},
		{
			name: "a memory write is a write",
			call: ToolCall{Name: "memory_write", Args: map[string]any{"content": "a note"}},
			want: CategoryWrite,
		},
		{
			name: "an MCP tool is mcp",
			call: ToolCall{Name: "filesystem/read", Args: map[string]any{"path": "a.txt"}},
			want: CategoryMCP,
		},
		{
			name: "web_fetch is web",
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com"}},
			want: CategoryWeb,
		},
		{
			name: "web_search is web",
			call: ToolCall{Name: "web_search", Args: map[string]any{"query": "go"}},
			want: CategoryWeb,
		},
		{
			name: "a read tool is other",
			call: ToolCall{Name: "read_file", Args: map[string]any{"path": "a.go"}},
			want: CategoryOther,
		},
		{
			name: "an unknown tool is other",
			call: ToolCall{Name: "mystery"},
			want: CategoryOther,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CategoryOf(tt.call, work, factsForTest(tt.call.Name)); got != tt.want {
				t.Errorf("CategoryOf(%s) = %q, want %q", tt.call.Name, got, tt.want)
			}
		})
	}
}

func TestEffectiveAutoReviewCategoriesDefaultsToReview(t *testing.T) {
	effective := EffectiveAutoReviewCategories(map[string]string{
		CategoryShell: AutoReviewDeny,
	})
	for _, category := range AutoReviewCategories() {
		if effective[category] == "" {
			t.Errorf("category %q has no effective policy", category)
		}
	}

	// Every category defaults to review: fail-closed.
	defaults := EffectiveAutoReviewCategories(nil)
	for _, category := range AutoReviewCategories() {
		if defaults[category] != AutoReviewReview {
			t.Errorf("default policy of %q = %q, want review", category, defaults[category])
		}
	}

	// A valid configured category wins over the default.
	configured := EffectiveAutoReviewCategories(map[string]string{CategoryShell: AutoReviewAllow})
	if configured[CategoryShell] != AutoReviewAllow {
		t.Errorf("shell policy = %q, want allow", configured[CategoryShell])
	}
	if configured[CategoryWrite] != AutoReviewReview {
		t.Errorf("unnamed write policy = %q, want the fail-closed default review", configured[CategoryWrite])
	}

	// An invalid value does not slip through: the default stands.
	invalid := EffectiveAutoReviewCategories(map[string]string{
		CategoryShell: "definitely-not-a-policy",
		"nonsense":    AutoReviewAllow,
	})
	if invalid[CategoryShell] != AutoReviewReview {
		t.Errorf("invalid shell policy = %q, want the default review", invalid[CategoryShell])
	}
	if _, ok := invalid["nonsense"]; ok {
		t.Error("an unknown category leaked into the effective map")
	}
}
