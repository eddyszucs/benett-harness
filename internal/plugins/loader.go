package plugins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

const (
	// ManifestFileName is the name of the file that holds the manifest of
	// a plugin.
	ManifestFileName = "plugin.json"
	// SkillsDirName is the directory of the skills of a plugin.
	SkillsDirName = "skills"
	// AgentsDirName is the directory of the agents of a plugin.
	AgentsDirName = "agents"
	// HooksDirName is the directory of the hooks of a plugin.
	HooksDirName = "hooks"
)

// Load discovers the plugins of a session.
//
// The roots are the plugins directory of the project and the plugins
// directory of the user. A project plugin shadows a user plugin of the same
// name: the nearest file wins, the same rule the instruction chain follows.
//
// The disabled lists switch plugins off. The list of the user applies to
// every plugin, because the user may switch off a plugin of the project and
// a plugin of their own. The list of the project applies to the plugins of
// the project only, because a repository may not switch off a plugin the
// user installed for themselves.
//
// A plugin that cannot be read is skipped and reported: one broken plugin
// must not stop every session.
func Load(projectDir, userDir string, userDisabled, projectDisabled []string) (*Set, error) {
	set := &Set{plugins: map[string]Plugin{}}

	// The plugins of the user are read first, so a project plugin of the
	// same name replaces them.
	if err := set.load(userDir, true, userDisabled, projectDisabled); err != nil {
		return nil, err
	}
	if err := set.load(projectDir, false, userDisabled, projectDisabled); err != nil {
		return nil, err
	}

	return set, nil
}

// load reads the plugins of one root.
func (s *Set) load(dir string, user bool, userDisabled, projectDisabled []string) error {
	if dir == "" {
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			// Most sessions have no plugin at all.
			return nil
		}
		return fmt.Errorf("read the plugins %s: %w", dir, err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		path := filepath.Join(dir, entry.Name())
		plugin, err := read(path, user)
		if err != nil {
			s.warn(err)
			continue
		}

		if switchedOff(plugin.Name, user, userDisabled, projectDisabled) {
			plugin.Disabled = true
			// A plugin that is switched off contributes nothing at
			// all: its components are not even read.
			plugin.Skills = nil
			plugin.Agents = nil
			plugin.Hooks = nil
			plugin.Servers = nil
		}

		// A project plugin replaces the user plugin of the same name
		// entirely: a plugin is a unit, and half a plugin is not a
		// plugin.
		s.plugins[plugin.Name] = plugin
	}

	return nil
}

// read reads one plugin from its directory.
func read(dir string, user bool) (Plugin, error) {
	manifest, err := readManifest(filepath.Join(dir, ManifestFileName))
	if err != nil {
		return Plugin{}, err
	}

	plugin := Plugin{
		Name:        manifest.Name,
		Version:     manifest.Version,
		Description: manifest.Description,
		Author:      manifest.Author,
		Path:        dir,
		User:        user,
		Disabled:    manifest.Disabled,
	}

	if plugin.Disabled {
		// The plugin ships switched off. Its components are not read.
		return plugin, nil
	}

	// The skills of the plugin are read with their own names. The
	// namespace is applied when they are mounted.
	skillRegistry, err := skills.Load(filepath.Join(dir, SkillsDirName), "")
	if err != nil {
		return Plugin{}, fmt.Errorf("read the skills of the plugin %s: %w", dir, err)
	}
	plugin.Skills = skillRegistry.List()
	plugin.Warnings = append(plugin.Warnings, skillRegistry.Warnings()...)

	// The agents of the plugin are checked against the skills of the
	// plugin: an agent of a plugin may preload the skills of its own
	// plugin and nothing else, because the plugin cannot know what the
	// project has.
	agentRegistry, err := subagent.Load(filepath.Join(dir, AgentsDirName), "", skillRegistry)
	if err != nil {
		return Plugin{}, fmt.Errorf("read the agents of the plugin %s: %w", dir, err)
	}
	plugin.Agents = agentRegistry.List()
	plugin.Warnings = append(plugin.Warnings, agentRegistry.Warnings()...)

	// The hooks of a plugin are the hooks of a third party.
	hookConfig, err := hooks.LoadDir(filepath.Join(dir, HooksDirName), hooks.SourcePlugin, plugin.Name)
	if err != nil {
		return Plugin{}, fmt.Errorf("read the hooks of the plugin %s: %w", dir, err)
	}
	plugin.Hooks = hookConfig.Hooks
	plugin.Warnings = append(plugin.Warnings, hookConfig.Warnings...)

	// The MCP servers of the plugin live in the .mcp.json of its
	// directory.
	servers, warnings, err := mcp.Load(dir, "")
	if err != nil {
		return Plugin{}, fmt.Errorf("read the MCP servers of the plugin %s: %w", dir, err)
	}
	plugin.Servers = servers
	plugin.Warnings = append(plugin.Warnings, warnings...)

	return plugin, nil
}

// readManifest reads the plugin.json of a plugin.
//
// A manifest without a name is not a manifest: the name is the namespace of
// everything the plugin contributes, and a plugin without one cannot be
// mounted.
func readManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Manifest{}, fmt.Errorf("the directory %s is not a plugin: it has no %s",
				filepath.Dir(path), ManifestFileName)
		}
		return Manifest{}, fmt.Errorf("read the manifest %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return Manifest{}, fmt.Errorf("the manifest %s is empty", path)
	}

	var manifest Manifest
	if err := json.Unmarshal(trimByteOrderMark(data), &manifest); err != nil {
		return Manifest{}, fmt.Errorf("parse the manifest %s: %w", path, err)
	}

	if !validName(manifest.Name) {
		return Manifest{}, fmt.Errorf("the manifest %s has the name %q, which cannot be a namespace", path, manifest.Name)
	}

	return manifest, nil
}

// validName reports whether the name of a plugin can be a namespace.
//
// The name is a segment of the namespace of the components of the plugin, so
// it may not carry a separator and it may not carry a space: a name with a
// slash would make the name of a skill ambiguous.
func validName(name string) bool {
	if name == "" {
		return false
	}
	return !strings.ContainsAny(name, "/\\ \t\r\n")
}

// switchedOff reports whether a list of names switches a plugin off.
//
// The list of the user applies to every plugin. The list of the project
// applies to the plugins of the project only: a repository may not switch
// off a plugin the user installed for themselves.
func switchedOff(name string, user bool, userDisabled, projectDisabled []string) bool {
	if contains(userDisabled, name) {
		return true
	}
	if user {
		return false
	}
	return contains(projectDisabled, name)
}

// contains reports whether the list holds the name.
func contains(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}

// warn records a problem found while the plugins were read.
func (s *Set) warn(err error) {
	s.warnings = append(s.warnings, err)
}

// trimByteOrderMark removes the byte order mark of a file.
//
// An editor on Windows writes one without asking, and the JSON parser
// refuses a file that starts with it. The mark says how the file is
// encoded, not what it holds, so it is skipped.
func trimByteOrderMark(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}
