// The help overlay: the effective keys, the slash commands, the skills,
// the subagents, the MCP servers and the plugins of the session.

package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/plugins"
)

// maxHelpCommands is how many custom commands the help overlay lists before
// it says how many were left out.
const maxHelpCommands = 20

// helpKeys renders the keys of a binding for the key column of the help.
//
// A run of alt+1 .. alt+9 is abbreviated to its first and last key: the
// full list is too long for the column and reads worse than the range.
func helpKeys(keys []string) string {
	if len(keys) > 1 {
		consecutive := true
		for i, key := range keys {
			if key != fmt.Sprintf("alt+%d", i+1) {
				consecutive = false
				break
			}
		}
		if consecutive {
			return keys[0] + " … " + keys[len(keys)-1]
		}
	}
	return strings.Join(keys, " / ")
}

// helpRow renders one row of the help with a fixed key column: the key
// side is cut to keyWidth and the description starts at the same column.
//
// A description longer than the column wraps onto continuation lines
// aligned under the description, so no part of it is lost. The key is
// cut with an ellipsis when it does not fit its column.
func (m *model) helpRow(key, desc string, keyWidth, inner int) string {
	if keyWidth < 1 {
		keyWidth = 1
	}
	shown := truncateEnd(stripControlSequences(key), keyWidth)
	pad := keyWidth - lipgloss.Width(shown)
	if pad < 0 {
		pad = 0
	}
	prefix := m.theme.accent.Render(shown) + m.theme.screen.Render(strings.Repeat(" ", pad)+"  ")
	descRoom := inner - keyWidth - 2
	if descRoom < 1 {
		descRoom = 1
	}
	desc = stripControlSequences(desc)
	if desc == "" {
		return prefix
	}

	lines := wrapText(desc, descRoom)
	indent := strings.Repeat(" ", keyWidth+2)
	var b strings.Builder
	for i, line := range lines {
		if i == 0 {
			b.WriteString(prefix)
		} else {
			b.WriteString("\n")
			b.WriteString(m.theme.screen.Render(indent))
		}
		b.WriteString(m.theme.dim.Render(line))
	}
	return b.String()
}

// helpBox renders the overlay that lists the keys.
//
// The list comes from the table of the keys: a binding that is not in the
// table does not exist, and a binding in the table is documented.
func (m *model) helpBox(width int) []string {
	inner := width - 6
	if inner < 1 {
		inner = 1
	}
	keyWidth := 0
	for _, binding := range m.km.effectiveBindings() {
		if len(binding.Keys) == 0 {
			continue
		}
		if w := lipgloss.Width(strings.Join(binding.Keys, " / ")); w > keyWidth {
			keyWidth = w
		}
	}
	if cap := inner * 45 / 100; keyWidth > cap {
		keyWidth = cap
	}
	if keyWidth < 1 {
		keyWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Keys")}
	for _, binding := range m.km.effectiveBindings() {
		if len(binding.Keys) == 0 {
			// An action the user unbound has no key to document.
			continue
		}
		content = append(content, m.helpRow(helpKeys(binding.Keys), binding.Help, keyWidth, inner))
	}

	// The commands of the harness are what the user can type in the
	// prompt, so they belong in the help next to the keys.
	content = append(content, "")
	content = append(content, m.theme.boxTitle.Render("Commands"))
	addCommand := func(command, desc string) {
		content = append(content, m.helpRow(command, desc, keyWidth, inner))
	}
	addCommand("/btw <question>", "side question answered from context, not kept in the thread")
	addCommand("/compact [focus]", "summarize the conversation now and keep the recent tail; the focus is preserved above all")
	addCommand("/factory [list|status|why|<id>|new|mine]", "manage factory playbooks: list, show, status, why, pause, resume, skip, off, check, approve, revoke, new, mine, report, export or forget; /factory <id> loads one")
	addCommand("/sessions [query]", "browse, search and resume past sessions")
	addCommand("/fork", "branch the conversation here; files on disk are not rolled back")
	addCommand("/undo", "undo the last turn (conversation and files benett's edit tools changed; shell edits are not restored)")
	addCommand("/redo", "bring back the turn the last undo rolled back")
	addCommand("/rewind", "roll back to before an earlier prompt: both, code only or conversation only (shell edits are not restored)")
	addCommand("/diff", "review what changed: scopes, split view, hunk jump and mark-reviewed (last turn = edit-tool snapshots)")
	addCommand("/export", "export this session as Markdown or JSON, scrubbed for known credential patterns")
	addCommand("/memory", "view, switch off or wipe the notes the agent keeps between sessions for this project")
	addCommand("/permissions", "show the permission mode, the ordered rules, the allowlist counts and the auto-review policy")
	addCommand("/mcp", "show the remote MCP sign-in state, sign in with [a] or log out with [l]")
	addCommand("/usage", "show the session spend by model, totals, estimated cost and context fill (/cost and /stats are aliases)")
	addCommand("/doctor", "check the configuration, credential presence, provider reachability and MCP server health")
	addCommand("/hooks", "list the hooks, review the project hooks that are skipped and approve one with [a]")
	addCommand("/approve-last", "override the last auto-review denial for this session, then ask benett to retry it")
	addCommand("/agents", "background agents by state: peek, steer or close one without leaving the main session")
	addCommand("/agent <name> <brief>", "start a subagent in the background on the brief")
	addCommand("/loop <interval> <prompt>", "repeat a prompt on an interval (min 5s); /loop <prompt> is self-paced, /loop once <RFC3339> <prompt> a reminder, /loop cron:<expr> <prompt> a cron")
	addCommand("/loop list | stop <id>", "list the scheduled loops or cancel one (/loops opens the list too)")
	addCommand("/loops", "scheduled loops: next run, runs and expiry; [d] deletes the selected loop")
	addCommand("/connect", "save a provider's API key to the user config outside the project (restart benett to use it)")
	addCommand("/models", "list provider models with context windows and switch mid-session")
	addCommand("/model [name]", "switch the model mid-session; the conversation continues")
	addCommand("/effort ["+effortVocabulary+"]", "set reasoning effort where the model supports it")
	addCommand("/context [auto|<tokens>]", "set a session-only context window override, or auto to clear it")
	addCommand("/theme [name]", "pick a palette with live preview and save it; [t] cycles auto, dark and light")
	addCommand("/keybindings", "show the effective keys and reload keybindings.json; [r] reloads")
	addCommand("/help", "show the keys, the commands and the plugins of this session")
	addCommand("/thinking", "show or hide the model's reasoning blocks (config: ui.show_thinking)")
	addCommand("/vim", "toggle vim editing of the prompt for the session (config: ui.vim_mode)")
	addCommand("/editor", "write the prompt in $EDITOR and read it back on save (ctrl+e)")

	// The custom commands of the session are what the user can type in the
	// prompt, so they belong in the Commands section beside the built-ins.
	// A large directory is capped: a command list that pushes the keys off
	// the help is a help nobody reads.
	for i, command := range m.commands {
		if i >= maxHelpCommands {
			content = append(content, m.theme.dim.Render(truncateEnd(
				fmt.Sprintf("… and %d more", len(m.commands)-i), inner)))
			break
		}
		addCommand("/"+stripControlSequences(command.Name), firstLine(stripControlSequences(command.Description)))
	}

	// The skills are part of what the user can do, so they belong in the
	// help: a skill the user does not know about is a skill nobody uses.
	if len(m.skills) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Skills"))
		for _, skill := range m.skills {
			content = append(content, m.helpRow("/"+stripControlSequences(skill.Name),
				stripControlSequences(skill.Description), keyWidth, inner))
		}
	}

	// The subagents are what the model may call, so the user has to know
	// what they are.
	if len(m.subagents) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Subagents"))
		for _, agent := range m.subagents {
			content = append(content, m.helpRow(stripControlSequences(agent.Name),
				stripControlSequences(agent.Description), keyWidth, inner))
		}
	}

	// The MCP servers are the tools of a third party. The user has to
	// know which servers are there: a tool of a server the user forgot
	// about is a tool the model may call.
	if m.mcpSessions != nil {
		sessions := m.mcpSessions()
		if len(sessions) > 0 {
			content = append(content, "")
			content = append(content, m.theme.boxTitle.Render("MCP servers"))
			for _, session := range sessions {
				content = append(content, m.helpRow(stripControlSequences(session.Name),
					stripControlSequences(fmt.Sprintf("%d tools, protocol %s", session.Tools, session.Version)),
					keyWidth, inner))
				if instructions := stripControlSequences(session.Instructions); instructions != "" {
					content = append(content, m.theme.dim.Render(truncateEnd(
						"  instructions: "+instructions, inner)))
				}
			}
		}
	}

	// The plugins are bundles of components of a third party. The user has
	// to know that they are there: a plugin that is mounted adds skills,
	// agents, hooks and servers to the session.
	if len(m.plugins) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Plugins"))
		for _, plugin := range m.plugins {
			name := stripControlSequences(plugin.Name)
			if plugin.Version != "" {
				name += " " + stripControlSequences(plugin.Version)
			}
			if plugin.Disabled {
				content = append(content, m.theme.dim.Render(truncateEnd(name+" (disabled)", inner)))
				continue
			}
			content = append(content, m.helpRow(name, stripControlSequences(pluginDescription(plugin)), keyWidth, inner))
		}
	}

	content = append(content, m.footerStyle(truncateEnd("[esc/?] close · [up/down/pgup/pgdn] scroll", inner)))
	return boxLines(m.theme.box, content, width)
}

// scrolledHelp clips the help box to the rows the conversation area
// actually shows and applies the help scroll.
//
// The top and bottom borders stay on screen while the interior scrolls,
// and the footer line stays pinned above the bottom border, so the box
// never looks cut off at the prompt.
func (m *model) scrolledHelp(width, available int) []string {
	box := m.helpBox(width)
	if available < 1 {
		available = 1
	}
	if len(box) <= available {
		return box
	}
	if available < 3 {
		return box[:available]
	}

	interior := box[1 : len(box)-1]
	if len(interior) == 0 {
		return box[:available]
	}
	footer := interior[len(interior)-1]
	scrollable := interior[:len(interior)-1]
	window := available - 3
	if window < 1 {
		window = 1
	}
	maxScroll := len(scrollable) - window
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.helpScroll > maxScroll {
		m.helpScroll = maxScroll
	}
	if m.helpScroll < 0 {
		m.helpScroll = 0
	}

	end := m.helpScroll + window
	if end > len(scrollable) {
		end = len(scrollable)
	}
	out := make([]string, 0, available)
	out = append(out, box[0])
	out = append(out, scrollable[m.helpScroll:end]...)
	out = append(out, footer)
	out = append(out, box[len(box)-1])
	return out
}

// pluginDescription renders what a plugin contributes to the session.
func pluginDescription(plugin plugins.Plugin) string {
	parts := []string{}
	if len(plugin.Skills) > 0 {
		parts = append(parts, fmt.Sprintf("%d skills", len(plugin.Skills)))
	}
	if len(plugin.Agents) > 0 {
		parts = append(parts, fmt.Sprintf("%d agents", len(plugin.Agents)))
	}
	if len(plugin.Hooks) > 0 {
		parts = append(parts, fmt.Sprintf("%d hooks", len(plugin.Hooks)))
	}
	if len(plugin.Servers) > 0 {
		parts = append(parts, fmt.Sprintf("%d MCP servers", len(plugin.Servers)))
	}

	description := plugin.Description
	if len(parts) == 0 {
		return description
	}
	if description == "" {
		return strings.Join(parts, ", ")
	}
	return description + " (" + strings.Join(parts, ", ") + ")"
}
