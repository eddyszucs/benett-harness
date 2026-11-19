# benett-harness

A terminal-first AI coding agent harness, written in Go.

`harness` is not a chatbot with a terminal bolted on. It is the machinery an
agentic coding loop needs — providers, tools, permissions, skills, subagents,
plugins, MCP servers, hooks and resumable sessions — driven from a full-screen
TUI.

```
┌─ harness ─────────────────────────────────────────────────────┐
│  ▸ user: refactor the order grid query into the repository     │
│                                                               │
│  harness · read_file                                          │
│  harness · grep  "order_grid"                                  │
│  harness · apply_patch                                        │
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

**Pre-implementation.** The repository currently holds the project skeleton,
the CI pipeline and the contribution contract — not the product yet. The
implementation is under way.

## What it will do

| Capability | Detail |
|---|---|
| **Providers** | Anthropic Messages format (Claude, MiniMax M3) and OpenAI-compatible format (OpenRouter, gateways, local runtimes) |
| **Tools** | Filesystem, cross-platform shell, web search/fetch, plus every tool exposed by an MCP server |
| **Permissions** | Four modes, per-project allowlist, interactive approval, and a hard guard on git write operations |
| **Skills** | `SKILL.md` files with YAML frontmatter, invoked as `/name` or chosen by the model |
| **Subagents** | Markdown-defined agents, each with its own context window and tool set, run in-process |
| **Plugins** | Bundles of skills, agents, hooks and MCP servers under one namespace |
| **Hooks** | Shell commands around `SessionStart`, `PreToolUse`, `PostToolUse`, `Stop` |
| **MCP** | stdio and streamable-HTTP transports, tools exposed as `server/tool` |
| **Sessions** | JSONL transcripts, resumable, with context compaction |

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

## Building

```bash
go build ./...
go test ./...
go build -o dist/harness ./cmd/harness
```

Requires Go 1.25 or newer.

## Using

Once built:

```bash
harness                      # interactive TUI
harness --print "add a test" # one-shot, non-interactive
harness --resume <id>       # continue a previous session
```

Configuration lives in `~/.harness/config.json` (git-ignored), outside the
checkout entirely. The schema is documented in
[`CONTRIBUTING.md`](CONTRIBUTING.md).

## Security

Credentials never belong in this repository. The harness reads them from the
environment or from `~/.harness/config.json`, which lives outside the checkout.

Three layers keep them out:

- `.gitignore` excludes `.env`, `*.pem`, `*.key`, `.harness/config.json` and
  friends.
- CI runs [gitleaks](https://github.com/gitleaks/gitleaks) over the entire
  history on every push and pull request, plus a credential-pattern scan of
  the working tree. Both must pass before a pull request can merge.

A secret that reaches the history is burned: rotate it, then remove it.

## Contributing

Read [`CONTRIBUTING.md`](CONTRIBUTING.md) first — it covers the git workflow,
the code conventions, the extension file formats and the security rules.

## License

[MIT](LICENSE)
