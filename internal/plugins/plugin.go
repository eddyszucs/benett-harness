// Package plugins discovers the plugins of a session and mounts them.
//
// A plugin is a directory with a plugin.json in it:
//
//	{
//	  "name": "my-plugin",
//	  "version": "0.1.0",
//	  "description": "…",
//	  "author": "…"
//	}
//
// The directory may carry skills/, agents/, hooks/hooks.json and .mcp.json.
// Every name of a plugin is namespaced "plugin/<name>/…": the skill, the
// agent and the MCP server of the plugin "my-plugin" are called
// "plugin/my-plugin/<skill>", "plugin/my-plugin/<agent>" and
// "plugin/my-plugin/<server>".
//
// The namespace is applied here, once, by rewriting the name of every
// component the plugin contributes. The loaders of the skills, of the
// subagents and of the MCP servers do not know that a plugin exists, and
// the names of the model live in one place.
//
// The harness does not install plugins. There is no marketplace and no
// download: a plugin is a directory somebody copies into one of the roots,
// and the harness reads it.
package plugins

import (
	"sort"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

// Manifest is the plugin.json of a plugin.
type Manifest struct {
	// Name is the name of the plugin. It is required: the name is the
	// namespace of everything the plugin contributes.
	Name string `json:"name"`

	// Version is the version of the plugin.
	Version string `json:"version"`

	// Description is the one-line summary of the plugin.
	Description string `json:"description"`

	// Author is who wrote the plugin.
	Author string `json:"author"`

	// Disabled switches the plugin off. It is the decision of the author
	// of the plugin: a plugin may ship switched off.
	Disabled bool `json:"disabled"`
}

// Plugin is one plugin of a session.
type Plugin struct {
	// Name is the name of the plugin. It is the first segment of the
	// namespace of its components.
	Name string

	// Version is the version of the plugin.
	Version string

	// Description is the one-line summary of the plugin.
	Description string

	// Author is who wrote the plugin.
	Author string

	// Path is the directory of the plugin.
	Path string

	// User reports whether the plugin comes from the user directory. A
	// project plugin shadows a user plugin of the same name.
	User bool

	// Disabled reports whether the plugin is switched off. A plugin that
	// is switched off is discovered and reported, and it contributes
	// nothing at all: its components are not even read.
	Disabled bool

	// Skills, Agents, Hooks and Servers are the components the plugin
	// contributes.
	Skills  []skills.Skill
	Agents  []subagent.Agent
	Hooks   []hooks.Hook
	Servers []mcp.Server

	// Warnings are the problems found while the plugin was read.
	Warnings []error
}

// Namespace returns the prefix of the names of the components of the plugin.
func (p Plugin) Namespace() string {
	return "plugin/" + p.Name
}

// Set holds the plugins of a session.
type Set struct {
	plugins  map[string]Plugin
	warnings []error
}

// List returns the plugins of the session, sorted by name.
func (s *Set) List() []Plugin {
	if s == nil {
		return nil
	}

	out := make([]Plugin, 0, len(s.plugins))
	for _, plugin := range s.plugins {
		out = append(out, plugin)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Warnings returns the problems found while the plugins were read.
//
// They are reported to the user: a plugin that did not load is a plugin the
// user believes in and cannot use.
func (s *Set) Warnings() []error {
	if s == nil {
		return nil
	}
	return s.warnings
}

// Hooks returns the hooks of the plugins that are switched on.
func (s *Set) Hooks() []hooks.Hook {
	var out []hooks.Hook
	for _, plugin := range s.List() {
		if plugin.Disabled {
			continue
		}
		out = append(out, plugin.Hooks...)
	}
	return out
}

// Servers returns the MCP servers of the plugins that are switched on.
//
// The name of the server carries the namespace of the plugin, so the tools
// of the server are called "plugin/<name>/<server>/<tool>".
func (s *Set) Servers() []mcp.Server {
	var out []mcp.Server
	for _, plugin := range s.List() {
		if plugin.Disabled {
			continue
		}
		for _, server := range plugin.Servers {
			server.Name = plugin.Namespace() + "/" + server.Name
			out = append(out, server)
		}
	}
	return out
}

// MountSkills adds the skills of the plugins to the registry of the session.
//
// The name of the skill carries the namespace of the plugin, and the skill
// knows where it comes from: the body of a plugin is a third party, and it
// does not override the rules of the session.
func (s *Set) MountSkills(reg *skills.Registry) {
	for _, plugin := range s.List() {
		if plugin.Disabled {
			continue
		}
		for _, skill := range plugin.Skills {
			skill.Name = plugin.Namespace() + "/" + skill.Name
			skill.Plugin = plugin.Name
			reg.Add(skill)
		}
	}
}

// MountAgents adds the agents of the plugins to the registry of the session.
//
// The name of the agent carries the namespace of the plugin, and so do the
// skills it preloads: the skills of the plugin are mounted under the
// namespace, and a preload that names the bare name would find nothing.
func (s *Set) MountAgents(reg *subagent.Registry) {
	for _, plugin := range s.List() {
		if plugin.Disabled {
			continue
		}
		for _, agent := range plugin.Agents {
			agent.Name = plugin.Namespace() + "/" + agent.Name
			agent.Plugin = plugin.Name
			for i, name := range agent.Skills {
				agent.Skills[i] = plugin.Namespace() + "/" + name
			}
			reg.Add(agent)
		}
	}
}
