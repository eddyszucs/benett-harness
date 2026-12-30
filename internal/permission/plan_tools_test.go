package permission

import (
	"context"
	"testing"
)

// TestPlanModeRefusesPersistentMutations checks the plan-mode leak of
// the schedule and factory tools: a mutating call (planting scheduled
// work that survives the session, canceling it, or attesting factory
// state) is refused in plan mode, while the read-only companions stay
// allowed. The classification comes from the tools' declarations, so
// this test reads the derived tables the session builds.
func TestPlanModeRefusesPersistentMutations(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name string
		mode Mode
		tool string
		args map[string]any
		want Decision
	}{
		{name: "loop_create is refused in plan mode", mode: ModePlan, tool: "loop_create", args: map[string]any{"kind": "interval", "prompt": "later", "interval": "5m"}, want: Deny},
		{name: "loop_delete is refused in plan mode", mode: ModePlan, tool: "loop_delete", args: map[string]any{"id": "loop-1"}, want: Deny},
		{name: "loop_mark_done is refused in plan mode", mode: ModePlan, tool: "loop_mark_done", args: map[string]any{"id": "loop-1"}, want: Deny},
		{name: "factory_step is refused in plan mode", mode: ModePlan, tool: "factory_step", args: map[string]any{"step": 1, "status": "done"}, want: Deny},
		{name: "loop_list stays allowed in plan mode", mode: ModePlan, tool: "loop_list", args: map[string]any{}, want: Allow},
		{name: "factory_show stays allowed in plan mode", mode: ModePlan, tool: "factory_show", args: map[string]any{}, want: Allow},
		{name: "factory_brief stays allowed in plan mode", mode: ModePlan, tool: "factory_brief", args: map[string]any{}, want: Allow},
		{name: "loop_create still self-approves in default mode", mode: ModeDefault, tool: "loop_create", args: map[string]any{"kind": "interval", "prompt": "later", "interval": "5m"}, want: Allow},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: mode, WorkDir: work})
			got, err := p.Decide(context.Background(), ToolCall{Name: tc.tool, Args: tc.args})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tc.want {
				t.Errorf("Decide(%s) in %s = %v, want %v", tc.tool, mode, got, tc.want)
			}
		})
	}
}
