# benett-harness

A terminal-first AI coding agent harness, written in Go.

`benett` is not a chatbot with a terminal bolted on. It is the machinery an
agentic coding loop needs — providers, tools, permissions, skills, subagents,
plugins, MCP servers, hooks and resumable sessions — driven from a full-screen
TUI.

```
┌─ benett ─────────────────────────────────────────────────────┐
│  ▸ user: refactor the order grid query into the repository     │
│                                                               │
│  benett · read_file                                          │
│  benett · grep  "order_grid"                                  │
│  benett · apply_patch                                        │
│  ✓ 3 files changed                                            │
│                                                               │
│  The query now lives in OrderRepository::applyGridFilter...   │
│                                                               │
├───────────────────────────────────────────────────────────────┤
│  ❯ ▌                                                             │
│  miniMax/MiniMax-M3 · 42% ctx · feat/grid-query · ⎇ 12.4k tok  │
└───────────────────────────────────────────────────────────────┘
```

## Status

**Phase 1 to Phase 8 are built.** The binary boots, loads its configuration,
talks to a model over the Anthropic Messages format or the OpenAI-compatible
format, and runs the agent loop with the built-in tools behind the permission
model.

What works today:

- `benett` — the interactive session: a streaming conversation, tool calls
  with live status, and the approval modal.
- `benett --print "…"` — one task, non-interactive, for scripts and CI.
- The built-in tools: `read_file`, `read_files`, `write_file`, `edit_file`,
  `apply_patch`, `ls`, `glob`, `grep`, `shell`, `shell_output`, `shell_stop`,
  `web_fetch`, `todo` and `plan`.
- The permission model: four modes, a three-level allowlist, and a guard that
  always asks before a git write, whatever the allowlist says.
- Project instructions: `AGENTS.md` and `CLAUDE.md` are collected from the
  working directory upwards and injected into the system prompt.
- Skills: a `SKILL.md` in `.benett/skills/<name>/` or in
  `~/.benett/skills/<name>/`. The model sees the name and the description of
  every skill; the body is injected when the skill is invoked with `/name`.
  A resumed session keeps the name of the skills that were invoked and says
  that their bodies are gone. The decisions are in `docs/ARCHITECTURE.md` §9.
- Subagents: a markdown file with a frontmatter in `.benett/agents/<name>/`
  or in `~/.benett/agents/<name>/`. The model runs one with the `task`
  tool; the subagent has its own context window, its own tool set and its
  own result, and only that result reaches the parent. The decisions are in
  `docs/ARCHITECTURE.md` §9.
- MCP: the servers of `.benett/.mcp.json` and of `~/.benett/.mcp.json`
  become the tools of the model, called `server/tool`. The client speaks
  both eras of the protocol, so it works with a server of today and with a
  server of last year. The decisions are in `docs/ARCHITECTURE.md` §8.
- Plugins: a directory with a `plugin.json` in `.benett/plugins/<name>/` or in
  `~/.benett/plugins/<name>/`. Its skills, agents, hooks and MCP servers are
  mounted under the namespace `plugin/<name>`, and the harness installs
  nothing: a plugin is a directory somebody copies in. The decisions are in
  `docs/ARCHITECTURE.md` §9.
- Hooks: shell commands in `.benett/hooks/hooks.json` and
  `~/.benett/hooks/hooks.json`, around `SessionStart`, `PreToolUse`,
  `PostToolUse`, `PostToolUseFailure` and `Stop`. A hook of the user or of the
  project may refuse a call; a hook of a plugin may only ask, because a
  third party does not take the decision away from the user. The decisions
  are in `docs/ARCHITECTURE.md` §10.
- The web: `web_fetch` reads a page and returns its readable text, and
  `web_search` searches the web — with the search of the provider when the
  provider has one, and with the search of the harness otherwise. The
  content of a page is data and never an instruction, and a fetch asks
  before it happens, because it brings the content of a third party into
  the context of the model. The decisions are in `docs/ARCHITECTURE.md` §5.
- The task list of the model: the `todo` tool writes it, the panel above the
  prompt shows it, and a resumed session rebuilds it from the transcript.
- The plan mode: the model presents a plan with the `plan` tool, the user
  reads it in a modal and decides, and the session continues with the
  writes. The decisions are in `docs/ARCHITECTURE.md` §5.
- Sessions: every session is a JSONL transcript, and `benett --resume <id>`
  continues it. A credential never enters a transcript. The hundred most
  recent transcripts are kept; the count is a setting (`sessions.max_count`).
- Compaction: the context is measured, not guessed, and the oldest messages
  are summarized when the window fills up. The task, the decisions, the paths
  and the plan survive the summary.

What is next: the hardening pass and the release — the remaining phase of
`docs/ARCHITECTURE.md`.

## What it does

| Capability | Detail |
|---|---|
| **Providers** | Anthropic Messages format (Claude, MiniMax M3) and OpenAI-compatible format (OpenRouter, gateways, local runtimes) |
| **Tools** | `read_file`, `read_files`, `write_file`, `edit_file`, `apply_patch`, `ls`, `glob`, `grep`, `shell`, `shell_output`, `shell_stop`, `web_fetch`, plus every tool an MCP server exposes |
| **Permissions** | Four modes, a three-level allowlist, an approval modal, and a guard that always asks before a git write |
| **Skills** | `SKILL.md` files with a flat frontmatter, invoked by the user as `/name` — the model sees the name and the description, never the body |
| **Subagents** | Markdown-defined agents, each with its own context window and tool set, run in-process by the `task` tool |
| **Plugins** | Directories with a `plugin.json`, mounting skills, agents, hooks and MCP servers under `plugin/<name>` |
| **Hooks** | Shell commands around `SessionStart`, `PreToolUse`, `PostToolUse`, `PostToolUseFailure` and `Stop` |
| **MCP** | stdio and streamable-HTTP transports, tools exposed as `server/tool` |
| **Sessions** | JSONL transcripts under `~/.benett/sessions/`, resumable, with measured compaction |
| **Web tools** | `web_fetch` returns the readable text of a page, `web_search` searches the web — the text of a page is data and never an instruction |
| **Task list** | The `todo` tool writes it, the panel above the prompt shows it, a resumed session rebuilds it |
| **Plan mode** | The `plan` tool presents a plan, the user reads it in a modal and decides, and the session continues with the writes |

File formats are deliberately compatible with Claude Code, so skills, agents,
MCP configs and hooks written for it work unchanged.

## Platforms

Windows, Linux and macOS, from day one. Every shell invocation, path and line
ending is handled explicitly — no POSIX assumptions leaking into Windows.

## Principles

- The agent loop is the product; everything else plugs into it.
- Explicit dependency injection — no global registries.
- Fail loudly: a blocked tool returns a precise error, never a fake success.
- Compatible where it is free, opinionated where it matters.

## Installing

```bash
go install github.com/eddyszucs/benett-harness/cmd/benett@latest
```

`go install` puts the binary in `$(go env GOPATH)/bin` — under your user
profile on Windows, `~/go/bin` elsewhere — which has to be on your `PATH`
for the `benett` command to resolve.

From a checkout, the same thing with a version string:

```bash
go install -ldflags "-X main.version=$(git describe --tags --always)" ./cmd/benett
```

Or build without installing:

```bash
go build -o dist/benett ./cmd/benett
```

Requires Go 1.25 or newer.

## Building and testing

```bash
go build ./...
go test ./...
go vet ./...
golangci-lint run
```

## Using

Once built:

```bash
benett                      # interactive TUI
benett "add a test"         # one-shot, non-interactive
benett --print "add a test" # the same, spelled out
benett --model minimax/MiniMax-M3.1-Flash
benett --permission-mode acceptEdits
benett --workdir /path/to/project
benett --resume             # continue the most recent session
benett --resume <id>        # continue that one
```

The flags may come in any order, before or after the task.

A session is a JSONL transcript under `~/.benett/sessions/`. The identifier
of a session is in the status bar of the interactive session, and the
non-interactive mode prints it on the standard error output.

Credentials come from the environment (`ANTHROPIC_API_KEY`, `MINIMAX_API_KEY`,
`OPENROUTER_API_KEY`) or from `~/.benett/config.json`:

```json
{
  "model": "minimax/MiniMax-M3.1-Flash",
  "providers": {
    "minimax": { "api_key": "your-key-here" }
  }
}
```

A key in the *project* configuration (`.benett/config.json`) is ignored: that
file lives inside the repository, so it would be committed. A project
configures credentials through the environment instead.

The web search of the harness needs a key too, and it comes from the
environment the same way:

```bash
export BRAVE_SEARCH_API_KEY="…"
```

Providers that search on their own servers — the Anthropic API and MiniMax —
do not need one. Which search a session uses is a setting of the provider:
`"web_search": "provider"` or `"web_search": "harness"`.

The rest of the configuration lives in `~/.benett/config.json`
(git-ignored), outside the checkout entirely, and a project can override it in
`.benett/config.json`. The schema is documented in
[`CONTRIBUTING.md`](CONTRIBUTING.md).

## Security

Credentials never belong in this repository. benett reads them from the
environment or from `~/.benett/config.json`, which lives outside the checkout.

Three layers keep them out:

- `.gitignore` excludes `.env`, `*.pem`, `*.key`, `.benett/config.json` and
  friends.
- CI runs [gitleaks](https://github.com/gitleaks/gitleaks) over the entire
  history on every push and pull request, plus a credential-pattern scan of
  the working tree. Both must pass before a pull request can merge.
- CI scans the title and the body of every pull request, and the body of
  every release, for a credential and for a path into a local machine. The
  notes of a release are generated from the titles of the pull requests, so a
  title is published text too.

A secret that reaches the history is burned: rotate it, then remove it.

## Contributing

Read [`CONTRIBUTING.md`](CONTRIBUTING.md) first — it covers the git workflow,
the code conventions, the extension file formats and the security rules.

## License

[MIT](LICENSE)
