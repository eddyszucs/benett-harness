package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/plugins"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// TestTheHelpListsThePlugins checks that the help overlay says which plugins
// are mounted and what they contribute.
//
// A plugin that is mounted changes what the model may call, and a plugin
// that is switched off has to be visible as well: a silent plugin is a
// plugin the user cannot account for.
func TestTheHelpListsThePlugins(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})

	m := newModel(context.Background(), Options{
		Loop: loop,
		Plugins: []plugins.Plugin{
			{
				Name:        "audit",
				Version:     "1.0.0",
				Description: "checks the changes",
				Skills:      []skills.Skill{{Name: "check"}},
				Hooks:       []hooks.Hook{{Event: hooks.EventPreToolUse}},
			},
			{
				Name:     "quiet",
				Version:  "0.1.0",
				Disabled: true,
			},
		},
	})

	box := strings.Join(m.helpBox(160), "\n")

	if !strings.Contains(box, "Plugins") {
		t.Errorf("the help does not have a plugin section:\n%s", box)
	}
	if !strings.Contains(box, "audit") {
		t.Errorf("the help does not name the plugin:\n%s", box)
	}
	if !strings.Contains(box, "1 skills") {
		t.Errorf("the help does not say what the plugin contributes:\n%s", box)
	}
	if !strings.Contains(box, "1 hooks") {
		t.Errorf("the help does not say that the plugin has a hook:\n%s", box)
	}
	if !strings.Contains(box, "disabled") {
		t.Errorf("the help does not say that a plugin is switched off:\n%s", box)
	}
}

// TestTheHelpHasNoPluginSectionWithoutAPlugin checks that the help overlay
// does not have an empty plugin section.
func TestTheHelpHasNoPluginSectionWithoutAPlugin(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})

	m := newModel(context.Background(), Options{Loop: loop})

	if box := strings.Join(m.helpBox(80), "\n"); strings.Contains(box, "Plugins") {
		t.Errorf("the help has a plugin section without any plugin:\n%s", box)
	}
}
