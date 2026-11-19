# Architecture

Design and build order for `benett-harness`. The binding working agreement is
in [`AGENTS.md`](../AGENTS.md); this document explains **what we build and
how the pieces fit**.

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
├── cmd/harness/
│   └── main.go                 # entry point: flags, signals, app.Run()
│
├── internal/
│   ├── app/                    # composition root, startup/shutdown, wiring
│   ├── tui/                    # Bubble Tea models, views, keymap, theme
│   │   ├── model.go            # root tea.Model
│   │   ├── conversation.go     # message stream, streaming renderer
│   │   ├── input.go            # prompt editor, history
│   │   ├── approval.go         # permission dialog
│   │   ├── toolview.go         # tool call rendering, diffs
│   │   └── theme.go            # colors, symbols
│   ├── config/
│   │   ├── config.go           # Config struct, defaults, merge
│   │   ├── paths.go            # ~/.harness, project .harness, XDG/AppData
│   │   └── load.go             # env > project > user > defaults
│   ├── provider/
│   │   ├── provider.go         # Provider, Request, Response, EventSink
│   │   ├── registry.go         # model string -> provider routing
│   │   ├── anthropic/          # Anthropic Messages format client
│   │   └── openai/             # OpenAI-compatible client
│   ├── agent/
│   │   ├── loop.go             # the agent loop
│   │   ├── context.go          # system prompt + history assembly
│   │   ├── compact.go          # context compaction / summarization
│   │   └── subagent.go         # subagent runner (in-process)
│   ├── tools/
│   │   ├── tool.go             # Tool interface, schema helpers
│   │   ├── registry.go         # registry, name resolution
│   │   ├── fs.go               # read, write, edit, glob, grep, ls, mkdir
│   │   ├── patch.go            # apply_patch (context-matching)
│   │   ├── shell.go            # cross-platform shell execution
│   │   ├── web.go              # web_search, web_fetch
│   │   ├── task.go             # spawn a subagent
│   │   ├── todo.go             # task list management
│   │   └── plan.go             # plan mode / ExitPlanMode
│   ├── permission/
│   │   ├── permission.go       # Mode, Decision, Manager
│   │   ├── allowlist.go        # read/write permissions.json
│   │   └── approver.go         # approval interface (TUI implements it)
│   ├── session/
│   │   ├── session.go          # Session model
│   │   ├── store.go            # JSONL transcript store
│   │   └── resume.go           # rebuild context from a transcript
│   ├── skills/
│   │   ├── skill.go            # Skill, frontmatter, directives
│   │   ├── loader.go           # discovery across all roots
│   │   └── inject.go           # skill content injection
│   ├── subagent/
│   │   ├── agent.go            # agent definition
│   │   └── loader.go           # discovery
│   ├── plugins/
│   │   ├── plugin.go           # Plugin, manifest
│   │   ├── loader.go           # discovery + namespacing + mounting
│   ├── mcp/
│   │   ├── client.go           # JSON-RPC client
│   │   ├── stdio.go            # stdio transport
│   │   ├── http.go             # streamable HTTP transport
│   │   └── manager.go          # lifecycle, tool exposure
│   ├── hooks/
│   │   ├── hooks.go            # events, config, matching
│   │   └── exec.go             # executor
│   └── prompt/
│       ├── prompt.go           # system prompt assembly
│       └── templates.go        # built-in templates
│
├── docs/
│   ├── ARCHITECTURE.md         # this file
│   └── ...
├── .github/
│   ├── workflows/ci.yml
│   └── pull_request_template.md
├── AGENTS.md
├── README.md
├── CONTRIBUTING.md
└── LICENSE
```

### Dependency direction

```
        tui ──► app ──► agent ──► provider
                 │         │  ──► tools ──► permission
                 │         │  ──► skills, subagent, hooks
                 │         │  ──► session
                 │         └──► mcp (via tools registry)
                 └──► config
```

- `provider` never imports `tools`. `tools` never imports `provider`.
- `permission` is imported by `tools` and `agent`, imports neither.
- `app` is the only package that knows every other package.
- `cmd/harness` imports only `app` and `config`.

---

## 3. The agent loop

```
user input
   │
   ├─► skill invocation? (/name args)  → inject skill body
   ├─► load AGENTS.md chain, CLAUDE.md, memory files
   ├─► assemble context: [system] + [history] + [user]
   │
   └─► loop (max turns, budget-aware):
         │
         ├─► provider.Complete / Stream
         │     └─► sink events → TUI render
         │
         ├─► model returned tool calls?
         │     ├─ no  → finalize: persist session, fire Stop hook, return
         │     └─ yes → for each tool call:
         │            ├─ permission.Decide(name, args)
         │            │     ├─ allow ─► run
         │            │     ├─ deny  ─► feed error back to the model
         │            │     └─ prompt─► TUI approval dialog
         │            ├─ PreToolUse hook (may block)
         │            ├─ execute
         │            └─ PostToolUse / PostToolUseFailure hook
         │
         └─► append tool results as tool-role messages
```

### Context management

- Every request carries the full message list; providers that support prompt
  caching reuse the cached prefix.
- Per-model context window from config, with a conservative default.
- Reserved budget for system prompt + tool schemas + the next response.
- When history crosses the threshold, **compact**: summarize the oldest
  messages into a single summary message, keep the recent tail verbatim.
- Compaction must preserve: the user's original task, decisions made, file
  paths touched, and the current plan. A summary that drops the active task
  is a bug.
- A tool result that exceeds a size cap is truncated with a marker rather
  than silently cut.

---

## 4. Providers

### Interface

```go
type Provider interface {
    Name() string
    Complete(ctx context.Context, req Request) (*Response, error)
    ContextWindow(model string) int
}

type Streamer interface {
    Stream(ctx context.Context, req Request, sink EventSink) (*Response, error)
}
```

`Request` carries messages, tool definitions, model id, max tokens, and
provider-specific options. `Response` carries content blocks, tool calls, stop
reason and usage.

### Anthropic format

- `POST {base_url}/v1/messages`, `anthropic-version: 2023-06-01`.
- Auth: `x-api-key` header, or `Authorization: Bearer` when configured.
- Content blocks, not string concatenation: `text`, `tool_use`, `tool_result`.
- Streaming: SSE with `content_block_delta`, `input_json_delta`,
  `message_delta`.
- Used by Claude models **and** MiniMax M3 (MiniMax exposes an
  Anthropic-compatible endpoint).

### OpenAI format

- `POST {base_url}/chat/completions`, Bearer auth.
- `messages` with `role`/`content`, `tools` as function definitions.
- Streaming: SSE with `choices[].delta`.
- Used by OpenRouter, Groq, vLLM, Ollama, LM Studio, and any gateway that
  speaks OpenAI.

### Model routing

A model string is `provider/model` (e.g. `minimax/MiniMax-M3`,
`anthropic/claude-sonnet-4-5`). A bare model resolves against the default
provider. Unknown model → explicit error listing the known models, never a
silent fallback.

### Context windows

Declared per model in config. A model with no declared window falls back to
the provider default and logs a warning. The window drives compaction, never
the other way round.

---

## 5. Tools

### Built-in set

| Tool | Purpose |
|---|---|
| `read_file` | Read a file, with line numbers and offset/limit |
| `write_file` | Create or overwrite a file |
| `edit_file` | Exact-string replace (unique match required) |
| `apply_patch` | Context-matching multi-hunk patch, the preferred edit tool |
| `ls` | List a directory with size and mtime |
| `glob` | Find files by pattern, sorted by mtime |
| `grep` | Regex content search across files |
| `shell` | Run a command in the platform shell |
| `web_search` | Web search |
| `web_fetch` | Fetch a URL and return readable text |
| `task` | Spawn a subagent |
| `todo` | Read and update the task list |
| `plan` | Present a plan and request approval (plan mode) |

### Shell portability

```go
func shellCommand(ctx context.Context, cmd string) (string, error)
```

- Windows: `cmd /c`, with `powershell -NoProfile -Command` as an option.
- Linux/macOS: `/bin/sh -c`, with `bash -c` as an option.
- The tool description states the active shell, so the model emits correct
  syntax instead of guessing.
- Timeout is configurable (default 120s), output is capped, and the process
  tree is killed on timeout.
- Long-running commands should support a background mode with an output
  handle, so the agent does not block on a dev server.

### Tool results

Every result is a string plus optional structured metadata. Large results are
truncated with an explicit `… [truncated N bytes]` marker. Errors returned to
the model are phrased as actionable facts, not stack traces.

---

## 6. Permissions

```go
type Decision int
const (
    Allow Decision = iota
    Deny
    Prompt
)

type Manager interface {
    Decide(ctx context.Context, call ToolCall) (Decision, error)
    Remember(call ToolCall, allow bool, scope Scope) error
}
```

- `allowlist.json` is read at startup, written on "allow always".
- The allowlist is keyed by tool name and, for path-scoped tools, by path
  pattern.
- Git write operations are checked by a dedicated `gitGuard` that is consulted
  before the general allowlist and always returns `Prompt`. This cannot be
  overridden by configuration — it is the safety invariant of the product.

---

## 7. Sessions

- One JSONL transcript per session under `~/.harness/sessions/<id>.jsonl`.
- Events: `session_start`, `user_message`, `assistant_message`, `tool_call`,
  `tool_result`, `compaction`, `session_end`.
- Resume: `harness --resume <id>` rebuilds the context from the transcript.
- Compaction rewrites the transcript with a summary event so a resumed session
  has the same context as a live one.
- Secrets never enter a transcript. Tool arguments are redacted for
  environment-reading tools.

---

## 8. MCP

- Transports: **stdio** (subprocess, JSON-RPC over stdin/stdout) and
  **streamable HTTP**.
- Servers are started lazily on first use, or eagerly at startup if
  `--mcp-eager` is passed.
- Tools are exposed to the model as `server/tool`.
- Server stdout that is not valid JSON-RPC is captured as the server's log
  channel and shown in the TUI, not parsed.
- A server that fails to start is reported and skipped; it never blocks
  startup.
- Connection errors surface as tool errors naming the server.

---

## 9. Skills, subagents, plugins

- **Skills** are discovered from user, project, and plugin roots. The model
  sees only the `name` + `description` of every skill in the system prompt
  (cheap), and the full body is injected only when invoked. This is the
  context-budget discipline that makes many skills affordable.
- **Subagents** run in-process: own goroutine, own message list, own context
  window, own tool permission set. The parent receives a final result string.
  Subagents may not spawn further subagents (depth limit 1) — this keeps the
  recursion bounded and the TUI comprehensible.
- **Plugins** are directories with a `plugin.json`. Mounting a plugin mounts
  its skills, agents, hooks and MCP servers, all namespaced `plugin/<name>`.
  Unmounting removes skills and agents; hooks and MCP servers are restarted
  rather than hot-unmounted.

---

## 10. Hooks

| Event | When | Can block |
|---|---|---|
| `SessionStart` | session begins | no |
| `PreToolUse` | before a tool runs | yes (non-zero exit) |
| `PostToolUse` | after a tool succeeds | no |
| `PostToolUseFailure` | after a tool fails | no |
| `Stop` | agent finishes responding | no |

Hook commands run with the project directory in `CLAUDE_PROJECT_DIR` and the
session id in `HARNESS_SESSION_ID`.

---

## 11. TUI

Bubble Tea, lipgloss for layout, bubbles for widgets.

Views:
- **Conversation** — the message stream: user messages, assistant text with
  live streaming, tool calls with a live status line, tool results collapsible.
- **Input** — multi-line editor with history, slash-command completion, and
  `@file` mention completion.
- **Approval** — a modal over the conversation: tool, arguments, the diff if
  the tool writes, and the four choices.
- **Status bar** — model, context usage, branch, session id, token spend.

Key bindings are defined in one place (`internal/tui/keymap.go`) and rendered
in a help overlay. The conversation view must remain readable when the
terminal is 80 columns wide.

---

## 12. Cross-platform strategy

| Concern | Approach |
|---|---|
| Paths | `path/filepath` everywhere; no string concatenation of separators |
| Shell | Platform-selected, declared to the model in the tool description |
| Line endings | LF in the repo, `core.autocrlf=input`; tools normalize on read |
| Env vars | `XDG_*` on Linux, `~/Library/Application Support` on macOS, `%APPDATA%` on Windows |
| Binary | `dist/{harness,harness.exe}`; CI matrix builds all three |
| Terminal | No ANSI-only assumptions beyond Bubble Tea's capabilities; no full-screen mode required for `--print` output |

`harness --print "<task>"` runs one task non-interactively and exits with the
final message on stdout. This is the mode used by CI, scripts and tests.

---

## 13. Roadmap — building v0.1 to full parity

Each phase ends with a green tree and a working binary.

### Phase 1 — Skeleton and TUI shell
`go.mod`, composition root, config loading, provider interface, Anthropic
provider, `internal/tui` root model, message list, input box, streaming
render, `--print` mode.
**Exit:** `harness --print "say hi"` streams a reply from a real model.

### Phase 2 — Tools and permissions
File tools (read/write/edit/apply_patch/ls/glob/grep), cross-platform shell,
tool registry, permission modes, allowlist, TUI approval modal, git guard.
**Exit:** the agent edits a file in a scratch repo with approval, and cannot
commit without an explicit confirmation.

### Phase 3 — Sessions and context
JSONL session store, resume, compaction with summarization, token accounting,
per-model context windows.
**Exit:** a long session survives compaction and resumes with intact context.

### Phase 4 — Skills and AGENTS.md
Skill discovery across roots, frontmatter, injection, slash commands, the
AGENTS.md instruction chain, global user skills.
**Exit:** `/skill` invocations work and a project AGENTS.md changes behavior.

### Phase 5 — Subagents
Agent definitions, discovery, the `task` tool, in-process runner with an
isolated context window, TUI rendering of a running subagent.
**Exit:** a subagent performs a scoped investigation and returns a result.

### Phase 6 — MCP
Stdio client, streamable HTTP client, manager, tool exposure as `server/tool`,
lazy startup, error surfacing.
**Exit:** a real MCP server's tools are callable by the model.

### Phase 7 — Plugins and hooks
Plugin manifest and discovery, component mounting and namespacing,
enable/disable, the full hook event set.
**Exit:** a plugin contributes a skill, an agent and a working hook.

### Phase 8 — Web tools, polish, release
`web_search` / `web_fetch`, todo list tool, plan mode, theme, help overlay,
keymap, README, install instructions, release pipeline.
**Exit:** `v0.1.0` tagged, binaries published for all three platforms.

### Phase 9 — Hardening
Race detector clean, context compaction quality pass, error-message audit,
documentation pass, a second opinion on the permission model.
**Exit:** a fresh clone builds, tests, and runs on all three platforms.

---

## 14. Testing strategy

- **Unit tests** for every package with logic: frontmatter parsing, config
  merging, allowlist matching, patch application, permission decisions,
  compaction, provider request/response translation.
- **Golden tests** for provider payload translation (Anthropic and OpenAI
  request/response shapes) and for the prompt assembly.
- **Integration tests** against a fake provider that replays scripted
  responses, asserting the tool-call sequence and the resulting file state.
- **No live API calls in CI.** The Anthropic and OpenAI clients are tested
  against recorded fixtures.
- **TUI tests** drive the Bubble Tea model directly and assert on the view
  model, not on rendered pixels.
