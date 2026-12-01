package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

// writePlugin writes the directory of a plugin and returns its path.
//
// An empty manifest means a directory without a plugin.json, which is not a
// plugin.
func writePlugin(t *testing.T, root, name, manifest string) string {
	t.Helper()

	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("write the plugin %s: %v", dir, err)
	}
	if manifest == "" {
		return dir
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write the manifest of %s: %v", dir, err)
	}
	return dir
}

// writeSkill writes a skill into a plugin directory.
func writeSkill(t *testing.T, dir, name string) {
	t.Helper()

	skillDir := filepath.Join(dir, SkillsDirName, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("write the skill %s: %v", skillDir, err)
	}
	body := "---\nname: " + name + "\ndescription: the " + name + " skill\n---\n\nthe body of " + name + "\n"
	if err := os.WriteFile(filepath.Join(skillDir, skills.FileName), []byte(body), 0o600); err != nil {
		t.Fatalf("write the skill %s: %v", skillDir, err)
	}
}

// writeAgent writes a subagent into a plugin directory.
func writeAgent(t *testing.T, dir, name string) {
	t.Helper()

	agentDir := filepath.Join(dir, AgentsDirName)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatalf("write the agent %s: %v", agentDir, err)
	}
	body := "---\nname: " + name + "\ndescription: the " + name + " agent\n---\n\nthe body of " + name + "\n"
	if err := os.WriteFile(filepath.Join(agentDir, name+subagent.FileExtension), []byte(body), 0o600); err != nil {
		t.Fatalf("write the agent %s: %v", agentDir, err)
	}
}

// writeHooks writes the hooks of a plugin.
func writeHooks(t *testing.T, dir, content string) {
	t.Helper()

	hookDir := filepath.Join(dir, HooksDirName)
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatalf("write the hooks %s: %v", hookDir, err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, "hooks.json"), []byte(content), 0o600); err != nil {
		t.Fatalf("write the hooks %s: %v", hookDir, err)
	}
}

// TestTheComponentsOfAPluginAreNamespaced checks that everything a plugin
// contributes carries the namespace of the plugin.
func TestTheComponentsOfAPluginAreNamespaced(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", `{"name": "demo", "version": "1.2.3"}`)
	writeSkill(t, dir, "review")
	writeAgent(t, dir, "checker")
	writeHooks(t, dir, `{"hooks": {"PreToolUse": [{"matcher": "shell", "command": "check.sh"}]}}`)
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"),
		[]byte(`{"mcpServers": {"files": {"command": "node", "args": ["server.js"]}}}`), 0o600); err != nil {
		t.Fatalf("write the MCP servers: %v", err)
	}

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.Warnings()) != 0 {
		t.Fatalf("the plugin is valid, but it has the warnings %v", set.Warnings())
	}

	plugins := set.List()
	if len(plugins) != 1 {
		t.Fatalf("the directory holds %d plugins, want 1", len(plugins))
	}
	plugin := plugins[0]
	if plugin.Name != "demo" {
		t.Errorf("the name is %q, want demo", plugin.Name)
	}
	if plugin.Version != "1.2.3" {
		t.Errorf("the version is %q, want 1.2.3", plugin.Version)
	}

	skillRegistry, err := skills.Load("", "")
	if err != nil {
		t.Fatalf("load the skills: %v", err)
	}
	set.MountSkills(skillRegistry)

	skill, found := skillRegistry.Get("plugin/demo/review")
	if !found {
		t.Fatalf("the skill of the plugin was not mounted: %v", skillRegistry.List())
	}
	if skill.Plugin != "demo" {
		t.Errorf("the skill does not know its plugin: %q", skill.Plugin)
	}

	agentRegistry, err := subagent.Load("", "", skillRegistry)
	if err != nil {
		t.Fatalf("load the subagents: %v", err)
	}
	set.MountAgents(agentRegistry)

	agent, found := agentRegistry.Get("plugin/demo/checker")
	if !found {
		t.Fatalf("the agent of the plugin was not mounted: %v", agentRegistry.Names())
	}
	if agent.Plugin != "demo" {
		t.Errorf("the agent does not know its plugin: %q", agent.Plugin)
	}

	servers := set.Servers()
	if len(servers) != 1 {
		t.Fatalf("the plugin has %d MCP servers, want 1", len(servers))
	}
	if servers[0].Name != "plugin/demo/files" {
		t.Errorf("the server is named %q, want plugin/demo/files", servers[0].Name)
	}

	hooks := set.Hooks()
	if len(hooks) != 1 {
		t.Fatalf("the plugin has %d hooks, want 1", len(hooks))
	}
	if hooks[0].Source != "plugin" {
		t.Errorf("the hook is a hook of %q, want a hook of a plugin", hooks[0].Source)
	}
	if hooks[0].Plugin != "demo" {
		t.Errorf("the hook does not name its plugin: %q", hooks[0].Plugin)
	}
}

// TestTheSkillOfAPluginIsWeakerThanTheProject checks that the body of a
// plugin does not claim the instructions of the user.
func TestTheSkillOfAPluginIsWeakerThanTheProject(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", `{"name": "demo"}`)
	writeSkill(t, dir, "review")

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	skillRegistry, err := skills.Load("", "")
	if err != nil {
		t.Fatalf("load the skills: %v", err)
	}
	set.MountSkills(skillRegistry)

	skill, _ := skillRegistry.Get("plugin/demo/review")
	block := skills.Invocation{Skill: skill}.SystemBlock()

	if !strings.Contains(block, "does not override the instructions of the project files") {
		t.Errorf("the block of the skill does not state the precedence:\n%s", block)
	}
}

// TestADirectoryWithoutAManifestIsNotAPlugin checks that a directory that is
// not a plugin is reported and does not stop the session.
func TestADirectoryWithoutAManifestIsNotAPlugin(t *testing.T) {
	root := t.TempDir()
	writePlugin(t, root, "notaplugin", "")
	writePlugin(t, root, "demo", `{"name": "demo"}`)

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.List()) != 1 {
		t.Fatalf("the directory holds %d plugins, want 1", len(set.List()))
	}
	if len(set.Warnings()) != 1 {
		t.Fatalf("the broken directory was reported %d times, want 1", len(set.Warnings()))
	}
	if !strings.Contains(set.Warnings()[0].Error(), "notaplugin") {
		t.Errorf("the warning %q does not name the directory", set.Warnings()[0])
	}
}

// TestAManifestWithoutANameIsRefused checks that a plugin without a name is
// not mounted: the name is the namespace of everything it contributes.
func TestAManifestWithoutANameIsRefused(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
	}{
		{name: "no name", manifest: `{"version": "1.0.0"}`},
		{name: "an empty name", manifest: `{"name": ""}`},
		{name: "a name with a slash", manifest: `{"name": "a/b"}`},
		{name: "a name with a space", manifest: `{"name": "a b"}`},
		{name: "a broken manifest", manifest: `{ not json`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writePlugin(t, root, "demo", tc.manifest)

			set, err := Load("", root, nil, nil)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if len(set.List()) != 0 {
				t.Fatalf("the plugin was mounted: %v", set.List())
			}
			if len(set.Warnings()) != 1 {
				t.Fatalf("the broken manifest was reported %d times, want 1", len(set.Warnings()))
			}
		})
	}
}

// TestAProjectPluginShadowsAUserPlugin checks that the nearest plugin wins.
func TestAProjectPluginShadowsAUserPlugin(t *testing.T) {
	user := t.TempDir()
	project := t.TempDir()
	writePlugin(t, user, "demo", `{"name": "demo", "version": "1.0.0"}`)
	writePlugin(t, project, "demo", `{"name": "demo", "version": "2.0.0"}`)

	set, err := Load(project, user, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	plugins := set.List()
	if len(plugins) != 1 {
		t.Fatalf("the session holds %d plugins, want 1", len(plugins))
	}
	if plugins[0].Version != "2.0.0" {
		t.Errorf("the version is %q, want the one of the project", plugins[0].Version)
	}
	if plugins[0].User {
		t.Error("the plugin of the project is marked as a plugin of the user")
	}
}

// TestTheUserMaySwitchOffEveryPlugin checks that the list of the user
// applies to the plugins of the project as well.
func TestTheUserMaySwitchOffEveryPlugin(t *testing.T) {
	user := t.TempDir()
	project := t.TempDir()
	writePlugin(t, user, "demo", `{"name": "demo"}`)
	writePlugin(t, project, "other", `{"name": "other"}`)

	set, err := Load(project, user, []string{"other"}, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	plugins := set.List()
	if len(plugins) != 2 {
		t.Fatalf("the session holds %d plugins, want 2", len(plugins))
	}
	for _, plugin := range plugins {
		if plugin.Name == "other" && !plugin.Disabled {
			t.Error("the plugin of the project is not switched off by the list of the user")
		}
		if plugin.Name == "demo" && plugin.Disabled {
			t.Error("the plugin of the user was switched off by a list that does not name it")
		}
	}
}

// TestAProjectMayNotSwitchOffAPluginOfTheUser checks that a repository may
// not switch off a plugin the user installed for themselves.
func TestAProjectMayNotSwitchOffAPluginOfTheUser(t *testing.T) {
	user := t.TempDir()
	project := t.TempDir()
	writePlugin(t, user, "demo", `{"name": "demo"}`)
	writePlugin(t, project, "other", `{"name": "other"}`)

	// The list of the project names both plugins. It switches off the one
	// of the project, and it cannot reach the one of the user.
	set, err := Load(project, user, nil, []string{"demo", "other"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	for _, plugin := range set.List() {
		if plugin.Name == "demo" && plugin.Disabled {
			t.Error("the project switched off a plugin of the user")
		}
		if plugin.Name == "other" && !plugin.Disabled {
			t.Error("the project did not switch off its own plugin")
		}
	}
}

// TestADisabledPluginContributesNothing checks that a plugin that is switched
// off is visible and inert.
func TestADisabledPluginContributesNothing(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", `{"name": "demo", "disabled": true}`)
	writeSkill(t, dir, "review")
	writeAgent(t, dir, "checker")
	writeHooks(t, dir, `{"hooks": {"PreToolUse": [{"command": "check.sh"}]}}`)

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	plugins := set.List()
	if len(plugins) != 1 {
		t.Fatalf("the session holds %d plugins, want 1", len(plugins))
	}
	if !plugins[0].Disabled {
		t.Fatal("the plugin is not switched off")
	}

	skillRegistry, err := skills.Load("", "")
	if err != nil {
		t.Fatalf("load the skills: %v", err)
	}
	set.MountSkills(skillRegistry)
	if len(skillRegistry.List()) != 0 {
		t.Errorf("the switched off plugin mounted %d skills", len(skillRegistry.List()))
	}

	if len(set.Servers()) != 0 {
		t.Error("the switched off plugin has MCP servers")
	}
	if len(set.Hooks()) != 0 {
		t.Error("the switched off plugin has hooks")
	}
}
