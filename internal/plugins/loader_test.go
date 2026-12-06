package plugins

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

// TestTheManifestOfAPluginIsReadWithAByteOrderMark checks a manifest that
// an editor wrote with a byte order mark.
//
// The mark says how the file is encoded, not what it holds, so it is
// skipped: a plugin that is not read because of a mark is a plugin the
// user believes in and cannot use.
func TestTheManifestOfAPluginIsReadWithAByteOrderMark(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", "")
	manifest := "\xef\xbb\xbf" + `{"name": "demo", "version": "1.2.3"}`
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write the manifest: %v", err)
	}

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	plugins := set.List()
	if len(plugins) != 1 {
		t.Fatalf("the session holds %d plugins, want 1: %v", len(plugins), set.Warnings())
	}
	if plugins[0].Version != "1.2.3" {
		t.Errorf("the version = %q, want 1.2.3", plugins[0].Version)
	}
}

// TestAnEmptyManifestIsRefused checks a manifest that holds nothing.
//
// A manifest without a name is not a manifest: the name is the namespace
// of everything the plugin contributes.
func TestAnEmptyManifestIsRefused(t *testing.T) {
	root := t.TempDir()
	writePlugin(t, root, "demo", "   \n")

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(set.List()) != 0 {
		t.Fatalf("the plugin was mounted: %v", set.List())
	}
	if len(set.Warnings()) != 1 {
		t.Fatalf("the empty manifest was reported %d times, want 1", len(set.Warnings()))
	}
	if !strings.Contains(set.Warnings()[0].Error(), "empty") {
		t.Errorf("warning = %q, want it to say that the manifest is empty", set.Warnings()[0])
	}
}

// TestLoadFailsWhenTheDirectoryCannotBeRead checks the error of a root of
// plugins that cannot be read.
//
// A directory that is not a directory is a mistake of the caller, not a
// broken plugin: the session does not start.
func TestLoadFailsWhenTheDirectoryCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows a file that is read as a directory is reported as missing")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Load(path, "", nil, nil)
	if err == nil {
		t.Fatal("Load returned no error, want one")
	}
	if !strings.Contains(err.Error(), "read the plugins") {
		t.Errorf("error = %q, want it to name the directory", err)
	}
}

// TestAFileInThePluginsDirectoryIsNotAPlugin checks that a file in the
// directory of the plugins is not a plugin.
//
// The directory holds the plugins and nothing else, and a file that is
// not a directory is not a plugin: it is skipped without a warning,
// because nothing was expected of it.
func TestAFileInThePluginsDirectoryIsNotAPlugin(t *testing.T) {
	root := t.TempDir()
	writePlugin(t, root, "demo", `{"name": "demo"}`)
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write the file: %v", err)
	}

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.List()) != 1 {
		t.Fatalf("the session holds %d plugins, want 1", len(set.List()))
	}
	if len(set.Warnings()) != 0 {
		t.Errorf("the file was reported: %v", set.Warnings())
	}
}

// TestTheAgentsOfAPluginThatIsSwitchedOffAreNotMounted checks that a
// plugin that is switched off mounts no subagent.
//
// A plugin that is switched off contributes nothing at all.
func TestTheAgentsOfAPluginThatIsSwitchedOffAreNotMounted(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", `{"name": "demo", "disabled": true}`)
	writeAgent(t, dir, "checker")

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	skillRegistry, err := skills.Load("", "")
	if err != nil {
		t.Fatalf("load the skills: %v", err)
	}
	set.MountSkills(skillRegistry)

	agentRegistry, err := subagent.Load("", "", skillRegistry)
	if err != nil {
		t.Fatalf("load the subagents: %v", err)
	}
	set.MountAgents(agentRegistry)

	if len(agentRegistry.List()) != 0 {
		t.Errorf("the switched off plugin mounted %d subagents", len(agentRegistry.List()))
	}
}

// TestTheComponentsOfAPluginThatCannotBeRead checks a plugin whose
// directory of skills cannot be read.
//
// One broken plugin must not stop every session, so it is skipped and
// reported.
func TestTheComponentsOfAPluginThatCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows a file that is read as a directory is reported as missing")
	}

	root := t.TempDir()
	dir := writePlugin(t, root, "demo", `{"name": "demo"}`)
	// A file where the directory of the skills is expected.
	if err := os.WriteFile(filepath.Join(dir, SkillsDirName), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write the file: %v", err)
	}

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.List()) != 0 {
		t.Fatalf("the plugin was mounted: %v", set.List())
	}
	if len(set.Warnings()) != 1 {
		t.Fatalf("the broken plugin was reported %d times, want 1", len(set.Warnings()))
	}
	if !strings.Contains(set.Warnings()[0].Error(), "read the skills of the plugin") {
		t.Errorf("warning = %q, want it to name the skills of the plugin", set.Warnings()[0])
	}
}

// TestAManifestThatCannotBeReadIsReported checks a manifest that is there
// and cannot be read.
//
// One broken plugin must not stop every session, so it is skipped and
// reported.
func TestAManifestThatCannotBeReadIsReported(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", "")

	// A directory where the manifest is expected cannot be read.
	if err := os.MkdirAll(filepath.Join(dir, ManifestFileName), 0o755); err != nil {
		t.Fatal(err)
	}

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.List()) != 0 {
		t.Fatalf("the plugin was mounted: %v", set.List())
	}
	if len(set.Warnings()) != 1 {
		t.Fatalf("the broken plugin was reported %d times, want 1", len(set.Warnings()))
	}
	if !strings.Contains(set.Warnings()[0].Error(), "read the manifest") {
		t.Errorf("warning = %q, want it to name the manifest it could not read", set.Warnings()[0])
	}
}

// TestAPluginThatShipsSwitchedOffIsNotRead checks that the components of
// a plugin that ships switched off are not even read.
//
// A plugin that is switched off contributes nothing at all: its
// components are not read, so a broken one cannot break the session.
func TestAPluginThatShipsSwitchedOffIsNotRead(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", `{"name": "demo", "disabled": true}`)
	writeSkill(t, dir, "review")
	writeAgent(t, dir, "checker")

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
	if len(plugins[0].Skills) != 0 {
		t.Errorf("the plugin holds %d skills, want none", len(plugins[0].Skills))
	}
	if len(plugins[0].Agents) != 0 {
		t.Errorf("the plugin holds %d subagents, want none", len(plugins[0].Agents))
	}
}

// TestTheSkillsAnAgentOfAPluginPreloadsAreNamespaced checks that the
// preloaded skills of a subagent of a plugin carry the namespace.
//
// The skills of the plugin are mounted under the namespace, so a preload
// that names the bare name would find nothing.
func TestTheSkillsAnAgentOfAPluginPreloadsAreNamespaced(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", `{"name": "demo"}`)
	writeSkill(t, dir, "review")

	agentDir := filepath.Join(dir, AgentsDirName)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: checker\ndescription: the checker\nskills: [review]\n---\n\nthe body of checker\n"
	if err := os.WriteFile(filepath.Join(agentDir, "checker"+subagent.FileExtension), []byte(body), 0o600); err != nil {
		t.Fatalf("write the agent: %v", err)
	}

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.Warnings()) != 0 {
		t.Fatalf("the plugin is valid, but it has the warnings %v", set.Warnings())
	}

	skillRegistry, err := skills.Load("", "")
	if err != nil {
		t.Fatalf("load the skills: %v", err)
	}
	set.MountSkills(skillRegistry)

	agentRegistry, err := subagent.Load("", "", skillRegistry)
	if err != nil {
		t.Fatalf("load the subagents: %v", err)
	}
	set.MountAgents(agentRegistry)

	agent, found := agentRegistry.Get("plugin/demo/checker")
	if !found {
		t.Fatalf("the agent of the plugin was not mounted: %v", agentRegistry.Names())
	}
	if len(agent.Skills) != 1 || agent.Skills[0] != "plugin/demo/review" {
		t.Errorf("the preloaded skills = %v, want [plugin/demo/review]", agent.Skills)
	}
}

// TestTheSetOfNothingIsEmpty checks that a session without a set of
// plugins answers without a panic.
func TestTheSetOfNothingIsEmpty(t *testing.T) {
	var set *Set

	if set.List() != nil {
		t.Errorf("the list = %v, want none", set.List())
	}
	if set.Warnings() != nil {
		t.Errorf("the warnings = %v, want none", set.Warnings())
	}
	if set.Hooks() != nil {
		t.Errorf("the hooks = %v, want none", set.Hooks())
	}
	if set.Servers() != nil {
		t.Errorf("the servers = %v, want none", set.Servers())
	}
}
