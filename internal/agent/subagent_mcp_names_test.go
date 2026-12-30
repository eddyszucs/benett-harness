package agent

import (
	"testing"

	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// permissionNamedTool is a tool whose permission name differs from its
// wire name, like a tool of an MCP server ("srv/tool" on the wire as
// "srv_tool").
type permissionNamedTool struct {
	fakeTool
	permissionName string
}

// PermissionName implements tools.PermissionNamer.
func (t *permissionNamedTool) PermissionName() string { return t.permissionName }

// TestAChildsMCPToolsFollowBothSpellings checks that a subagent
// definition works in the spelling the user writes: the allowlist and
// the denylist match a tool of an MCP server under its "server/tool"
// permission name just as under its provider-safe wire alias.
func TestAChildsMCPToolsFollowBothSpellings(t *testing.T) {
	tests := []struct {
		name string
		def  subagent.Agent
		want bool
	}{
		{
			name: "allowlisted by its server/tool spelling",
			def:  subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"srv/tool"}},
			want: true,
		},
		{
			name: "allowlisted by its wire alias",
			def:  subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"srv_tool"}},
			want: true,
		},
		{
			name: "denied by its server/tool spelling",
			def:  subagent.Agent{Name: "reviewer", Description: "d", DisallowedTools: []string{"srv/tool"}},
			want: false,
		},
		{
			name: "denied by its wire alias",
			def:  subagent.Agent{Name: "reviewer", Description: "d", DisallowedTools: []string{"srv_tool"}},
			want: false,
		},
		{
			name: "not named by an allowlist of another tool",
			def:  subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"read_file"}},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tool := &permissionNamedTool{fakeTool: fakeTool{name: "srv_tool"}, permissionName: "srv/tool"}
			runner := &SubagentRunner{}
			child := runner.childToolsFrom(tc.def, []tools.Tool{tool}, newLoadedSet())
			if _, ok := child.Get("srv_tool"); ok != tc.want {
				t.Errorf("the child has srv_tool = %v, want %v", ok, tc.want)
			}
		})
	}
}
