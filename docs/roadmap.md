# Roadmap

[Architecture index](ARCHITECTURE.md)

## 13. Roadmap — building v0.1 to full parity
Each phase ends with a green tree and a working binary.

### Phase 1 — Skeleton and TUI shell ✅ built
`go.mod`, composition root, config loading, provider interface, Anthropic
provider, `internal/tui` root model, message list, input box, streaming
render, `--print` mode.
**Exit:** `benett --print "say hi"` streams a reply from a real model.
**Status:** done, verified live against MiniMax M3 and MiniMax M3.1-Flash.

### Phase 2 — Tools and permissions ✅ built
File tools (read/write/edit/apply_patch/ls/glob/grep), cross-platform shell,
tool registry, permission modes, allowlist, TUI approval modal, git guard.
**Exit:** the agent edits a file in a scratch repo with approval, and cannot
commit without an explicit confirmation.
**Status:** done. The tools are covered by unit tests, the write path is
verified live in a throwaway test project, and the unattended write refusal
is verified by the same procedure. The approval modal itself still needs a
human at a terminal.

### Phase 2b — Hardening, tools and prompt ✅ built
The permission layer was hardened around one table of per-tool scopes: the
two defects of PR #1 (apply_patch never auto-approved in `acceptEdits`, one
"allow always" on a patch unlocking writes outside the working directory)
are fixed at the root, and a deny rule can no longer be silently ignored.
The tools gained a background mode for the shell, context lines and paging
for grep, a named hunk in the apply_patch failure, and a diff preview for
the approval modal. The system prompt became a template with an environment
block, per-file project instructions and a cache breakpoint.
**Exit:** the two defects have regression tests that fail against the old
code, and the prompt change is verified against a real model on the same
task.
**Status:** done. The live check passes in a throwaway test project, with and
without `--permission-mode bypass`. The interactive approval modal still
needs a human at a terminal.

### Phase 3 — Sessions and context ✅ built
JSONL session store, resume, compaction with summarization, token accounting,
per-model context windows.
**Exit:** a long session survives compaction and resumes with intact context.
**Status:** done. The store, the rebuild and the compaction are covered by
unit tests, and the live check in a throwaway test project proves the three
things that matter: a session writes a file and the transcript keeps the tool
call and its result; a resumed session answers from the restored context
(with the file moved away, so the answer can only come from the transcript);
and a compaction replaces the history with a summary that keeps the task, the
paths and the plan, and the model continues instead of starting over. The
interactive TUI still needs a human at a terminal.

### Phase 4 — Skills and AGENTS.md ✅ built
Skill discovery across roots, frontmatter, injection, slash commands, the
AGENTS.md instruction chain, global user skills.
**Exit:** `/skill` invocations work and a project AGENTS.md changes behavior.
**Status:** built. The skills live in `internal/skills`, the agent loop
resolves the commands, and the catalog of the skills is in the static half
of the system prompt. The decisions are in §9.

### Phase 5 — Subagents ✅ built
Agent definitions, discovery, the `task` tool, in-process runner with an
isolated context window, TUI rendering of a running subagent.
**Exit:** a subagent performs a scoped investigation and returns a result.
**Status:** built. The definitions live in `internal/subagent`, the runner in
`internal/agent/subagent.go`, the tool in `internal/tools/task.go`. The
decisions are in §9. The live check in a throwaway test project proves four
things: the model calls `task` and the subagent reads a file and returns its
first line; the parent reports that result; a project `AGENTS.md` that
contradicts the definition of the subagent loses to the definition; and a
write by the subagent is refused in an unattended run and allowed when the
permission is granted. The interactive TUI still needs a human at a
terminal.

### Phase 6 — MCP ✅ built
Stdio client, streamable HTTP client, manager, provider-safe aliases for `server/tool`,
lazy startup, error surfacing.
**Exit:** a real MCP server's tools are callable by the model.
**Status:** built. The client and the manager live in `internal/mcp`, the
decisions are in §8. The client speaks both eras of the protocol, so it
works with a server of today and with a server of last year. The live check
runs against the official filesystem server of the MCP project, started
with `npx`: the model calls `filesystem/read_text_file` and gets the real
content of the file, a server that does not come up is reported and skipped
while the other one works, and every tool of a server is refused in an
unattended run, because the harness cannot know what a tool of a third
party does. The interactive TUI still needs a human at a terminal.

### Phase 7 — Plugins and hooks ✅ built
Plugin manifest and discovery, component mounting and namespacing,
enable/disable, the full hook event set.
**Exit:** a plugin contributes a skill, an agent and a working hook.
**Status:** built. The plugins live in `internal/plugins`, the hooks in
`internal/hooks`, and the platform shell they share with the shell tool in
`internal/shell`. The decisions are in §9 and §10. The live check in a
throwaway test project proves five things:

- the model invokes the skill of the plugin by its namespaced name
  (`/plugin/demo/greet`), and the body of the skill reaches it;
- the model calls the agent of the plugin through the `task` tool with the
  name `plugin/demo/checker`, the child runs its own tool and its result
  reaches the parent;
- the hook of the plugin refuses the `read_file` the model asked for, and
  the model reads the refusal as a fact — it reports the refusal and does
  not reach for another tool to get around it;
- the same call in the bypass mode runs, and the user is told that a plugin
  asked for something and that the call ran anyway;
- the standing permission check still holds: a write that the allowlist does
  not permit is refused in an unattended run, and the file is not created.

The interactive TUI still needs a human at a terminal.

### Phase 8 — Web tools, polish, release
`web_search` / `web_fetch`, todo list tool, plan mode, theme, help overlay,
keymap, README, install instructions, release pipeline.
**Exit:** `v0.1.0` tagged, binaries published for all three platforms.
**Status:** built, except the tag. The web tools live in `internal/tools`
(`webfetch.go`, `htmltext.go`, `websearch.go`, `searchbrave.go`), the task
list in `internal/todo` and `internal/tools/todo.go`, the plan in
`internal/tools/plan.go` and `internal/tui/plan.go`, and the table of the
keys in `internal/tui/keymap.go`. The decisions are in §5 and §11. v0.1.0 is
tagged; the hardening pass now strengthens the trust boundary, confinement,
provider/MCP conformance and session recovery.

### Phase 9 - Hardening
Race detector clean, context compaction quality pass, error-message audit,
documentation pass, a second opinion on the permission model.
**Exit:** a fresh clone builds, tests, and runs on all three platforms.
**Status:** the compaction quality pass is built on
`feat/compaction-quality-pass`: a reserve-based ceiling (an explicit
`agent.compaction_threshold` fraction keeps its meaning), growth-aware
preflight estimation with an estimate fallback for usage-less providers, a
token-budgeted verbatim tail, a cache-safe forked summary call with an
iterative structured template and heading validation, budgeted state
restoration from the live registries, reactive overflow recovery with a
shrink ladder and a circuit breaker, `/compact [focus]`, and `/context` in
headless runs. The race-detector, error-message and permission-model items
of this phase remain open.

### Phase 10 - Factories ✅ built
The playbooks of a repeatable job: three libraries, the intent and state
triggers, the ledger with one run per scope, the ordered injection with the
digest and the budget, the stop check with its one reminder, the
`factory_step` / `factory_show` / `factory_brief` tools, the `/factory`
command, the metafactory, the trust gate, the cross-session report and the
host-free `--factory-check`.
**Exit:** a prompt or an edit puts the right playbook in front of the model,
an unproven closing step is reminded and then reported, and
`benett --factory-check` refuses a library with an error.
**Status:** built, with the unit tests of every decision in the section
above. The block, the trigger and the stop check are exercised against a
scripted provider in `internal/agent/factories_test.go`, which is the
highest layer a unit test can reach; the live run against a real model has
not been made in this branch, so the precedence of the block and the
behaviour of the reminder on a real provider are unverified. The interactive
TUI still needs a human at a terminal.

---

