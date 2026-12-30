# Architecture

Design and build order for `benett-harness`. This index and the area documents it
links explain **what the harness is and how the pieces fit**. The rules of a
contribution are in [`CONTRIBUTING.md`](../CONTRIBUTING.md).

---

## Where to read

The architecture is split into one file per area. Read this index, then the
area file(s) your task touches. Section numbers are unchanged from the
original single document, so inline references such as "§8" still identify
the same section; use the table below to find the file that holds it.

| Area | File | Sections |
|---|---|---|
| The agent loop and the system prompt | [agent-loop.md](agent-loop.md) | 3 |
| Providers | [providers.md](providers.md) | 4 |
| Tools | [tools.md](tools.md) | 5 |
| Permissions | [permissions.md](permissions.md) | 6 |
| Sessions | [sessions.md](sessions.md) | 7 |
| MCP | [mcp.md](mcp.md) | 8 |
| Skills, subagents, plugins | [skills-subagents-plugins.md](skills-subagents-plugins.md) | 9 |
| Factories | [factories.md](factories.md) | 9a |
| Auto-memory | [auto-memory.md](auto-memory.md) | 9b |
| Hooks | [hooks.md](hooks.md) | 10 |
| TUI, cost, stats and the doctor | [tui.md](tui.md) | 11, 11a |
| Cross-platform strategy and headless events | [platform.md](platform.md) | 12 |
| Roadmap | [roadmap.md](roadmap.md) | 13 |
| Known issues | [known-issues.md](known-issues.md) | 13a |
| Testing strategy | [testing.md](testing.md) | 14 |

---

## 1. Principles

1. **The agent loop is the product.** Everything else is a plug-in into one
   loop: providers, tools, skills, subagents, MCP servers, hooks. If a feature
   cannot be expressed as a plug-in, it does not belong in the core.
2. **Explicit dependency injection.** No global registries, no `init()` side
   effects. The composition root in `internal/app` builds the object graph.
   The upstream prototype used a global tool registry; that pattern is
   explicitly rejected.
3. **Platform-native, never platform-assuming.** The harness must behave
   identically on Windows, Linux and macOS. Every shell invocation, every
   path, every line-ending assumption is a portability decision.
4. **Compatible where it is free.** Claude Code's on-disk formats are adopted
   verbatim so skills, agents, MCP configs and hooks written for it work
   unchanged. Our own extensions live in clearly-namespaced extra fields.
5. **Fail loudly.** A blocked tool, a missing model, an unreachable MCP server:
   the model must see a precise error, never a fabricated success.
6. **One release, many phases.** v0.1 ships the full parity surface, built
   bottom-up. Each phase leaves the tree green.

---

## 2. Package layout

```
benett-harness/
├── cmd/benett/
│   └── main.go                 # entry point: flags, signals, app.Run()
│
├── internal/
│   ├── app/                    # composition root, startup/shutdown, wiring
│   │   ├── app.go              # Run, the session, the print mode
│   │   ├── build.go            # Build, by subsystem stages
│   │   ├── builders.go         # provider, tools and policy builders
│   │   ├── validate.go         # the one validation of a run's options
│   │   ├── agents.go           # background agent wiring for the dashboard
│   │   ├── worktree.go         # worktree manager, worktree hooks, the subagent isolator
│   │   └── ...
│   ├── cli/                    # non-interactive subcommands: sessions, diff, stats, doctor, mcp, connect, rewind
│   ├── tui/                    # Bubble Tea models, views, keymap, theme
│   │   ├── model.go            # root tea.Model, the status bar, the help
│   │   ├── conversation.go     # message stream, streaming renderer
│   │   ├── input.go            # prompt editor, history
│   │   ├── approval.go         # permission dialog
│   │   ├── plan.go             # the modal of a plan
│   │   ├── askuser.go          # the modal of a structured question (ask_user)
│   │   ├── side.go             # the modal of a side question (/btw)
│   │   ├── sessions.go         # the modal of the session picker (/sessions)
│   │   ├── export.go           # the modal of the export dialog (/export)
│   │   ├── memory.go           # the modal of the long-term memory (/memory)
│   │   ├── agents.go           # the background agent dashboard (/agents, /agent)
│   │   ├── todo.go             # the panel of the task list
│   │   ├── keymap.go           # the one table of the keys of the session
│   │   ├── keybindings.go      # effective key map, keybindings.json, /keybindings
│   │   ├── vim.go              # vim modes, motions, operators and the register of the prompt
│   │   ├── editor.go           # external-editor handoff of the prompt (ctrl+e, /editor)
│   │   ├── statusline.go       # custom status-line script: tick, payload, render
│   │   ├── notifications.go    # system notifications, the bell and the platform selectors
│   │   ├── script.go           # bounded, timed execution of user helper commands
│   │   ├── theme.go            # palettes, built-in themes, resolution
│   │   └── theme_picker.go     # /theme picker, live preview and save
│   ├── config/
│   │   ├── config.go           # Config struct, defaults, merge
│   │   ├── paths.go            # ~/.benett, profiles, project .benett
│   │   ├── load.go             # flags > env > trusted project > profile > user > defaults
│   │   │                       # (provider base_url/api_key_env/auth and web.search base_url/api_key_env: user/profile/env only)
│   │   └── errors.go
│   ├── trust/                  # the projects the user trusted to contribute privileged configuration
│   ├── provider/
│   │   ├── provider.go         # Provider, Request, Response, EventSink
│   │   ├── registry.go         # model string -> provider routing
│   │   ├── anthropic/          # Anthropic Messages format client
│   │   │   ├── client.go
│   │   │   └── wire.go         # the wire types of the Anthropic API
│   │   └── openai/             # OpenAI-compatible client
│   │       ├── client.go
│   │       └── wire.go
│   ├── httpguard/              # redirect policy of HTTP clients that carry credentials
│   ├── agent/
│   │   ├── loop.go             # the agent loop
│   │   ├── verify.go           # the verification gate: edits, checks, reminders
│   │   ├── stuck.go            # stuck-loop detection: failure fingerprint, duplicate gate, recovery
│   │   ├── commands.go         # custom slash commands: expansion, shell blocks, argument grammar
│   │   ├── side.go             # /btw: a side question outside the conversation
│   │   ├── autoreview.go       # "approve for me": the reviewer for mode-default prompts
│   │   ├── compact.go          # context compaction / summarization
│   │   ├── prune.go            # old tool results pruned under context pressure
│   │   ├── state.go            # structured session state block after compaction
│   │   ├── subagent.go         # subagent runner (in-process, foreground + background handles)
│   │   └── hooks.go            # the hooks around the calls of the model
│   ├── tools/
│   │   ├── tool.go             # Tool interface, schema helpers
│   │   ├── registry.go         # registry, name resolution
│   │   ├── fs.go               # read, write, edit, glob, grep, ls
│   │   ├── read_registry.go    # read-before-write registry and raw-byte hashes
│   │   ├── read_files.go       # several files in one call
│   │   ├── patch.go            # apply_patch (context-matching)
│   │   ├── shell.go            # cross-platform shell execution
│   │   ├── shell_background.go # background jobs, shell_output, shell_stop
│   │   ├── preview.go          # diff preview of a call, for the approval modal
│   │   ├── diffpayload.go      # the capped diff appended to a file change result
│   │   ├── webfetch.go         # web_fetch: a page and its readable text
│   │   ├── htmltext.go         # the readable part of an HTML page
│   │   ├── websearch.go        # web_search: the search of the harness
│   │   ├── searchbrave.go      # the Brave Search API
│   │   ├── todo.go             # the task list of the model
│   │   ├── plan.go             # the plan and the way out of the plan mode
│   │   ├── task.go             # spawn a subagent
│   │   ├── agent.go            # agent_spawn / agent_steer / agent_wait / agent_close / agent_list
│   │   ├── validate.go         # argument validation against the tool schema
│   │   ├── search_tools.go     # search_tools: the deferred catalog and the loading search
│   │   ├── skill.go            # skill: load a skill body into the next request (loop-resolved)
│   │   ├── ask_user.go         # ask_user: a structured question to the user
│   │   ├── shell_stream.go     # live shell output sink and its line writer
│   │   └── memory.go           # memory_read / memory_write: the long-term notes
│   ├── todo/                   # the task list, shared by the tool and the panel
│   │   └── todo.go
│   ├── memory/                 # the notes the agent keeps between sessions
│   │   └── memory.go           # store, keying, sections, bounds, injection index
│   ├── permission/
│   │   ├── permission.go       # Mode, Decision, Manager
│   │   ├── manager.go          # the policy, the decisions, the mode
│   │   ├── allowlist.go        # read/write permissions.json
│   │   ├── rules.go            # ordered allow/ask/deny rules, globs, per-agent rules
│   │   ├── category.go         # auto-review categories and policies
│   │   ├── shellsplit.go       # split a shell command on its separators
│   │   ├── scope.go            # what a rule may be scoped to, per tool
│   │   ├── gitguard.go         # the git write guard
│   │   └── errors.go
│   ├── workspace/              # path resolution against the session directory and write containment
│   ├── session/
│   │   ├── session.go          # Session model, events, identifiers
│   │   ├── store.go            # JSONL transcript store
│   │   ├── library.go          # summaries, metadata, search, name resolution
│   │   ├── resume.go           # rebuild context from a transcript
│   │   ├── export.go           # session export (Markdown/JSON) and import
│   │   └── redact.go           # best-effort credential redaction
│   ├── frontmatter/
│   │   └── frontmatter.go      # the flat key: value parser, shared
│   ├── atomicfile/             # whole-file writes through a temporary file and a rename
│   ├── patchparse/             # the file paths an apply_patch patch touches, one parser for all consumers
│   ├── factories/              # the playbooks of a repeatable job
│   │   ├── factories.go        # the types, the events, the options
│   │   ├── yaml.go             # the YAML subset of a factory frontmatter
│   │   ├── parse.go            # the parser and the linter of a factory
│   │   ├── registry.go         # the three libraries, trust, requires
│   │   ├── glob.go             # the glob of a path predicate
│   │   ├── intent.go           # the intent matcher, negation-aware
│   │   ├── state.go            # the predicates over observed events
│   │   ├── ledger.go           # the runs of a session and their steps
│   │   ├── inject.go           # the block, the digest, the budget
│   │   ├── closing.go          # the stop check and the reminder
│   │   ├── render.go           # list, status, why, steps
│   │   ├── engine.go           # the seam the agent loop calls
│   │   ├── engine_command.go   # the /factory command
│   │   ├── trace.go            # the trace /factory mine reads
│   │   ├── metafactory.go      # the interview and the replay
│   │   ├── report.go           # the cross-session scoreboard
│   │   ├── check.go            # the host-free lint and replay
│   │   ├── store.go            # approvals and ledgers on disk
│   │   └── shipped/            # metafactory-new and metafactory-mine
│   ├── skills/
│   │   ├── skill.go            # Skill, frontmatter, directives
│   │   ├── loader.go           # discovery across all roots
│   │   └── inject.go           # skill content injection
│   ├── commands/
│   │   └── commands.go         # custom slash commands: Command, frontmatter, registry
│   ├── subagent/
│   │   ├── agent.go            # agent definition
│   │   └── loader.go           # discovery
│   ├── plugins/
│   │   ├── plugin.go           # Plugin, manifest, the set of a session
│   │   └── loader.go           # discovery + namespacing + mounting
│   ├── mcp/
│   │   ├── client.go           # JSON-RPC client
│   │   ├── transport.go        # the transport interface
│   │   ├── stdio.go            # stdio transport
│   │   ├── http.go             # streamable HTTP transport
│   │   ├── manager.go          # lifecycle, tool exposure
│   │   ├── config.go           # reading a .mcp.json
│   │   ├── oauth.go            # discovery, registration, PKCE sign-in, refresh, OpenBrowser
│   │   ├── oauth_store.go      # token files: load, save, delete, name validation
│   │   ├── tool.go             # a tool of a server
│   │   └── mcp.go              # the package doc and the shared types
│   ├── hooks/
│   │   ├── hooks.go            # events, the matcher, the config
│   │   ├── config.go           # reading a hooks.json
│   │   └── exec.go             # the executor
│   ├── shell/
│   │   ├── shell.go            # the platform shell, in one place
│   │   ├── shell_unix.go
│   │   └── shell_windows.go    # cmd.exe, with the command line built by hand
│   ├── env/                    # child-process environment without the credentials of the harness
│   ├── limit/                  # bounded writers and UTF-8 caps for child-process output
│   ├── sandbox/                # the OS fence around shell commands
│   │   ├── sandbox.go          # Level, Config, Resolve, Wrap/Release, capability
│   │   ├── seatbelt.go         # the macOS Seatbelt profile builder
│   │   ├── sandbox_linux.go    # Landlock ruleset, hidden __sandbox launcher
│   │   ├── sandbox_darwin.go   # sandbox-exec -p prefix
│   │   ├── sandbox_windows.go  # restricted token (degraded)
│   │   └── sandbox_other.go    # loud refusal on unsupported platforms
│   └── prompt/
│       ├── prompt.go           # package doc, the Prompt type
│       ├── template.go         # template rendering, user replacement
│       ├── compaction.go       # the prompt of the summarization call
│       ├── templates/
│       │   ├── system.md.tpl    # the built-in system prompt
│       │   └── compaction.md.tpl # the built-in compaction prompt
│       ├── instructions.go     # the instruction chain, one file per rule
│       └── env.go              # working directory, branch, git status
│
├── docs/
│   └── ARCHITECTURE.md         # this index and the area documents it links
├── .github/
│   ├── workflows/ci.yml
│   └── pull_request_template.md
├── README.md
├── CONTRIBUTING.md
└── LICENSE
```

### Dependency direction

```
        app ──► tui ──► agent ──► provider
         │               ├──► tools
         │               ├──► permission
         │               ├──► session
         │               ├──► prompt
         │               ├──► skills
         │               └──► commands
         ├──► provider
         ├──► tools
         ├──► permission
         ├──► session
         ├──► prompt
         ├──► skills
         ├──► commands
         └──► config
```

- `provider` never imports `tools`. `tools` never imports `provider`.
- `permission` is imported by `agent` and imports neither.
- `session` imports `provider`, because a transcript holds what the model
  saw, and nothing else.
- `prompt` renders the catalog of the skills, so it knows the `skills`
  package and nothing else of it.
- `commands` imports only `frontmatter`; `agent` owns the expansion of a
  command body, because a shell block runs through the shell package and the
  argument grammar belongs with the loop that receives the arguments.
- `app` is the only package that knows every other package. It builds the
  object graph and hands the pieces to `tui` through parameters, so `tui`
  never imports `app` and no cycle can form.
- `sandbox` imports only the standard library and `golang.org/x/sys`; `tools`
  and `app` use it, and `config` uses its level parser.
- `cmd/benett` imports `app` and `sandbox`: `sandbox.Main` handles the hidden
  `__sandbox` launcher subcommand before any flag is parsed.

---
