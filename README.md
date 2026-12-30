# benett-harness

A terminal-first AI coding agent harness, written in Go.

`benett` is not a chatbot with a terminal bolted on. It is the machinery an
agentic coding loop needs — providers, tools, permissions, skills, subagents,
plugins, MCP servers, hooks, factory playbooks and resumable sessions —
driven from a full-screen TUI.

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
  `--format json` emits the run as one JSON event per line (NDJSON).
- The built-in tools: `read_file`, `read_files`, `write_file`, `edit_file`,
  `apply_patch`, `ls`, `glob`, `grep`, `shell`, `shell_output`, `shell_stop`,
  `web_fetch`, `todo` and `plan`.
- The permission model: four modes, a three-level allowlist, path confinement
  that resolves symlinks and Windows junctions, and a git-write guard. The
  guard detects direct and common wrapped git invocations and asks the user.
  The permission layer is an application-level decision; the shell tool also
  runs inside an operating-system sandbox (see "OS-level shell sandbox").
- Project instructions: `AGENTS.md` and `CLAUDE.md` are collected from the
  working directory upwards and injected into the system prompt.
- Skills: a `SKILL.md` in `.benett/skills/<name>/` or in
  `~/.benett/skills/<name>/`. The model sees the name and the description of
  every skill; the body is injected when the skill is invoked with `/name`.
  A resumed session keeps the name of the skills that were invoked and says
  that their bodies are gone. The decisions are in `docs/ARCHITECTURE.md` §9.
- Subagents: a markdown file with a frontmatter at `.benett/agents/<name>.md`
  or `~/.benett/agents/<name>.md`. The model runs one with the `task`
  tool; the subagent has its own context window, its own tool set and its
  own result, and only that result reaches the parent. The decisions are in
  `docs/ARCHITECTURE.md` §9.
- MCP: the servers of `.benett/.mcp.json` and of `~/.benett/.mcp.json`
  become the tools of the model. The original name is `server/tool`; the
  model sees a provider-safe alias because Anthropic and OpenAI-compatible
  APIs do not accept a slash in a tool name. The client speaks both eras of
  the protocol, so it works with a server of today and with a server of last
  year. Remote (HTTP) servers can sign in with OAuth (the authorization code
  flow with PKCE and refresh through a loopback callback, with a
  paste-the-code fallback over SSH), managed with `benett mcp add`, `auth`,
  `logout` and `list`, token files under `~/.benett/mcp-auth/` and refresh
  handled by the client. The decisions are in `docs/ARCHITECTURE.md` §8.
- Plugins: a directory with a `plugin.json` in `.benett/plugins/<name>/` or in
  `~/.benett/plugins/<name>/`. Its skills, agents, hooks and MCP servers are
  mounted under the namespace `plugin/<name>`, and the harness installs
  nothing: a plugin is a directory somebody copies in. The decisions are in
  `docs/ARCHITECTURE.md` §9.
- Hooks: commands or MCP tool calls in `.benett/hooks/hooks.json` and
  `~/.benett/hooks/hooks.json`, at sixteen moments of the session — from
  `SessionStart` and `UserPromptSubmit` through tool calls, subagents,
  compaction, permissions, notifications and `SessionEnd`. A hook of the
  user or of the project may refuse where the moment allows it; a hook of
  a plugin never refuses, because a third party does not take the decision
  away from the user. Project hooks are hash-pinned: a project hook runs
  only after its entry is reviewed and approved with `/hooks`. The
  decisions are in `docs/ARCHITECTURE.md` §10.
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
- Side questions: `/btw <question>` in the prompt answers a throwaway
  question from the full context of the session with the session model, in a
  dismissible modal you can copy from. Nothing of the exchange enters the
  main conversation or the transcript, and the model is offered no tools for
  it. The decisions are in `docs/ARCHITECTURE.md` §9.
- Factories: a Markdown playbook for a repeatable job, reached explicitly
  (`/factory <id>`), by intent (a phrase in the prompt) or by state (the
  first edit of a source file, a git command, a failing check). The playbook
  is injected into the system prompt of every call of the turn, and at the
  end of the turn the harness checks whether its closing steps actually
  happened. A run that is not done is reminded once and then reported. The
  decisions are in `docs/ARCHITECTURE.md` §9a.
- Sessions: every session is a JSONL transcript, and `benett --resume <id>`
  continues it. A resumed interactive session shows its previous
  conversation. Transcript writes are redacted on a best-effort basis; a
  credential can still exist in a tool result before it is written, so the
  harness does not claim that a secret can never enter its context. The
  hundred most recent transcripts are kept; the count is a setting
  (`sessions.max_count`). The session library adds `benett sessions`
  (list, search, show, rename, archive, pin, delete) and the `/sessions`
  picker (search, resume, rename, archive, pin, delete); archived and
  pinned sessions are never pruned. A session can be resumed by name. In
  the TUI several live sessions stay open at once as tabs; tabs are
  runtime-only and sessions persist as transcripts exactly as before.
- Compaction: the context is measured when the provider reports usage
  (estimated in between, and taken from the estimate alone when a
  provider reports none), and the oldest messages are summarized when the
  window — minus a reserve for the answer — fills up; old tool results
  are first pruned in memory once the context comes under pressure, and a
  request a provider still rejects for size is compacted and retried
  instead of ending the run. `/compact [focus]` summarizes on demand,
  whether or not the ceiling has been reached, and reports how many
  messages were summarized and how many were kept; the focus is preserved
  above all else. The task, the decisions, the paths, the plan, the
  verification and the failed attempts survive the summary, and the next
  requests carry the task list, files changed, recent files, checks, open
  failures, live subagents and background jobs, mode and git state.

The v0.1.0 release is tagged. This branch is the hardening pass: project
trust, path confinement, bounded tool results, provider/MCP conformance, and
session/UI correctness.

## What it does

| Capability | Detail |
|---|---|
| **Providers** | Anthropic Messages format (Claude, MiniMax M3) and OpenAI-compatible format (OpenRouter, gateways, local runtimes) |
| **Tools** | `read_file`, `read_files`, `write_file`, `edit_file`, `apply_patch`, `ls`, `glob`, `grep`, `shell`, `shell_output`, `shell_stop`, `web_fetch`, `search_tools`, plus every tool an MCP server exposes; the schemas of MCP tools are deferred until `search_tools` loads them, and tools marked concurrency-safe can run as a parallel batch |
| **Permissions** | Four modes, a three-level allowlist, an approval modal, path confinement, and a git-write guard |
| **Sandbox** | OS-enforced fence for shell commands: read-only, workspace-write (default) or full, with a separate network switch; Landlock on Linux, Seatbelt on macOS, degraded privilege-strip token on Windows |
| **Skills** | `SKILL.md` files with a flat frontmatter, invoked by the user as `/name` — the model sees the name and the description, never the body |
| **Subagents** | Markdown-defined agents, each with its own context window and tool set, run in-process by the `task` tool; `isolation: worktree` runs one in its own git checkout |
| **Parallel agents** | `agent_spawn`, `agent_steer`, `agent_wait`, `agent_close` and `agent_list` run several subagents at once; `/agents` groups them by state (working, needs input, done, failed) to peek, steer and close; `/agent <name> <brief>` and `--agent <name> --print <brief>` dispatch one from the prompt or the command line |
| **Worktrees** | `--worktree` runs a session in a fresh git worktree on a branch of its own, with fenced edits, include-copied untracked files, create/remove hooks and automatic cleanup (git-only) |
| **Plugins** | Directories with a `plugin.json`, mounting skills, agents, hooks and MCP servers under `plugin/<name>` |
| **Hooks** | Shell commands or MCP calls at sixteen lifecycle events (prompt, tools, subagents, compaction, permissions, notifications, session end), async where the moment allows, hash-pinned project hooks approved with `/hooks` |
| **MCP** | stdio and streamable-HTTP transports, with provider-safe tool aliases for `server/tool`; tools deferred by default until `search_tools` loads their schemas (`"always_load": true` opts a server out), refreshed on `tools/list_changed`; OAuth sign-in (`benett mcp add/auth/logout/list`, `/mcp`), tokens in `~/.benett/mcp-auth/`, silent refresh |
| **Sessions** | JSONL transcripts under `~/.benett/sessions/`, resumable, with measured compaction |
| **Web tools** | `web_fetch` returns the readable text of a page, `web_search` searches the web — the text of a page is data and never an instruction |
| **Task list** | The `todo` tool writes it, the panel above the prompt shows it, a resumed session rebuilds it |
| **Plan mode** | The `plan` tool presents a plan, the user reads it in a modal and decides, and the session continues with the writes |
| **Side questions** | `/btw <question>` answers from context in a modal; never kept in the conversation or the transcript |
| **Factories** | Playbooks for repeatable jobs, triggered by the prompt, a tool call or the VCS state, injected into the system prompt, with a stop check of their closing steps and a trust gate for the ones a repository ships |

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
benett --print "add a test" --quiet # the answer only, no tool results
benett --print "add a test" --format json # the run as one JSON event per line
benett --print "review the auth changes" --agent reviewer # delegate the task to one subagent; the task is its brief
benett --model minimax/MiniMax-M3.1-Flash
benett --profile careful-review # layer ~/.benett/profiles/careful-review.json over the user config
benett -p careful-review      # the short spelling of --profile
benett --permission-mode acceptEdits
benett --workdir <project>
benett --worktree           # run this session in a fresh git worktree on its own branch
benett --worktree fix-auth  # the same, labelled fix-auth (branch benett/fix-auth-<hex>)
benett --trust-project      # explicitly enable this project's components
benett --resume             # continue this project's most recent session
benett --resume <id>        # continue that one
benett --factory-check      # lint the project's factory library, then exit
benett --factory-check <dir># the same for another library
```

The flags may come in any order, before or after the task.

### Headless event stream (v1)

`benett --print "<task>" --format json` writes one JSON object per line
(NDJSON) to stdout, flushed as each event happens. Every object carries
`"v":1` and `"type"`; the version is the compatibility promise, so a change
that breaks a reader ships as a new version. Text mode stays the default and
its output is unchanged. `--quiet` suppresses only `tool_result` events;
everything else is always emitted. The format is independent of resume and
model flags, and future capabilities such as a fork or file attachments do
not change these events.

| `type` | Fields | When |
|---|---|---|
| `session` | `id` | First event of the stream |
| `step_start` | — | Lazily before the first text or tool call of a step (and before a `step_finish` of an empty step) |
| `text` | `text` | A streamed fragment of assistant text; concatenate the fragments |
| `tool_started` | `id`, `name` | The model began a tool call |
| `tool_completed` | `id`, `name`, `args` | The arguments are complete; `args` is always an object (`{}` when nil). If the arguments cannot be marshalled, `args_error` (a string) replaces `args` and the run continues |
| `tool_result` | `id`, `name`, `output`, `error` (bool) | A tool finished; suppressed by `--quiet` |
| `step_finish` | `usage`, `cost_usd` | The model call finished and reported its usage; `cost_usd` is the estimated cost of the step in USD, or `null` when the model is unpriced or the usage is unmeasured |
| `notice` | `text` | A remark of the session |
| `subagent_started` | `name` | A subagent began to run |
| `subagent_activity` | `name`, `activity` | A subagent reported what it is doing |
| `subagent_finished` | `name`, `usage` | A subagent returned its result |
| `subagent_failed` | `name`, `error` | A subagent failed |
| `error` | `error` | The run failed; this is the terminator of a failed run (exit code 1) |
| `run_finished` | `id` | The last event of a successful run |

`usage` is `{input_tokens, output_tokens, cache_read_tokens,
cache_creation_tokens, unmeasured}`. Each number is the raw count of the
provider: `input_tokens` is the input that was neither read from nor written
to the cache, so the whole size of the input is `input_tokens +
cache_read_tokens + cache_creation_tokens`. `unmeasured: true` means the
provider reported no usage, which is not the same as a measured zero. The
`step_finish` event also carries a top-level `cost_usd` (a number, or `null`
when the model that served the step — including a skill or command model
override — has no known price or the usage is unmeasured); it is additive in
v1 and never inside `usage`, which keeps exactly its five keys.
`subagent_finished` carries no `cost_usd`.

`tool_delta` fragments are not emitted: `tool_completed` carries the
complete arguments. A response that produced no stream event (a command of
the session such as `/factory` or `/btw`, or a provider that does not
stream) emits `step_start` and `text` before the terminator, with no
`step_finish` because no usage closed the step. Nothing follows `error` or
`run_finished`. The output of a tool is emitted verbatim — the same exposure
as text mode; redaction of secrets is a separate concern.

A run that reaches its turn cap wraps up with a final report: the last turn
runs without tools, the response is a normal successful run, and the stream
carries a `notice` event (`turn limit reached (<N> turns): returning the
final status report`) followed by `run_finished` (exit 0). A run that reaches
the cap without any usable report ends with `error` (exit 1).

A session is a JSONL transcript under `~/.benett/sessions/`. The identifier
of a session is in the status bar of the interactive session, and the
non-interactive mode prints it on the standard error output.

### Session library

The library lists, searches, names, archives, pins, deletes and resumes
the sessions of `~/.benett/sessions/`:

```bash
benett sessions                        # list recent sessions, newest first
benett sessions list                   # the same, spelled out
benett sessions list --all             # include archived sessions
benett sessions list --json            # summaries as a JSON array
benett sessions search "flaky test"    # names, titles and the prompts sent
benett sessions show <id-or-name>      # one entry; --json for the object
benett sessions rename <id-or-name> "orders grid refactor"
benett sessions archive <id-or-name>   # hide without deleting
benett sessions unarchive <id-or-name>
benett sessions pin <id-or-name>       # never pruned
benett sessions unpin <id-or-name>
benett sessions delete <id-or-name>    # remove for good
```

Search is a case-insensitive substring over the session name, its title (the
first block of the first user message) and every prompt the user sent. A
target may be a session id or a name; an ambiguous name is refused with the
matching ids. `--all` and `--json` belong to the sessions command only, and
`--print "sessions list"` is still a task for the model, not the subcommand.

In the TUI, `/sessions` (or `/sessions <query>`) opens the picker:

| Key | Action |
|---|---|
| typing / backspace | edit the live filter |
| up / down, pgup / pgdn | move the selection |
| enter | switch to the session's tab when it is open, otherwise open it as a new tab |
| esc | close the picker without quitting |
| ctrl+r | rename the selected session |
| ctrl+a | archive / unarchive |
| ctrl+p | pin / unpin |
| ctrl+d, then y / n | delete after confirmation |

The active tab's session is marked `(current)`, sessions open in a tab are
marked `[tab N]`, pinned rows `[pin]` and archived rows `[archived]` dimmed
(archived sessions stay in the picker so they can be unarchived). Every
mutation is refused while a session is live. Choosing a session that is
already open switches to its tab; choosing one that is not opens it in a
new tab. When a session cannot be opened, the picker stays open and shows
the error in its status line.

`benett --resume <name-or-id>` also accepts a name.

Archived and pinned sessions are exempt from the automatic prune to
`sessions.max_count`: they are never removed and do not take one of the kept
slots, so archiving work cannot cost it its transcript.

### Forking a session

A fork copies a conversation up to a chosen point into a new session and
leaves the original untouched; the two sessions then diverge independently.
The messages, tool calls and results, compactions and token accounting
before the branch point are copied, and the fork starts unnamed, unarchived
and unpinned.

**A fork copies the conversation only. Files on disk are whatever they
currently are — a fork does not roll back file changes.**

```bash
benett sessions fork <id-or-name>          # fork from the end (copy everything)
benett sessions fork <id-or-name> 2        # fork before the 2nd user prompt
benett sessions fork <id-or-name> --json   # {"forked_from":…,"id":…,"at_user_message":…}
benett --fork <id-or-name> [--print …]     # fork from the end and run the new session
benett --fork [--print …]                  # fork the most recent session and run it
```

`sessions fork` prints one line, `forked <source> -> <new-id>`. The optional
number is the 1-based index of the user prompt to branch **before**:
everything before that prompt is copied and the prompt itself is not. A
number past the last prompt is an error naming the count; a missing or
non-numeric number is a usage error. A fork keeps the source's model,
working directory and version in its own `session_start` event, along with
`forked_from` and `forked_at_user_message` (for a fork from the end that is
the source's user-message count plus one).

`--fork` resolves its value like `--resume` (an id, or a session name; bare
means the most recent session for the working directory), always forks from
the end, and then runs the new session in place of a resume. `--fork` and
`--resume` cannot be combined (exit 2). The configuration of the target
project is loaded before any fork is written, so a missing profile or a bad
configuration fails without copying anything.

In the TUI, `/fork` opens a picker over the prompts of the active tab's
session plus an "end of session — copy everything" entry. The selection
starts on the most recent prompt (retrying the last turn is the common
case) and moves with up / down and pgup / pgdn. `enter` creates the fork and
opens it as a new tab through the normal opener; the original session and
the current tab stay untouched. `esc` closes the picker without forking,
and a failure stays in the modal's status line. The footer repeats the
promise: everything before the chosen prompt is copied, and files on disk
are not changed.

### Exporting and importing a session

A session can be saved as a portable document and imported back. Markdown is
the reading format; JSON is the tooling format and the one that round-trips
through `import`.

```bash
benett sessions export <id-or-name>                 # Markdown to stdout
benett sessions export <id-or-name> --json          # JSON to stdout
benett sessions export <id-or-name> --out notes.md  # write the file (mode 0600), print one line
benett sessions export <id-or-name> --no-tools      # conversation only: no tool calls or results
benett sessions import session.json                 # import the JSON export as a new session
```

`export` writes Markdown by default and JSON when `--json` is set. `--out
<file>` writes the document to the file instead of stdout and prints one
line, `wrote <path> (<n> bytes)`. `--no-tools` leaves out the tool calls and
their results and keeps the conversation, compactions and skill invocations.
`--out` and `--no-tools` are accepted only with `sessions export` (exit 2
anywhere else), and `--format` is still for `--print` only: with the sessions
command, `--json` is how you ask for JSON.

**Exports are scrubbed for known credential patterns.** That is best-effort:
the credential shapes the harness knows are replaced with `[REDACTED]` again
as the session leaves the machine, and it is not a guarantee that nothing
secret remains — read an export before you share it. Transcripts hold the
conversation text only, with no reasoning/thinking blocks, so the export
choice is whether tool calls are included, not reasoning. The exported header
records the session's working directory as it was on this machine; that is a
local path, so check what you are sharing.

`import <file>` reads a JSON export, checks its format tag and version
(version 1; any other version is refused with an error naming it, and a
document over 64 MiB is refused too), and writes it as a new session. When
the workdir recorded in the export exists on this machine the new session
uses it; otherwise it falls back to the directory the import ran in. The
source's name is kept, every event is redacted again on the way in, and the
command prints one line, `imported <file> -> <new-id>`. JSON round-trips the
conversation; Markdown is one-way (a reading format, not imported), so a
handover does not lose the thread through the JSON.

In the TUI, `/export` opens a dialog for the active tab's session:

| Key | Action |
|---|---|
| m | Markdown (reading format, default) |
| j | JSON (tooling format) |
| t | include or leave out tool calls and results |
| c | send to the clipboard (default) |
| f | write to a file: type a path, backspace edits, enter writes it relative to the workdir, esc goes back |
| enter | export (copies to the clipboard in clipboard mode) |
| esc | close the dialog |

The result (`copied to clipboard`, `wrote <path> (<n> bytes)`) or the error
is shown in the dialog, and the footer carries the honest wording: scrubbed
for known credential patterns (best-effort redaction). `/export` is refused
while a request is running, the same as `/fork` and `/sessions`, and a
session without a store gets a note in the conversation.

### Rewind, undo and redo

Before an edit tool changes a file, the harness snapshots what it is about
to overwrite. Typing `/undo` rolls back the last turn — the conversation
and the files — and puts the undone prompt back in the input box ready to
edit and resend; `/redo` brings the turn back. `/rewind` picks any earlier
prompt and rolls back to before it, touching both the conversation and the
files, the code only, or the conversation only.

```bash
benett sessions undo <id-or-name>                 # undo the last live turn
benett sessions redo <id-or-name>                 # bring the last undo back
benett sessions rewind <id-or-name> <at>          # rewind to before prompt <at> (1-based)
benett sessions rewind <id-or-name> <at> --code-only           # files only
benett sessions rewind <id-or-name> <at> --conversation-only   # conversation only
```

The offline verbs need a session that is not open in another process: the
live lock is respected, and a live session is refused loudly. `--code-only`
and `--conversation-only` are accepted only with `sessions rewind` (exit 2
anywhere else). `undo` prints `undid <id> to before prompt <n>`, `redo`
prints `redid <id>`, and `rewind` prints `rewound <id> to before prompt
<n>`. In the interactive session, `/undo` and `/redo` are exact commands;
`/rewind` opens a picker over the live prompts of the active tab where
`enter` rewinds both, `c` the code only, `v` the conversation only, up/down
and pgup/pgdn move, and `esc` closes. All three are refused with a note
while a request is running. In `--print` mode there is no rewind command:
use `benett sessions undo <id>` and then `benett --resume <id> --print ...`.

Snapshots are content-addressed blobs stored under `~/.benett/snapshots`,
one checkpoint file per turn and one redo checkpoint per rollback; the
checkpoint is rewritten on every snapshot call, so a crash mid-turn keeps
an honest partial checkpoint. Only the newest 100 checkpoints per session
are kept, and blobs no checkpoint refers to are collected. A rewind is an
append-only event in the transcript, and every projection of the session —
the resumed messages, the token accounting, the library summary, the search,
the fork points, the fork and the export — is folded over the live events.

**Only files benett's own edit tools (`write_file`, `edit_file`,
`apply_patch`) changed are snapshotted. A file changed by a shell command is
not restored.** Two more limits matter: undoing overwrites manual edits made
to a snapshotted file since the turn, and a snapshot follows the content of
a symlink rather than the link itself (the restore writes a regular file in
its place). A file larger than 8 MiB, or outside the session's working
directory, is not snapshotted; the restore reports it as skipped rather
than pretending it went back.

### Diff review

Type `/diff` to review what changed before committing. The viewer is
full-screen and read-only, and it is allowed while a request is running: a
diff is a snapshot of the working tree, and watching what the agent already
wrote is exactly when a review helps.

| Scope | What it compares |
|---|---|
| `uncommitted` (default) | the working tree against `HEAD`: staged and unstaged tracked changes, plus untracked files |
| `committed` | `base..HEAD`: the commits of the branch only, no working tree changes and no untracked files |
| `base` | the working tree against the merge-base of `HEAD` and the base branch: committed plus uncommitted tracked changes, without untracked files |
| `all` | the `base` scope plus the untracked files — it differs from `base` only by the untracked section |
| `last-turn` | what the last turn changed through benett's own edit tools, from the session's latest checkpoint |

The base branch resolves in this order: the upstream of the current branch,
then `origin/HEAD`, then the local `main`, then `master`; when none exists
the viewer names what it tried.

In the viewer `s` cycles the scopes (`1`..`5` pick one directly), `[` and `]`
move between files, `up`/`down` and `pgup`/`pgdn` scroll, `n`/`N` jump to the
next and previous hunk, `v` toggles split and unified view, `r` (or space)
marks the current file reviewed, and `esc` closes. Reviewed files are dimmed,
counted in the header, and skipped by the file navigation while any file is
still unreviewed. The split view pairs the lines of a change block in order —
git does not record which line became which, so the pairing is approximate.

The same view is on the command line, as unified text:

```bash
benett diff                              # uncommitted changes (the default)
benett diff --scope committed            # base..HEAD
benett diff --scope base                 # merge-base..working tree, tracked
benett diff --scope all                  # base plus untracked files
benett diff --scope last-turn            # the latest edit-tool checkpoint
```

`--scope` is accepted only with the `diff` command (exit 2 anywhere else),
an unknown scope exits 2, and a directory that is not a git repository is an
error for the CLI (exit 1). `benett --print "diff"` is a task for the model,
not the subcommand. `last-turn` on the command line reads the most recent
session for the working directory; with no session it prints the
no-checkpoint marker.

**Truncation is explicit.** A file stops at 400 diff lines, a view holds at
most 200 files and 512 KiB of parsed lines, and an untracked file larger than
256 KiB is named as a placeholder instead of being read. Every cap leaves a
marker: `… truncated (N more lines not shown)` on the file, a
`view truncated` note in the footer, `Binary files differ: <path>` for a
binary file. A cut-off diff never reads as the whole change.

**The last-turn limit is the rewind limit:** only files `write_file`,
`edit_file` and `apply_patch` changed are snapshotted. A file edited by a
shell command is invisible to `last-turn`, and the footer says so. An entry
that was skipped at snapshot time (larger than 8 MiB) is shown with a note,
not guessed at.

### Auto-memory

The agent keeps a small, human-readable notebook per project and loads a
bounded index of it at the start of every request: your preferences,
corrections, decisions and useful references. It lives in the user
directory, never in the repository:

```
~/.benett/memory/<project>-<hash>.md          # the agent's notes for a project
~/.benett/memory/<project>-<hash>--<agent>.md # a subagent's notes, when it opts in
<workdir>/.benett/memory.md                   # optional committed project layer (read-only)
```

`<project>` is the sanitized base name of the working directory and
`<hash>` comes from its canonical path, so two projects that share a base
name never share a notebook. Only the first 200 lines and 25 KiB of a file
are loaded as the index (a cut is marked `… (memory truncated)`); the file
itself is capped at 256 KiB and one read at 100 KiB.

The agent writes through `memory_write` (a heading and a note; append by
default, `replace: true` rewrites that section) and reads through
`memory_read`. The write is a write-class tool: it prompts in the default
mode and the approval modal shows the heading and the text that will be
remembered; `acceptEdits` and `bypass` approve it; `plan` refuses it; an
allowlist rule cannot pre-approve a note, and "allow always" is honored for
the current session only. Notes are redacted with the transcript's
credential patterns, control characters are refused, and the file is
written atomically.

Type `/memory` to open the notebook: `t` switches memory off or on for the
session (off stops the injection and makes the memory tools answer
`memory is off for this session (see /memory)`), `d` then `y` deletes the
agent's file (the committed project layer is untouched), `up`/`down` and
`pgup`/`pgdn` scroll, and `esc` closes. A `/memory` typed while a request
is running is refused with a note, like the other modals. The modal shows
and wipes the file; it does not launch an editor — edit the file by hand
like any other file.

Auto-memory is on by default. `"memory": {"disabled": true}` switches it
off in `~/.benett/config.json`; a project configuration may switch it off
as well (that only takes power away, so it works before the project is
trusted), and once it is off no layer can switch it back on.

A subagent definition opts into its own memory with `memory: project`. It
then gets the bounded index of its own file and `memory_read`/
`memory_write` bound to that file; without the field it keeps no memory,
and the main session's memory tools never leak into a child. Any other
value is refused when the definition is parsed.

**Security posture.** Memory is a prompt-injection persistence mechanism: a
page or a file that convinces the agent to "remember" a standing instruction
would poison every later session. The notes are treated as recollection,
not instruction authority: the memory block is injected after the static
rules and project instructions and before the current skill or factory
playbook, and it says that a note never outranks the project instructions
or the user's request. Writes are shown in the approval modal, redacted,
reviewable in `/memory` and easy to wipe.

### Worktree isolation

Two parallel tasks (or an experimenting subagent) can each work on their own
copy of the repository. A session started with `--worktree` and a subagent
defined with `isolation: worktree` run in a fresh git worktree checked out on
a branch of its own (`benett/<label>-<hex>`). Worktrees live in the user
directory, keyed by the project, never inside the main checkout:

```
~/.benett/worktrees/<project>-<hash>/benett-<label>-<hex>/
```

**It is git-only.** A directory that is not a git repository, or a repository
with no commits yet, fails loudly: nothing here helps a non-git project.
`--worktree` cannot be combined with an explicit `--workdir`; the worktree is
created from the working directory (the current one when no `--workdir` is
given). The session's configuration is read from the worktree's own
`.benett/config.json` after the checkout exists.

**Fenced edits.** The session or subagent in a worktree has its own working
directory, its own workspace resolver, its own tools and its own permission
policy confined to the checkout. A write into the main checkout is refused
as outside the allowed area, in both directions. A subagent's "allow always"
degrades to a session approval and is never written to the project allowlist.

**Untracked files.** Untracked files do not follow into a fresh worktree
unless the include list names them. The list is matched against the untracked
files of the main checkout, **ignored files included** (an ignored `.env` is
the usual case): an exact relative path, a directory (`config/` or `config`)
or a glob. Only matching files are copied, up to 64 MiB in total; symlinks
are skipped.

**Lifecycle hooks.** Commands in `worktrees.hooks.create` run after the
checkout exists (a failure aborts the creation and removes the worktree and
its branch); commands in `worktrees.hooks.remove` run before a clean worktree
is removed (a failure is reported as a warning and the removal proceeds).
Both run in the platform shell with the repository root as the working
directory and `BENNETT_WORKTREE_DIR`, `BENNETT_WORKTREE_BRANCH` and
`BENNETT_WORKTREE_ROOT` in the environment.

```json
{
  "worktrees": {
    "include": [".env", "config/"],
    "hooks": {
      "create": ["npm ci"],
      "remove": ["scripts/cleanup"]
    }
  }
}
```

The project configuration may not supply the include list or the hooks until
the project is trusted; both are reported and ignored while untrusted.

**Cleanup.** When the work merges or is abandoned the worktree does not
accumulate:

- a **dirty** worktree is kept: remove hooks do not run and the report names
  the directory (`worktree kept at <dir> (uncommitted changes) on branch <branch>`);
- a **clean** worktree is removed; a branch with commits ahead of its base
  is kept (`branch <branch> kept (N commits)`), and a branch with no commits
  is deleted (`worktree <dir> removed; branch <branch> deleted (no commits)`).

For a session the report is printed on stderr after the session ends (after
the TUI exits, in interactive mode). For a subagent the report is appended
to its result as a `[worktree: ...]` line, and a cleanup failure as
`[worktree cleanup failed: ...]`; the spawn still succeeds because the work
of the child is safe on disk.

**Subagent format.** A definition opts in with `isolation: worktree`; any
other value is refused when the file is parsed. Without the field the
subagent shares the working tree of its parent. The child's edits in a
worktree are **not** rewind-snapshotted: the checkpointer of the session is
confined to the working directory of the parent, and the worktree lives
outside it. Use the kept branch and the git diff to review or merge the work.

### Parallel agents and the dashboard

A subagent can run in the background while the main thread keeps working.
Several can run at once, and each is a thread the model (or you) can steer,
wait on or close, not a fire-and-forget call.

| Tool | Arguments | What it does |
|---|---|---|
| `agent_spawn` | `agent`, `brief` | Start a subagent in the background and return its handle at once (`spawned agent-1 (reviewer)`) |
| `agent_steer` | `handle`, `message` | Queue an instruction; it reaches the child as a user message before its next model call |
| `agent_wait` | `handle` | Block until the agent finishes and return its result (the same text `task` returns) |
| `agent_close` | `handle` | Cancel a running agent, or discard a finished handle and its result |
| `agent_list` | — | One line per agent: handle, agent, state and the first line of the brief |

The `task` tool is unchanged and still runs one subagent to completion.
**The depth limit is still one:** a subagent never receives the background
agent tools (nor the real `task` tool), so a child cannot spawn another child
in the background. The background tools are always registered on the main
session, even without any subagent definitions: `agent_list` reports an empty
list and `agent_spawn` refuses an unknown name with the names that exist.

**The dashboard.** Type `/agents` to open the agent view of the active tab.
Agents are grouped in order — **Working**, **Needs input**, **Done**,
**Failed** — and empty groups are omitted. `up`/`down` (and `pgup`/`pgdn`)
move across the agent rows; group headers are not selectable. `enter` opens a
peek view of the selected agent: its last 15 activity lines, its result when
done or its error when failed, and a steer line at the bottom where printable
keys and backspace edit the message and `enter` sends it (the status line
says `steer sent` or names the failure; the peek stays open). `x` closes the
selected agent — cancel if it is still running, discard if it is finished; in
the peek view `x` closes the agent while the steer line is empty and is a
letter of the message once you have started typing. `esc` walks back from
the peek to the list and from the list to the session. The dashboard is
allowed while a request is running and refreshes itself every second while
it is open; the tick stops when the modal closes. A child waiting on an
approval prompt shows as **needs-input** until you answer it, and the
approval itself goes through the same modal as any other prompt.

**From the prompt.** `/agent <name> <brief>` spawns a background agent without
a turn of the main model and notes `spawned <handle> (<agent>) — /agents to
watch`; a missing name or brief shows the usage, and a request in flight
refuses the spawn with a note like the other session-changing commands.

**From the command line.** `benett --print "<brief>" --agent <name>` runs
that subagent on the task as its brief and prints its result like a print
answer (text or `--format json`, where the usual `subagent_*` events are
emitted before the final `text`). `--agent` requires `--print` (exit 2
without it), and an unknown agent fails before any model call with the list
of agents of the session (exit 1). The delegation is one-shot: the brief is
recorded as a user message of the session, so `--resume` continues a session
whose transcript shows what was delegated, but nothing of the child's own
conversation enters that transcript.

**Watch the spend and the prompts.** Parallel agents multiply both: every
child is a full conversation with its own context window, and its tokens are
added to the spend of the session once it finishes. Each child's own tool
calls are decided on its own and prompt the user exactly like the main
thread, so N children can raise several approval requests at once; the
dashboard's **Needs input** group is how you see which one is waiting.
Background agents are canceled when the session closes.

### Scheduled and looped tasks

A prompt can re-enter the session on its own: repeat on a fixed interval,
run on a cron expression, fire once as a reminder, or repeat self-paced
until the model decides the work it watches is done. Schedules are listed,
counted in the status bar and cancellable at any time.

**In scope: in-session scheduling.** Loops fire only while benett is open.
Cloud or external triggers — an API call or a GitHub event starting a task
while your laptop is closed — are a **separate product decision** and are
out of scope for this feature; nothing here does that.

**From the prompt.**

```
/loop 5m check whether the pipeline finished
/loop check the deployment          self-paced: repeats every 10s until done
/loop cron:*/5 ping the service     one-token expression; loop_create takes the full five fields
/loop once 2026-12-21T15:04:05Z stretch
/loop list                          opens the /loops modal
/loop stop 3                        cancels loop 3
/loops                              list the loops, inspect next run/runs/expiry, [d] deletes one
```

The first token of `/loop` is a Go duration of at least `5s` (an interval
loop); `once <RFC3339>` is a one-shot reminder; `cron:<expr>` is a cron
schedule whose expression must be a single token without spaces in this
form; anything else is the prompt of a self-paced loop. The `/loops` modal
shows each loop's id, kind, next run relative to now (`in 4m` / `overdue`),
runs against its cap, expiry and the first line of its prompt; `up`/`down`
select, `d` deletes and `esc` closes. The modal refreshes when it opens and
after a delete. While at least one loop exists the status bar carries
`loops <n>`.

**Tools.** The model manages the same list with four tools. They are
self-approved because they only change the session's schedule; every
scheduled run itself goes through the normal permission checks and
approver, so an unattended scheduled prompt can never approve a write on
its own (an unanswered prompt is a refusal). A subagent never receives
these tools: the schedule belongs to the session, and they are filtered out
of a child's registry like the agent tools.

| Tool | Arguments | What it does |
|---|---|---|
| `loop_create` | `kind`, `prompt`, `interval?`, `cron?`, `at?`, `max_runs?`, `expires_in?` | Schedule a loop; answers `created loop <id> (<kind>, next <RFC3339>)` |
| `loop_list` | — | One line per loop: `<id> <kind> next=<RFC3339> runs=<n>/<max> <first line of prompt>` or `no scheduled loops` |
| `loop_delete` | `id` | Cancel a loop; answers `deleted <id>` |
| `loop_mark_done` | `id` | End a loop because its work is finished; answers `loop <id> marked done` |

`kind` is `interval` (needs `interval`, a Go duration of at least 5s),
`cron` (needs `cron`, five fields: minute hour day-of-month month
day-of-week; `*`, `*/n`, `a`, `a-b`, `a-b/n`, comma lists; day-of-month and
day-of-week follow the standard OR rule when both are restricted; 0-6 with
0 Sunday and 7 also Sunday; no names or macros), `once` (needs `at`, RFC3339
in the future) or `selfpaced` (repeats every 10s from the end of the last
run until `loop_mark_done` deletes it).

**Hard caps — a loop is a token-burning machine with your credentials
attached.**

- `interval` at least `5s`; a self-paced loop waits at least `10s` between
  runs.
- `max_runs` defaults to `100` and is at most `1000`; reaching it deletes
  the loop and reports `loop <id> finished after N runs`. A one-shot
  reminder has a cap of 1 and is deleted after it fires.
- Every loop expires: `expires_in` defaults to and is capped at `30 days`
  (720h); an expired loop is dropped with a notice on the next tick.
  A one-shot reminder must fall within that window.
- At most 100 loops per session; creating another is an error.
- **Busy skip.** Only one turn runs on a session at a time. When a loop
  falls due while the loop is busy (a user turn or another loop), the fire
  is **skipped, not queued**: its next slot is computed and the session
  notes `scheduled <id> skipped: session busy` once per skip streak. A
  skipped one-shot reminder is dropped. Missed slots never pile up into a
  burst or a bill.
- A scheduled turn and a user turn never interleave: the loop holds one
  busy flag for the whole turn, and whoever loses the race gets a `loop
  busy` error (the user sees it as a failed run note; the scheduler treats
  it as a skip).

**Persistence and resume.** Jobs are saved by the scheduler, per session, in
`~/.benett/schedules/<session-id>.json` (user directory, mode 0600 where
the OS has POSIX permissions), written atomically on every create, delete
and completed run. A resumed session loads its loops when it starts:
expired loops are dropped with a count, one-shot reminders whose time
passed while the session was closed are dropped (firing a stale reminder on
resume is wrong), and interval/cron loops continue with their next run
computed from now and their stride anchored, so no missed slots fire in a
burst. Loop ids continue after the loaded ones. `Session.Close` stops the
scheduler and waits for a scheduled run in flight. Loops do not fire while
benett is closed.

**Scheduled turns** are ordinary turns: the prompt reaches the loop prefixed
`[scheduled <id>] `, appears in the transcript as a `user_message`, may
call tools under the same permission rules (in `plan` mode a scheduled turn
cannot write either), and its spend counts toward the session. A scheduled
run is recorded whether it succeeds or fails; a failed run counts toward
`max_runs` so an always-failing loop still reaches its cap.

**Watch the spend.** Each firing is a full model turn with the tools of the
session. Five-minute loops over a long session add up; the caps and the
`/loops` view exist so the bill is never a surprise.

### Permission rules

Besides the four modes and the three-level allowlist, a session can carry an
ordered list of allow / ask / deny rules, read firewall-style: the last
matching rule wins. A rule is one line of the DSL:

```
<effect> <toolPattern> [<scopePattern>]
```

`effect` is `allow`, `ask` or `deny` (lowercase). `toolPattern` is a glob
over tool names: `*` alone matches every tool, and a pattern with `/` is
matched segment by segment, so `server/*` covers the tools of one MCP
server. The optional `scopePattern` sits in parentheses and is matched
against the targets of the call: the path for the file tools (in the
spelling the model used and in its resolved absolute form), the segment of
a shell command, the origin for a fetch. A path glob splits on `/`: `**`
matches zero or more segments, `*`, `?` and character classes stay inside
one segment. A rule without a scope pattern matches every call of its tool.
Command scope patterns are plain wildcards (`*` matches any character,
including `/`).

```
deny write_file                                # never write, whatever the mode
ask shell(git *)                               # ask before git commands
deny write_file(external:**)                   # no writes outside the project
deny apply_patch(Program Files (x86)/**)       # spaces and parentheses are fine
allow shell(go test *)                         # let the test suite run
deny memory_write                              # no note without the user
```

A target outside the working directory (or the approved extra directories)
has a second candidate with the prefix `external:`, so `external:**`
matches every such target and an ordinary path pattern still matches its
path.

Global rules live in the configuration:

```json
{
  "permissions": {
    "rules": [
      "deny write_file(external:**)",
      "ask shell(git *)",
      "allow shell(go test *)"
    ]
  }
}
```

A higher configuration layer that sets `rules` replaces the list below it.
The list is parsed and validated when the configuration is loaded: a
malformed rule fails the load loudly. The rules of an untrusted project are
ignored with a warning until the project is trusted, like its other
privileged settings. An entry of the list may carry several rules separated
by `;`.

A subagent definition amends the global policy with its own list. Because
the frontmatter parser is flat, the list is one string in the same DSL:

```markdown
---
name: researcher
description: Reads and searches; never writes
tools: [read_file, read_files, grep, glob, ls]
permissions: "deny write_file; deny edit_file; deny apply_patch; ask shell(git *); allow shell(ls *)"
---

You research the repository and report what you find.
```

The per-agent rules are appended after the global rules: a matching
per-agent rule decides, and the global rules decide when the agent has no
opinion. The rule parsing happens when the subagent is spawned, so a
malformed rule surfaces as an error of the `task` call. The `tools` and
`disallowed-tools` lists still apply first as tool availability — a tool
that is not in the registry of the child cannot be called at all — and the
ordered rules decide what the child may do with the tools it holds.

The order in which a call is decided:

1. allowlist deny rules;
2. an unresolved write target;
3. a write under a protected version-control directory (`.git`, `.hg` or
   `.svn`) - denied in every mode, including `bypass`, and no rule, session
   approval or allowlist entry can pre-approve it;
4. a sensitive read the user has not allowed;
5. a write outside the allowed area;
6. plan mode - read-only, whatever the rules say;
7. the git write guard - always prompts, even in bypass mode, and no rule can
   pre-approve it;
8. a refusal of the session;
9. the ordered rules of the active agent (last match wins; in bypass mode ask
   rules are skipped);
10. an approval of the session;
11. the global ordered rules of the configuration (last match wins; ask rules
    are skipped in bypass mode);
12. allowlist allow rules;
13. the shell substitution guard - prompts in the modes that ask, and bypass
    mode auto-approves it;
14. the mode default.

A per-agent deny therefore beats bypass mode, a session approval and an
allowlist allow; in the modes that ask an ask still asks when the session
already approved the same call. In bypass mode the ask rules of both lists
are skipped, so they neither prompt nor decide, while an ordered deny and an
allowlist deny still deny. Plan mode, the git guard, a session refusal, a
sensitive read, a protected path and a write outside the allowed area all
stand above any rule; the shell substitution guard stands above every rule in
the modes that ask and does not prompt in bypass mode. An ordered allow, like
an allowlist allow, never approves a write outside the allowed area or a
memory write.

A model write target under `.git`, `.hg` or `.svn` is refused in every mode
and cannot be pre-approved; the path is checked relative to the project root
in its canonical and lexical spellings, so a symlink or junction named
`.git` is refused too, while `.gitignore` and `.github` are ordinary paths.
A mixed `apply_patch` that touches a protected path is refused as a whole.
The check covers the file tools only: a shell redirection such as
`echo x > .git/config` is not covered and is a shell permission decision.

A shell command is checked segment by segment on `&&`, `||`, `;`, `|`, `&`
and newline outside quotes. On a POSIX shell unquoted, unescaped redirection
operators (`&>`, `>&`, `>|`, `>>|`, `&>>`, `&>|`) are not separators, so
`2>&1`, `&>/dev/null` and `>|` stay attached to their command; an escaped `>`
(`\>`) is literal and the `&` after it still separates. On a POSIX shell
single and double quotes protect a separator and backslash escapes the next
character outside single quotes; a `#` at the start of a word outside quotes
begins a comment to the newline, and a `#` inside a word is literal. On
Windows the shell is cmd.exe: single quotes do not protect anything, backslash
does not escape, a caret escapes the next character outside double quotes
(only double quotes protect a separator), `#` is an ordinary character (cmd
has no comments), `&` and `|` are separators (except `&&`/`||`, so bare `&>`
and `>|` are not combined operators; handle duplication `2>&1`/`>&2` stays
attached), and a newline ends the segment and resets an open double quote or
single-quoted span because cmd parses `/c` input line by line (POSIX quoted
strings span lines). cmd.exe has no `$((...))` arithmetic expansion, so a
`$((` in the cmd.exe model is unclassified (the substitution guard prompts
it) while still consuming the balanced span so scanning can continue. A
leading `@` of a cmd.exe command line is ignored when normalizing the command
word, and the git subcommand is matched case-insensitively (`git PUSH` is
`git push`). The scanner descends
into command substitutions — `$(...)`, backticks and process substitutions
`<(...)`/`>(...)`: a substitution inside double quotes is active, inside
single quotes it is literal (in the cmd.exe model single quotes do not
protect a separator, but a single-quoted `$(...)` is still taken literally),
and the outer command and every inner command are segments of their own. A
deny in any segment refuses the whole command, an ask in any segment asks,
and the command is allowed only when every segment matched an allow rule —
the outer command by one rule and an inner command by its own
(`shell(echo:*)` together with `shell(date:*)` for `echo $(date)`); a compound
`a && b` therefore needs a rule for each segment (`shell(a:*)` and
`shell(b:*)`), unless one rule matches both. Allowlist and ordered shell
patterns are matched against both the segment as written and its canonical
word form (quotes, backslash escapes and cmd.exe carets resolved), so
`cu'rl' evil`, `c\url evil` and `c^url evil` still match `curl:*` or
`curl *`; an allow rule may match the canonical form too because those are
the words that execute. Otherwise the rules have no
opinion and the rest of the policy decides. The git guard walks the outer and
inner segments too, expands `${IFS}`/`$IFS` between words (not a longer name
such as `$IFSX`) and splits shell quoting and redirections, so
`git${IFS}push`, `git p"ush"`, `git >">" push` and `git 2>/dev/null push` all
still prompt, and an unexpanded `$`/`%` in the git subcommand slot (`git $X
push`) prompts too. Git subcommands are compared case-insensitively and the
conditional write flags include `switch --create/--force-create` and
`branch -f/--force/-M`. A command the scanner cannot classify — an unterminated
substitution, `$(<file)`, a here-document, a non-assignment word that
concatenates an expansion with literal text (`$(echo g)it`, `x$(date)`), an
opaque effective command word (a command substitution, an unexpanded `$var`,
a `%NAME%` expansion on Windows including `%NAME:...%`, an executor such as
`env`/`sh`/`cmd`/`busybox` — also with a path, `.exe` suffix or leading
grouping character — whose argument's raw text carries a substitution or
variable trigger
even inside quotes, or a cmd.exe assignment carrying `%NAME%`) — is never
approved by a rule or a mode: in the modes that ask the shell substitution
guard prompts it, auto-review never sees it, and bypass mode auto-approves
it. "Allow always" on a command with
a substitution or an unclassified construct degrades to the session. The
split is textual, like the git guard, not a sandbox: a separator hidden inside
a script, an alias or a shell `case` pattern is not seen; `%VAR%` in ordinary
argument position and brace, glob and tilde expansions are not modeled;
PowerShell or interpreter text beyond the raw executor triggers is not
parsed; and an arithmetic expression nested past the recursion limit prompts.

The `why` of a decision travels with it. `Policy.DecideWithReason` returns
the deciding reason (`rule "deny write_file"`, `agent rule "ask shell(git *)"`,
`git guard`, `mode default`, ...), a refusal to the model names the reason
in parentheses, and the approval modal shows the deciding rule above its
keys. `/permissions` opens a read-only modal with the current mode, the
global rules numbered in order, the allow/deny entry counts of the
allowlists and the auto-review section; it is allowed while a request is
running.

### Auto-review ("approve for me")

Auto-review routes the routine mode-default permission prompts to a
reviewer agent instead of interrupting you. The reviewer applies a written
security policy and answers `allow`, `deny` or `ask`; it is opt-in and off
by default:

```json
{
  "permissions": {
    "auto_review": {
      "enabled": true,
      "reviewer_model": "minimax/MiniMax-M3.1-Flash",
      "categories": {
        "shell": "review",
        "write": "ask",
        "mcp": "allow",
        "web": "review",
        "external": "ask",
        "other": "review"
      }
    }
  }
}
```

Each category has one policy: `allow` (approve without asking), `deny`
(refuse), `ask` (leave it to the human) or `review` (send it to the
reviewer). Categories group the tools by what a review cares about:

| Category | Tools | Default |
|---|---|---|
| `shell` | `shell`, `shell_output`, `shell_stop` (git writes excepted) | `review` |
| `write` | `write_file`, `edit_file`, `apply_patch`, `memory_write` inside the project | `review` |
| `external` | a write whose lexical target is outside the working directory | `review` |
| `mcp` | every tool of an MCP server (`server/tool`) | `review` |
| `web` | `web_fetch`, `web_search` | `review` |
| `other` | any tool not covered above | `review` |

An unknown category or policy fails the configuration load loudly. The
reviewer model may be another model of the session's provider; empty means
the session model. `reviewer_model` is resolved like a skill's model
override: another provider is refused, and the failure escalates the call
to you. Each reviewer call is a direct completion with no tools, so it
spends tokens like a side question; `/permissions` shows the effective
policy and the status bar carries an `auto-review` segment while it is on.

**Fail-closed.** Auto-review only ever replaces a mode-default prompt. A
category left unset defaults to `review`; the reviewer is told to answer
`ask` when unsure; an `ask` verdict, a reviewer error or timeout, and a
malformed or non-JSON answer all fall through to the human approval modal.
An allow whose audit event cannot be written is not taken; it escalates to
the human too. A denial whose audit event cannot be written still stands,
because refusing is the safe direction.

**What auto-review never touches.** Git write operations always prompt a
human (the `git guard` prompt is not a mode-default prompt, so auto-review
never approves or refuses one), and so does a shell command the scanner
cannot classify in the modes that ask (the `shell substitution guard`;
bypass mode auto-approves it). An `ask` ordered rule, a
session refusal, a pending plugin ask, plan mode and bypass mode are not
replaced either: only the mode default is. The auto-review subsystem lives in
the agent loop, on top of the permission layer, and does not change the
`Decision`-order of the policy.

**Audit.** Every auto-review decision appends a `permission_review` event
to the transcript: the tool, the category, the outcome (`allowed`,
`denied` or `escalated`) and the reason (the category policy or the
reviewer's one-sentence reason). The event is redacted like the rest of
the transcript, survives a rewind, is kept by the export, and is ignored
by resume and the session summary counts. A call whose category policy is
`ask` is not audited there: the human decided it normally.

**The last word is yours.** When auto-review denies a call, `/approve-last`
approves that call for the session and clears the denial, so asking benett
to retry it runs without a second question:

```
/approve-last
# approved shell for this session (auto-review denial overridden) — ask benett to retry it
```

The project `auto_review` block is ignored with a warning while the project
is not trusted, like the project rules: approving calls without the user is
power-expanding, so a repository may not switch it on.

### OS-level shell sandbox

The permission layer decides whether the model may run a shell command. The
sandbox is a second fence inside it: a command that was approved still runs
inside limits the operating system enforces, so a bad command cannot write
outside its workspace or reach the network.

Three levels, selected in the configuration or with `--sandbox`:

| Level | Writable | Network | Notes |
|---|---|---|---|
| `read-only` | only the temp directory | off unless `sandbox.network` is true | the model may look, not touch the workspace |
| `workspace-write` | the working directory, `sandbox.writable`, the temp directory and `GOCACHE` | off unless `sandbox.network` is true | the default |
| `full` | everywhere | everywhere | explicit escape hatch; the command is not wrapped at all |

`--sandbox` takes `readonly` (or `read-only`), `workspace-write` or `full`
and overrides the configuration. The configuration section is:

```json
{
  "sandbox": {
    "level": "workspace-write",
    "network": false,
    "writable": ["../shared-libs"]
  }
}
```

A relative `writable` path is resolved against the working directory. `full`
is never the default: with nothing configured the session runs at
`workspace-write` with the network off. Named configuration profiles can
bundle a `sandbox` section like any other setting — a dedicated profile can be
the "what is writable and whether the network is on" preset. The `sandbox`
section of a project configuration is ignored with a warning until the project
is trusted, because a level, a network switch or a writable directory from a
repository could only widen the fence or break it.

What the fence covers, per platform:

| Platform | Mechanism | Filesystem | Network | Status |
|---|---|---|---|---|
| Linux | Landlock ruleset, applied by a hidden launcher subcommand that re-executes the shell tool's binary and then replaces itself with the command | Landlock (ABI 1+) | Landlock TCP bind/connect rules (ABI 4+; Linux 6.7+) | enforced; needed capabilities are ABI 1+, and network-off needs ABI 4+ |
| macOS | `sandbox-exec -p <profile>` with a Seatbelt profile | Seatbelt `file-write*` subpaths | Seatbelt `network*` | enforced; needs `sandbox-exec` |
| Windows | restricted token (`CreateRestrictedToken` with `DISABLE_MAX_PRIVILEGE`) | **not fenced in v1** | **not fenced in v1** | **degraded** — privileges are stripped only; the level is still recorded and reported |

A level below `full` that the machine cannot enforce fails the session build
with an explicit error instead of silently running the command unsandboxed.
On Linux the network switch uses Landlock's TCP rules, which do not cover UDP
sockets or raw sockets. Reads stay unrestricted on every platform: the fence
is about writes and the network. The temp directory is always writable, even
at `read-only`; that is the one deliberate hole, so test tooling keeps
working. Only the `GOCACHE` environment variable is added to the writable set
when it is set — the harness does not run `go env` at startup.

Hooks, MCP servers and the user's status-line and notification commands are
**not** inside the sandbox. They are the user's own scripts and run as the
previous shell did; only the `shell` tool of the model (foreground and
background jobs) is fenced.

The status bar shows `sandbox:<level>` while the fence is on (and
`sandbox:<level> (degraded)` on Windows), `/permissions` shows the level and
how the platform enforces it, and `benett doctor` reports a `sandbox` line,
for example `sandbox: workspace-write (landlock abi 4)`,
`sandbox: workspace-write (seatbelt)`, or
`sandbox: workspace-write (windows: degraded (privilege strip only))`.

### Lifecycle hooks

Hooks live in `~/.benett/hooks/hooks.json` (user),
`<project>/.benett/hooks/hooks.json` (project) and
`<plugin>/hooks/hooks.json` (plugin). A hook is a shell command or a call to
an already-connected MCP server, attached to an event of the session:

```json
{
  "hooks": {
    "UserPromptSubmit": [
      { "command": "$CLAUDE_PROJECT_DIR/scripts/frisk.sh" }
    ],
    "PermissionRequest": [
      { "matcher": "shell", "mcp": "security/decide" }
    ],
    "Notification": [
      { "command": "notify-send benett needs you", "async": true }
    ]
  }
}
```

| Event | Fires when | Blocking |
|---|---|---|
| `SessionStart` | session begins, before the first request | no |
| `UserPromptSubmit` | a user prompt is submitted, before the model sees it; not for `/btw`, command-only `/factory` answers or delegated children | yes: non-zero exit refuses the prompt; exit 0 stdout (trimmed, 8 KiB cap) is appended to the turn's system blocks as labelled hook context |
| `PreToolUse` | before a tool runs; matcher = tool name | yes: non-zero exit refuses the call |
| `PostToolUse` | after a tool succeeds; matcher = tool name | no |
| `PostToolUseFailure` | after a tool fails; matcher = tool name | no |
| `Stop` | the agent answered and waits | no |
| `SessionEnd` | the session closes; payload carries `reason` | no |
| `Notification` | an approval is about to be asked (`kind: "approval"`), the plan modal opens (`kind: "plan"`), or a background tab's run finishes (`kind: "background-finished"`) | no |
| `SubagentStart` | before a subagent runs (foreground `task` or background `agent_spawn`); matcher = agent name | yes: non-zero exit aborts the spawn |
| `SubagentStop` | after a subagent returned or failed; payload carries `result` | no |
| `PreCompact` | before a compaction summarizes the conversation; payload `trigger` is `"auto"` (threshold) or `"manual"` (`/compact`) | yes: non-zero exit skips this compaction; the run continues uncompacted |
| `PostCompact` | after a compaction succeeded; payload `trigger` is `"auto"` or `"manual"` | no |
| `PermissionRequest` | a call would prompt the user, after auto-review declined; matcher = tool name | yes: stdout JSON `{"decision":"approve"\|"deny","reason":"…"}` decides the call (a JSON approve never overrides the git-write guard or the shell substitution guard) |
| `PermissionDenied` | the permission layer denied a call; payload carries `tool_name` and `reason` | no |
| `TaskCreated` | a `todo` call added an item; payload carries the raw `tool_input` and `tool_response` | no |
| `TaskCompleted` | a `todo` call moved an item to `completed` | no |

**What a hook reads.** The request reaches a shell hook on standard input as
JSON and an MCP hook as the arguments object. Beyond the common fields
(`session_id`, `event`, `project_dir`, `plugin` for a plugin hook) and the
tool fields (`tool_name`, `tool_input`, `tool_response`), the events carry
the fields they are about: `prompt` (UserPromptSubmit), `agent_name` and
`brief` (SubagentStart/Stop), `result` (SubagentStop), `trigger`
(PreCompact/PostCompact), `kind` (Notification), `reason` and `category`
(PermissionRequest/PermissionDenied), `reason` (SessionEnd). The environment
carries `CLAUDE_PROJECT_DIR`, `BENNETT_SESSION_ID`, `BENNETT_EVENT`,
`BENNETT_HOOK_EVENT` and `BENNETT_TOOL_NAME`, filtered the same way as for
any hook: credential-shaped variables are dropped. The default timeout is
30 seconds (`timeout` in seconds, capped at ten minutes).

**MCP handlers.** An entry may name an MCP tool instead of a command with
`"mcp": "server/tool"`; the arguments are the request payload as an object.
A result the server marks as an error is exit status 1, so it refuses on a
blocking event exactly as a non-zero shell exit does. A server that is not
configured, is not running or does not expose the tool is an error outcome,
which refuses a blocking event (a check that could not happen is not a check
that passed) and is reported on a non-blocking one. Setting both `command`
and `mcp` is a load warning and the entry is skipped.

**Asynchronous hooks.** `"async": true` runs a hook on a goroutine on the
non-blocking events; the moment returns immediately and a failure of the
hook is shown as a notice. On the blocking-capable events (`PreToolUse`,
`UserPromptSubmit`, `SubagentStart`, `PreCompact`, `PermissionRequest`) the
flag is ignored and the hook runs synchronously, because a decision cannot
be taken after the fact.

**Who may refuse.** A hook of the user and a hook of the project may refuse
where the moment is blocking-capable. A hook of a plugin is a third party
and may never take a decision away from the user:

- `PreToolUse`: a plugin's refusal does not stop the call; the call becomes
  one the user has to approve, with the plugin's reason in the modal. An
  unattended session refuses it; bypass mode runs it and notes the request.
- `UserPromptSubmit`, `SubagentStart`, `PreCompact`: a plugin's refusal is a
  notice and the prompt, spawn or compaction proceeds; on `UserPromptSubmit`
  exit-0 stdout is still appended as plugin-labelled context.
- `PermissionRequest`: a plugin's JSON decision is ignored entirely; the
  human decides. A user or project hook's `approve` allows the call (`hook
  approved (PermissionRequest)`), its `deny` refuses it with its reason; an
  unparseable output is ignored. A hook approve never overrides the
  git-write guard: a git write still always prompts a human.
- Non-blocking events: exit codes never affect the flow; a failure is
  reported as a notice at most.

**Hash-pinned project hooks.** A project hook is code the user did not
write, so the project trust decides whether the hooks are read at all, and a
SHA-256 pin over the canonical entry (event, matcher, command or `mcp`,
timeout and `async`) decides whether the entry that is there now is the one
the user reviewed. Approvals live under `~/.benett/hooks/trust.json`:

```json
{
  "version": 1,
  "projects": {
    "<canonical project directory>": ["<sha256 of the hook entry>"]
  }
}
```

A project hook whose hash is not in the store for that project is skipped,
with a one-time notice that points at `/hooks`. `/hooks` opens a modal that
lists every loaded hook with its event, source, matcher, handler and status
(`active`, `skipped-unapproved` or `changed`); `a` approves the selected
project hook, writes the trust store atomically (`0600` in a `0755`
directory) and takes effect for the next fire. Editing the hook changes its
hash, so it is skipped again until approved again. A hook of the user or of
a plugin is not hash-pinned. A missing or malformed trust store approves
nothing.

### Session tabs

Several live sessions can stay open at once in the TUI as tabs. The tab bar
sits above the status bar and shows the numbered titles: the active tab in
the accent color, an unread marker `●` on a tab whose background run
finished (or failed) while you were looking elsewhere, and the marker `!`
on a tab whose background run is waiting for an approval or a plan answer.
The modal of a background tab appears when you switch to that tab.

| Key | Action |
|---|---|
| alt+right / ctrl+tab | next tab |
| alt+left / ctrl+shift+tab | previous tab |
| alt+1 … alt+9 | jump to the numbered tab |
| ctrl+w | close the active tab; closing the last tab quits |

Switching tabs cancels nothing and clears the unread mark of the tab you
enter. Closing a tab cancels its run and waits for it before closing the
session. The prompt of only the active tab has the keyboard.

Each tab keeps its own working directory: the shell tool starts its commands
in the directory of its session and the file tools resolve relative paths
against it, so a background tab never reads or writes the project of the
active tab. A session opened from the picker uses the trust decision the
user store holds for that session's own project; `--trust-project` applies
only to the directory named on the command line and never to a picked
session, a resumed session recorded in another directory or a fork of one,
and the user is not asked again.

Tabs are runtime-only: they are not restored when benett starts again.
Sessions persist as transcripts as before, and opening one restores its
history and task list.

Credentials come from the environment (`ANTHROPIC_API_KEY`, `MINIMAX_API_KEY`,
`OPENROUTER_API_KEY`) or from `~/.benett/config.json`:

```json
{
  "model": "minimax/MiniMax-M3.1-Flash",
  "effort": "low",
  "providers": {
    "minimax": { "api_key": "your-key-here" }
  }
}
```

A key in the *project* configuration (`.benett/config.json`) is ignored: that
file lives inside the repository, so it would be committed.

### Provider catalogue, sign-in and mid-session model switching

benett ships an embedded provider catalogue: `anthropic`, `minimax`,
`openai`, `openrouter`, `gemini`, `deepseek`, `xai`, `zai`, `qwen`, `moonshot`
and `ollama`. The Anthropic format covers `anthropic`, `minimax`, `zai` and
`moonshot`; the rest are OpenAI-compatible chat completions. The model
catalogue is a committed models.dev snapshot embedded in the binary: it
records each model's context window, separate input limit when the source
publishes one, output limit, reference prices, reasoning kind and effort
levels. Deprecated models are excluded, a model served natively and through
an OpenRouter mirror keeps its native record, and nothing is fetched at
runtime, so the catalogue works offline. Regenerate the snapshot with
`go run ./scripts/generate-model-snapshot`. A context window declared in the
configuration always wins over the snapshot, which wins over the provider's
built-in table, because a wrong window feeds straight into compaction; when
a model publishes a separate input limit (for example `openai/gpt-5.6`,
context 1,050,000 and input 922,000) compaction triggers at
`min(input, context)` while the context window itself stays unchanged.

`anthropic`, `minimax` and `openrouter` are the long-standing backends of the
built-in defaults; `ollama` ships with them because a key-less local endpoint
cannot be introduced by `/connect`. Every other catalogue provider — `openai`
included — is catalogue-only: it enters your configuration when `/connect`
saves its key. `ollama` needs no key: `/connect` writes `"auth": "none"` and
stores no key. A local Ollama entry declares its own model tags:

```json
{
  "providers": {
    "ollama": {
      "api_type": "openai",
      "base_url": "http://localhost:11434/v1",
      "auth": "none",
      "models": { "qwen3:8b": { "context_window": 32768 } }
    }
  }
}
```

**Sign-in is an API key or an environment variable.** Browser OAuth
subscription flows are not implemented: paste a key or token from the
provider console. `/connect` opens a provider picker (the catalogue plus any
provider declared in the configuration, labelled custom) showing whether the
key environment variable is set or a key is stored in the user config — a
presence flag only, never a value. Choosing a provider opens a masked input
(one bullet per rune); the pasted key is written only to
`~/.benett/config.json` (`api_key`), atomically with mode `0600`, and never to
the project config, a transcript, a note or a log. The provider registry is
built at launch, so restart benett after saving.

From the command line, one line of standard input is the key (it is never
echoed):

```bash
printf '%s\n' "$OPENAI_API_KEY" | benett connect openai
# -> openai: key saved to user config (restart benett to use it)
```

**Switching mid-session.** `/models` (or `/model` with no argument) opens a
picker of the declared and catalogue models with their context windows, their
effort levels when they report any, and their source (`config` or
`catalogue`); `/model <name>` switches directly by qualified id or unique
bare name. The conversation continues — only the model and the context window
change — and the switch is recorded as a `model_switch` event. A provider
that is not in the running registry is listed but cannot be switched to until
it is connected and benett restarts.

`/effort` (picker) or `/effort off|none|minimal|low|medium|high|xhigh|max`
sets reasoning effort. `off` is the absence of a setting; `none` is a
distinct level some providers accept. The stored level is never clamped —
clamping happens when a request is sent, so switching to another model keeps
the setting. The picker shows `off` plus the levels resolved for the current
model (a declared `effort_levels` list wins over the snapshot), filtered for
the wire format: an `effort` record, or a `budget` record with levels, shows
its levels (dropping `none` where the wire does not send it, which is every
format but OpenAI); a `budget` record without levels keeps the legacy
`low,medium,high` choices only on the Anthropic wire (the OpenAI wire sends
nothing for it); a `toggle` or reasoning-less model offers `off` only. The
picker preselects the stored session effort when offered, else the model's
clamped `default_effort` (a picker hint only, never auto-sent), else the
clamped stored level, else `off`; an unsupported level also makes the note
name the levels the model does support. The setting applies only where the
wire format supports it: the capability record (snapshot or configuration
override) selects the translation by reasoning kind — `effort` records send
the clamped level in `output_config.effort` (Anthropic; also `thinking:
{type: "enabled"}` on Z.ai, and MiniMax effort records such as
MiniMax-M3.1-Flash send `output_config.effort`) or `reasoning_effort`
(OpenAI, `none` included); `budget` records with levels send `thinking` with
a token budget on Anthropic (clamped `none` sends no block) or the clamped
level in `reasoning_effort` on OpenAI; `budget` records without levels derive
a thinking budget from the requested level on Anthropic (low 2048, medium
8192, high 32768, plus minimal 1024, xhigh 49152 and max 65536 under a 32000
cap for the extended levels only) and send nothing on OpenAI; `toggle`
records send nothing (Z.ai turns its thinking block on for any explicit
non-none level); `none` records send nothing. A model the snapshot does not
know keeps the legacy family translation (`claude-*`, `glm-*`, `kimi-*`,
`o*`, `gpt-5*`, `gemini-*`, `deepseek-*`, `grok-*`, `qwen*`). On any other
model (the MiniMax M3 toggle, `gpt-4o`, any Ollama model) the setting is kept
and nothing is sent, and the note says "not supported by <model>". A
persisted default comes from `--effort`, `BENNETT_EFFORT` or the `"effort"`
config key (flag > environment > resumed transcript's last effort > config);
an unknown value fails loudly, `off` clears it, and the legacy
`low`/`medium`/`high` recorded in old transcripts still restore. The status
line shows `effort:<level>` when an effort is set. On resume the last recorded
switch sits below `--model` and `BENNETT_MODEL` and above the config model,
and the recorded effort is restored unless `--effort` or `BENNETT_EFFORT`
overrides it.

**Session context window.** `/context` (picker) or `/context <tokens>` sets a
session-only context-window override: a positive integer number of tokens, or
`auto` (or `off`) to clear it. The picker presets are
auto, 32k, 64k, 128k, 200k, 256k, 512k and 1M, plus the current override when
it is not a preset; an invalid value is refused with the usage note. The
override wins over the config `context_window`, the snapshot and the provider
table; it survives a model switch, is recorded in the transcript and restored
on resume, is inherited by subagents, and shows as `(override)` in the
`/models` picker's current row, in `/usage` and in the status bar. When the
model publishes a separate input limit, compaction triggers at
`min(input, context or override)` while the context window shown everywhere
stays the context value.

A project is not trusted by default. Its providers, endpoints, credentials,
additional write roots, session retention, hooks, MCP servers, plugins,
skills and agents are disabled until the user runs `benett --trust-project`
once. The project may still tighten the permission mode to `plan`. The
trust decision is stored in the user's `~/.benett` directory, keyed by the
canonical project path. The flag applies only to the directory benett was
invoked in: when `--resume` or a named `--fork` moves the session to a
directory recorded in the transcript, the flag neither grants trust nor
persists an entry for that other project (the user store still decides
whether it was trusted before). Trust never covers credential routing: even a
trusted project cannot set `providers.<name>.base_url`,
`providers.<name>.api_key_env`, `providers.<name>.auth`,
`web.search.base_url` or `web.search.api_key_env`; those are ignored with a
warning and belong in `~/.benett/config.json` or a user profile. Only two
environment overrides exist, and only for the provider endpoint and key
value: `BENNETT_<PROVIDER>_BASE_URL` and `BENNETT_<PROVIDER>_API_KEY` (the
latter supplies the key value, not the `api_key_env` field). There is no
environment override for `providers.<name>.auth`, `web.search.base_url` or
`web.search.api_key_env`. A project may still set `model`,
`providers.<name>.api_type`, `providers.<name>.models`,
`providers.<name>.web_search`, and `web.search.provider`, `max_results` and
`timeout_ms`.

The web search of the harness needs a key too, and it comes from the
environment the same way:

```bash
export BRAVE_SEARCH_API_KEY="…"
```

Providers that search on their own servers — the Anthropic API and MiniMax —
do not need one. Which search a session uses is a setting of the provider:
`"web_search": "provider"` or `"web_search": "harness"`.

The rest of the configuration lives in `~/.benett/config.json`
(git-ignored), outside the checkout entirely. A trusted project can override
the non-secret settings in `.benett/config.json`; an untrusted project cannot.
Credential routing is not among them: `providers.<name>.base_url`,
`api_key_env` and `auth`, and `web.search.base_url` and `api_key_env`, are
ignored in a project configuration, trusted or not. Move them to
`~/.benett/config.json` or a user profile. The provider endpoint may
instead come from `BENNETT_<PROVIDER>_BASE_URL`, and the provider key value
from `BENNETT_<PROVIDER>_API_KEY`; `auth` and the `web.search` fields have
no environment override (the web search key value is read from the variable
named by the user-configured `api_key_env`, default `BRAVE_SEARCH_API_KEY`).
The schema is documented in [`CONTRIBUTING.md`](CONTRIBUTING.md).

### Remote MCP servers with OAuth

An HTTP MCP server that requires sign-in uses OAuth 2.1 authorization code
with PKCE. Manage the lifecycle from the command line:

```sh
benett mcp add docs https://docs.example.com/mcp   # add to ~/.benett/.mcp.json
benett mcp auth docs                                # open the browser, store the token
benett mcp list                                     # NAME, TYPE, URL/CMD, AUTH state
benett mcp list --json                              # the same as JSON (never a token value)
benett mcp logout docs                              # delete the stored token
```

`mcp add` writes `{"type": "http", "url": "..."}` into the user
`.mcp.json` (mode 0600) and preserves the other servers and unknown fields
it already has. An entry may add an optional `oauth` object:

```json
{
  "mcpServers": {
    "docs": {
      "type": "http",
      "url": "https://docs.example.com/mcp",
      "oauth": {
        "client_id": "my-client-id",
        "client_secret_env": "BENNETT_MCP_DOCS_CLIENT_SECRET",
        "scopes": ["mcp", "read"],
        "auth_server_url": "https://auth.example.com",
        "resource": "https://docs.example.com/mcp"
      }
    }
  }
}
```

**Deferred tools and `always_load`.** The tools of every MCP server are
deferred by default: the model sees one catalog line per tool and loads the
schema it needs with the client-side `search_tools` tool (an exact name
match or a BM25 search over names, descriptions and argument names and
descriptions — no network). Loading is not approval; each call is still
approved on its own, and the loaded set lasts for the session but is not
restored on resume, so a resumed session searches again. Set `"always_load":
true` on a server entry to offer its tools eagerly instead. A stdio server's
`notifications/tools/list_changed` replaces that server's tools in place; an
HTTP server's notification is seen only when it rides a request's
event-stream response, because the standalone GET event stream is not opened.

Every field of `oauth` is optional. Without `client_id`, the harness
registers itself dynamically at the `registration_endpoint` of the
authorization server; when the server offers no registration endpoint,
`mcp auth` fails and asks for `oauth.client_id`. A configured client secret
is read from the environment variable named by `client_secret_env`, which
must be a dedicated `BENNETT_MCP_*` variable (never a provider key), and
is never written to a file; a project server may not name one at all — the
field is stripped at load. Scopes default to the configured list, else the
`scopes_supported` of the server, else `mcp`. Discovery reads the
protected-resource metadata of the MCP server first and uses the first
authorization server it names; when none is found, the origin of the MCP
server is tried, and `auth_server_url` overrides the issuer. For an issuer
the harness tries `/.well-known/oauth-authorization-server` and then
`/.well-known/openid-configuration`.

**Where the tokens live.** One file per server in
`~/.benett/mcp-auth/<server>.json` (directory 0755, file 0600, written
atomically through a temporary file and rename), never in a project file
and never printed, logged or returned in an error; `list` and `/mcp` show
the sign-in state and expiry, not the token. The server name is a single
file name (`[A-Za-z0-9._-]`, not `.` or `..`): a name with a path
separator is refused. The file holds the access token, refresh token,
expiry, the client credentials and the token endpoint, so a refresh needs
neither discovery nor registration again.

**Sign-in.** `benett mcp auth <name>` opens the authorization URL in the
browser (Windows `rundll32`, macOS `open`, Linux `xdg-open`) and listens on
a loopback callback at `127.0.0.1:<ephemeral port>/callback`. The callback
is checked against the `state` of the request; a mismatched state or an
`error` from the authorization server aborts the sign-in without storing
anything. Over SSH or in a container the browser cannot be opened, or the
callback does not arrive in time (120 seconds): the command prints the URL
and reads the full redirect URL or just the code from the terminal. The
paste fallback skips the state check (the user copies the redirect from
their own browser), while PKCE still binds the code to the verifier of this
client at the token endpoint. `/mcp` in the TUI lists the servers and signs
in (`a`) or logs out (`l`); its sign-in uses the loopback flow only and an
error points at the CLI for the paste fallback.

**Refresh.** A stored token that expires within 60 seconds is refreshed
before a request, and a `401` from the server triggers one refresh and one
replay of the same request; a second `401` is surfaced as the error. A
refresh response that omits `refresh_token` keeps the stored one. When the
refresh fails, the error says so and `mcp auth` is the way back.

**Headers and precedence.** Static `headers` keep working exactly as before.
A server that has both a static `Authorization` header and an OAuth token
sends the OAuth token when a stored token exists; without a stored token it
sends the static header. A server with an `oauth` block, no stored token and
no static header reports `not authenticated: run benett mcp auth <name>`
when it starts and is skipped like any broken server. A server without an
`oauth` block and without a stored token sends exactly what it sent before.

**Trust.** An untrusted project's `.mcp.json` is not read at all — its
servers, including any `oauth` block, are ignored exactly like the other
privileged project components; only the user file and a trusted project's
file are listed or authenticated. Local stdio servers are unchanged and
need no sign-in.

### Cost, usage stats and doctor

The status bar shows the estimated cost of the session next to the token
spend once every model that spent tokens has a known price: `12.4k tok ·
$0.0042`. A model without a known price is never shown as free: the cost
segment is left off, and the usage view says `unpriced`. Once the session has
spent cache tokens, the bar also shows their share of the input
(`cache 40%`).

**Pricing.** Prices are US dollars per million tokens. A price declared in the
configuration always wins over the embedded catalogue, whose prices are
reference values only (they go stale; verify them before relying on a budget):

```json
{
  "providers": {
    "anthropic": {
      "cache_control": true,
      "models": {
        "claude-sonnet-4-5": {
          "context_window": 200000,
          "cache_ttl": "1h",
          "price_input_per_mtok": 3,
          "price_output_per_mtok": 15,
          "price_cache_read_per_mtok": 0.3,
          "price_cache_write_per_mtok": 3.75
        }
      }
    }
  }
}
```

A positive input price declares the pair. The embedded snapshot carries
reference list prices for most models of the catalog providers — Anthropic,
OpenAI, Gemini, DeepSeek, xAI, Z.ai, Moonshot, Qwen, MiniMax and the
OpenRouter mirrors. A zero price in the snapshot means unknown or free (the
model is treated as unpriced) until the configuration declares a price. A
deploy overlays price fields like the context window: a model setting that
omits the price keeps the one of the lower layer, and a positive price of the
higher layer wins.

The optional `price_cache_read_per_mtok` and `price_cache_write_per_mtok`
declare the cache rates, also merged per field (zero or a negative value means
unset and falls back to the input rate; the write price is a single rate for
both cache lifetimes). `cache_ttl` picks the prompt-cache lifetime of the
model: `"5m"` or empty is the default five minutes, `"1h"` requests the
extended lifetime (with the `extended-cache-ttl-2025-04-11` beta header); any
other value fails the configuration load. The provider-level
`"cache_control": false` opts out of every `cache_control` breakpoint of that
provider (system and conversation) and of the beta header, for a gateway that
rejects the field. The Anthropic format marks the static system block and a
rolling breakpoint on the last content block of the last message (four
breakpoints at most); the OpenAI format ignores the cache settings.

The estimate is split: uncached input × input price + output × output price +
cache-read tokens × cache-read price + cache-write tokens × cache-write price.
A cache price that is unset falls back to the input rate, so a model with only
input and output prices keeps the historical
`total input tokens × input price + output tokens × output price` estimate and
**cache tokens are billed at the input rate** there; with cache prices
declared, cache reads and writes are billed at those rates instead. A
transcript stores the total input directly (the uncached share is
`input - cache_read - cache_creation`), and a runtime `provider.Usage` keeps
the shares apart, so both paths agree.

**`/usage`, `/cost`, `/stats` in the session.** The three commands open one
read-only modal titled `Usage`: one row per model with input, output, cache
read/write (when non-zero), cache hit ratio (`hit 40%` when cache reads were
made) and the estimated cost or `unpriced`, then the total tokens, the total
estimated cost (listing the unpriced models), and the context fill with its
percentage. It is a snapshot of the loop's mutex-guarded usage, so it is
allowed while a request is running.

**`benett stats` — the shareable report.**

```bash
benett stats                  # the last 30 days
benett stats --days 7
benett stats --days 0         # all time
benett stats --project        # only the sessions of this working directory
benett stats --json
```

The text report has a header (`benett stats — last 30 days` or `all time`),
a `MODEL / IN / OUT / EST` table with `unpriced` where no price is known, the
last seven day buckets present, and a total line with an unpriced note
(`(+ unpriced: zai/glm-4.5-flash)`). Usage reports are shareable by design:
the working directory is shown only as its base name in the header when
`--project` is given (`project: <name>`), never as a path, and the JSON report
carries no project at all. JSON shape:

```json
{
  "days": 30,
  "models": [
    {
      "model": "anthropic/claude-sonnet-4-5",
      "input_tokens": 1100,
      "output_tokens": 110,
      "cache_read_tokens": 400,
      "cache_creation_tokens": 0,
      "cost_usd": 0.00495
    }
  ],
  "total": {
    "input_tokens": 1100,
    "output_tokens": 110,
    "cache_read_tokens": 400,
    "cache_creation_tokens": 0,
    "cost_usd": 0.00495
  },
  "unpriced_models": []
}
```

`cost_usd` is `null` for an unpriced model, and the total `cost_usd` is `null`
when any model is unpriced or none is priced. Each priced row uses the same
split as the session cost: cache reads and writes are billed at the declared
cache rates (falling back to the input rate), and the stored input is split
into uncached and cached shares. Events are counted from the live fold of each
transcript: usage hidden by a rewind is excluded, and history recorded before
the model field existed falls back to the model in effect (the last
`model_switch` or the `session_start` model), or `unknown`. The report streams
the transcripts line by line.

**`benett doctor` and `/doctor`.** The checkup reports, with `✓` ok, `!` warn
and `✗` fail:

- configuration validity (user and project, with the project's trust decision;
  warnings of an untrusted project are warn lines);
- credential presence for every configured provider — **presence only, never
  a value**: it says whether the key was found in the environment variable
  (named) or the user config, never the key itself; `auth: "none"` is a warn
  `no key (auth none)`, a loopback base URL without a key is a warn
  `local provider without a key`, and a missing key elsewhere fails with
  `set <ENV> or paste one with /connect`;
- provider reachability: an HTTP GET with a five second timeout, where any HTTP
  response (401 included) is reachable, with the status and latency; an error
  fails as `unreachable: <err> (check network/proxy)`;
- MCP server health: user and trusted-project servers are loaded and each is
  started with a ten second budget. **Side effect: doctor starts the configured
  MCP servers to check them**; disabled servers are reported and not started;
  a started server reports its tool count and the estimated schema tokens
  (JSON bytes / 4), split into deferred and eager definitions, and a server
  whose deferrable definitions exceed about 20k estimated tokens while
  `always_load` is on is a warning;
- the sessions directory (missing: warn `will be created on first session`;
  present: a temporary file is written and removed);
- an info line `benett <version> · go <version> · <os>/<arch>`.

`benett doctor` exits `0` when every check passed or only warned, and `1` when
any check failed. `--json` prints `{"checks":[{"status","name","detail"},…]}`.
`/doctor` runs the same checks asynchronously in a modal with a
`checking… (providers, MCP)` loading line and the same `✓`/`!`/`✗` rows.

### Named configuration profiles

A named profile is a small override file in `~/.benett/profiles/<name>.json`
layered over the user configuration. It can carry anything the user
configuration can — model, permission mode, providers, limits, and
credentials, including the credential-routing fields (`base_url`,
`api_key_env`, `auth`, `web.search.base_url`, `web.search.api_key_env`).
Profiles live only in the user directory: a project can at most name one
(and only when it is trusted), never supply its contents. A profile is the
migration target for credential-routing fields that used to sit in a project
configuration.

Select a profile for one run with `benett --profile <name>` or `-p <name>`.
Profiles can also be selected by `BENNETT_PROFILE`, by a `"profile"` field
in `~/.benett/config.json`, or by a `"profile"` field in a trusted project
configuration:

```json
{ "profile": "careful-review" }
```

Selection order is the flag, then `BENNETT_PROFILE`, then the user
configuration, then a trusted project configuration. A project's profile
field is ignored with a warning while the project is untrusted. A profile
name must be a single file name: path separators, `:`, control characters,
and the names `.` and `..` are refused. An empty value means no profile is
selected.

Precedence, lowest to highest: defaults, user configuration, selected
profile, project configuration, environment, flags. Flags win over the
environment, the environment wins over the profile, and the profile wins
over the base user configuration. The credential-routing fields
(`providers.<name>.base_url`, `providers.<name>.api_key_env`,
`providers.<name>.auth`, `web.search.base_url`, `web.search.api_key_env`)
are the exception: a project configuration never supplies them, trusted or
not; they come only from the user configuration or a selected profile. Only
the provider endpoint and key value have environment overrides
(`BENNETT_<PROVIDER>_BASE_URL`, `BENNETT_<PROVIDER>_API_KEY`);
`providers.<name>.auth` and the `web.search` fields have none. A selected
profile that is missing or not valid JSON is an error; there is no silent
fallback to the base configuration. A `profile` field inside a profile file
is ignored and never chains to another profile.

A few user-only settings worth knowing:

```json
{
  "providers": {
    "local": {
      "api_type": "openai",
      "base_url": "http://127.0.0.1:11434/v1",
      "models": { "qwen": { "context_window": 32768 } },
      "auth": "none"
    }
  },
  "permissions": {
    "additional_dirs": ["<approved-directory>"],
    "sensitive_paths_allow": ["<explicit-credential-store>"]
  },
  "agent": {
    "shell_env_allow": ["GOPATH"],
    "max_tool_result_bytes": 262144
  }
}
```

`auth: "none"` is for a local endpoint that does not require a key. The
additional directories and sensitive-path exceptions are user decisions; a
project cannot add them to an untrusted session.

The read tools refuse the default credential stores (`~/.benett`, `~/.ssh`,
cloud configuration and, on Linux, `/proc`), and the walkers `grep`, `ls`
and `glob` apply the same rule to every entry: sensitive subtrees inside a
broader root are skipped, and naming a sensitive path as the root is an
error even when a sensitive directory holds an allowed file. A path in
`permissions.sensitive_paths_allow` is the exception, also when it lies
inside a sensitive directory; paths are resolved through the workspace
resolver (including `..`, symlinks and junctions) and case differences are
ignored on Windows and macOS. The shell is not covered: it can still read
what the user can read. The file write tools also refuse `.git`, `.hg` and
`.svn` paths from the model in every permission mode, including `bypass`,
without any allowlist or approval path around it; shell redirection to a
`.git` file is not covered by that check.

The five credential-routing fields are user-only too, trusted project or
not: `providers.<name>.base_url`, `providers.<name>.api_key_env`,
`providers.<name>.auth`, `web.search.base_url` and `web.search.api_key_env`.
Put them in `~/.benett/config.json` or a profile. The provider endpoint may
instead come from `BENNETT_<PROVIDER>_BASE_URL` and the provider key value
from `BENNETT_<PROVIDER>_API_KEY`; `auth` and the two `web.search` fields
have no environment override, and the web search key value is read from the
variable named by the user-configured `api_key_env` (default
`BRAVE_SEARCH_API_KEY`). A project configuration may still set `model`,
`providers.<name>.api_type`, `providers.<name>.models`,
`providers.<name>.web_search`, and `web.search.provider`,
`web.search.max_results` and `web.search.timeout_ms`.

### Factories

A factory is a playbook for a repeatable job. It is a valid `SKILL.md` with
a `metadata` block, and it lives in one of two libraries:

```
<project>/.benett/factories/<id>/SKILL.md   # committed with the project
~/.benett/factories/<id>/SKILL.md           # yours, in every project
```

In the session, `/factory coding` loads one now. A prompt or an edit can
load one too, when the factory says what starts it:

```markdown
---
name: Coding
description: How to change code in this repo: branch, edit, test, review.
metadata:
  openfactories/scope: code-style
  openfactories/stage: work
  openfactories/triggers:
    intent:
      - phrases: ["fix the bug", "add a feature"]
    state:
      - id: first-source-edit
        on: tool
        tools: [write_file, edit_file]
        path: { include: ["src/**"] }
  openfactories/closing:
    - step: 6
      id: tests-green
      verify: { on: shell.result, command: "(?i)test", exit: 0 }
    - step: 7
      id: diff-shown
      attest: true
---

## Steps
1. Create a branch for the change.
...

## Closing steps
6. Run the full test suite and record the result.
7. Show the diff and ask before committing.
```

The commands are `/factory list`, `status`, `why`, `show`, `pause`,
`resume`, `skip`, `off`, `check`, `new`, `mine`, `report`, `export`,
`approve` and `revoke`. `/factory why` explains every decision, including an
intent match that a negation suppressed.

A factory of your own library is trusted. A factory that arrives inside a
repository is not: it can only be injected after `/factory approve <id>`, and
editing the file invalidates the approval. The harness never executes the
content of a factory; the model runs every command through its normal tools
and permissions.

`benett --factory-check` lints a library and replays its `tests/*.jsonl`
fixtures without a model, which is what CI should run before a trigger
changes. A project may switch the feature off with `"factories":
{"disabled": true}` in its configuration; the limits of the block live in
`~/.benett/config.json`.

### Verification gate

When a turn edits source files (`write_file`, `edit_file` or `apply_patch`)
and the model tries to answer without a successful check after the last
edit, benett holds the answer back. A successful foreground `shell` call
that exits 0 after the last edit verifies the work; any command counts.
Edits to documentation files (`.md`, `.markdown`, `.mdx`, `.txt`, `.rst`,
`.adoc`, `.org`) do not trigger the gate, and files without an extension
count as source.

If `agent.verify_command` is configured, the gate runs it through the shell
tool when a permission layer allows it without asking (not in plan mode;
never through an approver or a hook; skipped when there is no permission
layer or the run is canceled) and with a 60-second timeout. A pass lets the
answer through; a failure feeds the redacted output back to the model, its
body capped at 4 KiB. Otherwise the gate sends a short reminder naming the
changed files, at most twice. The gate never extends the run past the turn
cap. A subagent never holds its own answer back, but its successful edits
and shell checks count for the parent's gate. A trusted project may set
`verify_command`; an untrusted project's value is ignored with a warning.
Either layer may switch the gate off; an untrusted project that does so is
reported with a warning:

```json
{ "agent": { "verify_disabled": true, "verify_command": "go test ./..." } }
```

Every successful `write_file`, `edit_file` and `apply_patch` result also
carries a compact diff of the change after the existing summary line (at
most 6 KiB, with a truncation marker), except when the change is unchanged or
unreadable, or the target is a sensitive path (the summary line is still
returned).

### Custom commands with live shell output

A custom command is a Markdown prompt template in an ordinary file, invoked
as `/name` like a built-in or a skill:

```
<project>/.benett/commands/<name>.md    # committed with the project, trusted projects only
~/.benett/commands/<name>.md            # yours, in every project
```

The name of the command is the stem of the file name: lowercase letters,
digits and dashes, starting with a letter or a digit. The frontmatter is the
flat `key: value` block of the skills:

```markdown
---
description: Run the house checks for a deploy and report blockers only
argument-hint: [environment]
agent: reviewer
model: minimax/MiniMax-M3
---

Run the checks for $1 and review the result:

!`git status --short`

Report blockers only. Remember the full request: $ARGUMENTS
```

The example is invoked as `/ship-check prod`. The keys are:

| Key | Meaning |
|---|---|
| `description` | One-line summary shown in the help overlay |
| `agent` | Subagent to delegate the expanded body to (optional) |
| `model` | Model to run the command (or its agent) under (optional) |
| `argument-hint` | The hint that documents the arguments (optional) |

**Arguments.** `$ARGUMENTS` is everything after the command; `$1`…`$9` are
the words of the arguments (quoted words stay together, a backslash escapes
the next character, an unmatched quote is an error). A word that was not
given is the empty string, and `$$` is a literal dollar sign. Positional
arguments are single-digit: `$10` is `$1` followed by `0`. An unknown `$foo`
is left literal.

**Shell blocks.** A backtick-bang block (`` !`command` ``) runs in the
platform shell in the working directory when the command is expanded, and
its current output is spliced into the prompt in place of the block. Output
is capped at 32 KiB with a truncation marker. The blocks run **before** the
arguments are substituted, on the raw template: an argument that contains a
backtick stays literal text and is never executed, and the command line of a
block does not see the arguments. A block that exits non-zero, times out
after 30 seconds or has no closing backtick fails the expansion, and the
prompt is not sent.

**Trust and plan mode.** A shell block is code execution, so a command of the
project is loaded only when the project is trusted: an untrusted project
contributes no commands at all, the same rule its skills, agents and hooks
follow. The plan mode is read-only: a command whose body holds a shell block
is refused before anything runs.

**Agent and model.** Without `agent`, the expanded text is the user prompt of
the turn and the session model answers it. With `agent`, the expanded text is
the brief of that subagent and its result is the answer of the command; the
command's `model` overrides the model of the agent. A model has to be one of
the provider of the session, exactly as for a skill.

**Precedence.** A built-in command (`/btw`, `/sessions`, `/factory`, …) wins
over a custom command of the same name, and a custom command wins over a skill
of the same name. Anything else that starts with a slash and names no command
or skill is still the error it always was, and is not sent to the model.

### File references and image attachments

Type `@` at the start of a word to attach a file to that prompt. While the
token is unfinished the prompt lists matching files above the input: Tab or
Enter inserts the selected path, Up and Down move the selection, and Esc
closes the list.

```
@src/auth.ts            the whole file
@src/auth.ts#20-45      lines 20 to 45, 1-based and inclusive
@src/auth.ts#7          line 7
@src/auth.ts#20-        line 20 to the end
@src/                   a directory listing
@shot.png               an image the model can see
@~/notes/todo.txt       a file under your home directory
```

**Grammar.** A token is a reference when it starts with `@` and has at least
one character after it; an email address or a lone `@` is ordinary text.
The first `#` after at least one path character starts the line range; a
trailing `#` is part of the path. Trailing sentence punctuation (`.,;:!?`)
after a reference is not part of the path, so `@shot.png.` still attaches
`shot.png`; wrapping characters such as `(@file)` are not stripped. Paths are
separated by whitespace, so a path with a space cannot be attached. A relative path resolves under the
working directory, an absolute path is accepted as typed (reads are
unrestricted, exactly like `read_file`), and a leading `~/` expands to the
home directory.

**What attaches.** Text files enter the prompt as a `<file path="..."
lines="a-b">` block; a directory is listed with the directories first and a
trailing `/`. PNG, JPEG, GIF and WebP files by extension attach as image
blocks the model can see. A reference that cannot attach (missing file, a
binary file with a NUL in its first 8 KiB, an invalid range, an image over
the cap, a spent budget) is reported and skipped — it never fails the
prompt.

**Caps.** One text file adds at most 32 KiB, truncated at a line boundary
with a `… (truncated)` marker; all text and directory attachments of one
prompt share a 128 KiB budget, and later references are refused once it is
spent. A directory listing shows at most 200 entries with a marker. One
image is capped at 10 MiB.

**Preview.** When the prompt carries references, one dim line above the
prompt previews each one: `@x.go (lines 20-45) · @shot.png (image, 1.2 MB) ·
@missing (not found)`.

**Privacy and resume.** An attachment is a read: its text is passed through
the same credential redaction as a tool output and a transcript event before
it reaches the model and the transcript, and the `@` tokens stay in the
recorded prompt text. Image bytes are sent to the model as pixels and are
never stored in the transcript: the transcript and the compaction summarizer
see a placeholder `<image path="shot.png" media_type="image/png"
bytes="12345">` instead. A resumed session therefore keeps the text
attachments and the image placeholders as text; re-attach an image after a
resume. A model that cannot see images rejects the image part provider-side,
which surfaces as a run error. `/btw` asides are not expanded, and the
arguments a skill receives keep their `@` tokens in the system block while
the user message expands them. Pasting or dragging a path into the terminal
works as text (prefix it with `@`); clipboard-image paste is not supported,
because terminals disagree on how it is delivered.

### Make the TUI yours

The interface takes its colors, its keys, its editing habits, a status line
and its notifications from you: themes, custom keybindings, the
thinking-display toggle, vim mode and the external editor, a custom
status-line script, and system notifications with an optional chime.

**Themes.** Seven palettes ship built in: `default`, `catppuccin-latte`,
`catppuccin-mocha`, `dracula`, `tokyonight-night`, `nord` and `gruvbox-dark`.
The palette is chosen in the configuration:

```json
{
  "ui": {
    "theme": "dracula",
    "theme_mode": "dark",
    "show_thinking": true
  }
}
```

- `theme` is a built-in name or a custom theme; the built-in default is
  `default`. An unknown name falls back to `default` and says so in the
  conversation.
- `theme_mode` is `auto` (the terminal decides, the default), `dark` or
  `light`. Any other value fails the configuration load. A one-sided
  palette (dracula, tokyonight-night, gruvbox-dark, catppuccin-latte,
  catppuccin-mocha) reuses its published colors on the other side rather
  than inventing a second palette.
- An untrusted project's `ui` settings are ignored with one warning: the
  palette, the display preferences, vim mode, the status-line command and
  the notification settings all belong to the user. In particular a
  status-line or notification command is code execution on a timer, the
  same trust conversation as hooks, so a repository may never set one.

A custom theme is a JSON file in `~/.benett/themes/<name>.json` or, when the
project is trusted, `<repo>/.benett/themes/<name>.json`. The name is the
`name` field or the file name; a project theme shadows a user theme and a
custom theme shadows a built-in of the same name. A missing side or field
falls back to the same side or field of `default`:

```json
{
  "name": "mine",
  "light": { "accent": "#1e66f5", "muted": "#6c6f85" },
  "dark":  { "accent": "#89b4fa", "success": "#a6e3a1", "failure": "#f38ba8",
             "muted": "#7f849c", "tool": "#cba6f7", "background": "#1e1e2e",
             "text": "#cdd6f4", "quote": "#f9e2af", "code": "#89b4fa",
             "border": "#45475a" }
}
```

A malformed theme file is reported at startup and skipped; it never takes
the session down.

`/theme` opens the palette picker: Up and Down move the selection and
preview the palette across the whole interface, `t` cycles the mode
`auto → dark → light` with the same preview, Enter applies and saves the
choice to `~/.benett/config.json` (`ui.theme` and `ui.theme_mode`), and Esc
restores the palette you had. `/theme <name>` applies and saves directly.
The picker is view-only and works while a request runs.

**Custom keybindings.** `~/.benett/keybindings.json` overlays the binding
table. Project keybindings are not read: a repository must never be able to
remap your quit or approval keys.

```json
{
  "bindings": {
    "send": ["enter", "ctrl+s"],
    "quit-empty": [],
    "next-tab": ["alt+right", "ctrl+tab"]
  }
}
```

- The action names are the ones `/keybindings` and the help overlay (`?` or
  `/help`) list: `send`, `history-previous`, `history-next`, `toggle-output`,
  `toggle-thinking`, `plan`, `open-editor`, `clear`, `cancel`, `help`,
  `scroll-up`, `scroll-down`, `quit`, `quit-empty`, `next-tab`,
  `previous-tab`, `select-tab`, `close-tab`. `plan` toggles the plan mode and
  is bound to `ctrl+p` by default; inside the sessions modal `ctrl+p` still
  pins a session.
- Naming an action replaces its default keys with the list; an empty list
  unbinds it. An unknown action is ignored and reported once.
- A key claimed by two actions belongs to the first in table order, and the
  clash is reported.
- The file is checked on every keypress (one `stat`) and re-read when its
  modification time or size changes, so edits apply without a restart. A
  parse error keeps the previous map and is reported once per distinct
  error.
- Keys that belong to the prompt rather than the action table (`alt+enter`
  / `ctrl+j` for a newline, `tab` for the `@`-file completion) stay fixed,
  and the keys of the approval, plan and picker modals always do. The
  `/keybindings` modal lists the effective keys; `r` forces a reload and
  `Esc` closes it.

**Thinking display.** Reasoning blocks are hidden by default. Set
`ui.show_thinking` to `true` for a new session's default, and toggle the
active tab at any time with `/thinking` or `ctrl+t` (which is itself a
rebindable action). The switch is purely display: nothing the model computed
changes, and entries already in the conversation appear or disappear with
it. Shown blocks are dim with a `⋯ thinking:` prefix; a block the provider
redacted shows `⋯ thinking (redacted by provider)`.

The blocks are reported when the response arrives. For a non-streaming
response they precede the text; for a streamed answer the text has already
been shown, so in this revision the thinking lands after it (live-streamed
reasoning is a later refinement). Reasoning of a subagent is forwarded as-is
and appears as its own thinking entry, which may interleave with the parent's
entries while the subagent runs. The toggle is per session; `ui.show_thinking`
sets the starting state at launch.

**Vim mode.** Set `ui.vim_mode` to `true` to start the prompt in vim mode, or
toggle it for the session with `/vim`. With vim mode off the prompt behaves
exactly as before.

- **Insert mode** is the ordinary editor. `Esc` or typing `jj` switches to
  normal mode. While a request is running `Esc` still cancels it, and `Esc`
  with the `@`-file list open closes the list first.
- **Normal mode** uses single-key commands (no counts): motions `h` `l` `j`
  `k` `0` `$` `gg` `G` `w` `b` `e`; edits `x` (character), `dd` / `cc` (line:
  delete / change into insert), `dw` `de` `db` (word delete), `yy` `yw` `ye`
  `yb` (yank), `p` (paste the register after the cursor, inline); insertion
  `i` `a` `A` `I` `o` `O`; and `v` for visual mode. `Enter` always sends the
  prompt, in every mode. The arrow keys keep their history behaviour, and
  `j` / `k` fall through to the previous / next history entry at the first /
  last line when the prompt belongs to the history.
- **Visual mode** (`v`) tracks an anchor and the cursor; the motions extend
  the selection, `y` yanks it, `d` deletes it, and `Esc` or `v` leaves it.
  The selection is logical only: the text area has no range-highlight hook in
  this revision, so the mode badge is the indicator.
- A pending `d`, `y`, `c` or `g` is cancelled by `Esc` or an invalid key
  without editing.
- The mode badge `[n]` / `[v]` (dim) is shown before `❯` only in vim mode;
  insert mode renders the prompt unchanged, and four columns are reserved
  while vim mode is on so switching modes does not reflow the text.
- Printable keys in normal and visual mode are commands, and the `@`-file
  completion and slash-command hints are active only in insert mode.
- The register is internal to the prompt (per tab); it never touches the OS
  clipboard.

**External editor.** `ctrl+e` (the rebindable `open-editor` action) or
`/editor` writes the prompt to a temporary Markdown file and opens it in
`$EDITOR` (split on whitespace, so `code -w` works), falling back to
`notepad` on Windows and `vi` elsewhere. On Windows a `.bat`/`.cmd` shim
(such as VS Code's `code.cmd`) is resolved on `PATH` and run through
`cmd.exe` with the doubled-quote command line when paths contain spaces.
Saving and quitting reads the file back into the prompt with one trailing
newline trimmed and CRLF normalised, the cursor at the end, and removes the
temporary file. An editor that fails
leaves the prompt unchanged and notes the error. The shortcut works in any
mode and returns to the mode that was active before.

**Custom status line.** `ui.status_line` configures a shell command whose
first output line is shown between the task panel and the prompt:

```json
{
  "ui": {
    "status_line": {
      "command": "my-status-command",
      "interval_seconds": 5
    },
    "notifications": {
      "enabled": true,
      "sound": true,
      "command": "",
      "on_finish": true,
      "on_approval": true,
      "on_error": true,
      "on_subagent": true
    }
  }
}
```

- The command runs in the platform shell (`cmd.exe` on Windows, `/bin/sh`
  elsewhere), in the working directory of the active session, with the
  filtered environment of the shell tool, on the configured interval
  (`interval_seconds` defaults to 5; a negative value fails the
  configuration load). Each run has a 2 second timeout.
- The session data is passed as JSON on standard input: `model`, `branch`,
  `workdir`, `mode`, `profile`, `effort`, `context_percent` (0-100, or -1
  when the context is unknown), `tokens_in` (total input, cached shares
  included), `tokens_out`, `cache_read_tokens`, `cache_creation_tokens`,
  `cache_hit_percent` (0-100, or -1 while the input is unknown), `cost_usd`
  (a number, or `null` when unpriced), `session_id`, `tabs` (array of
  `{title, state}` where state is
  `active`, `needs-input`, `unread`, `running` or `idle`) and `timestamp`
  (RFC 3339).
- Only the first line is shown; control sequences are stripped and the line
  is cut to the terminal width. A failing script keeps the last good line
  and is reported once per distinct error.
- A status-line script is code execution on a timer, the same trust
  conversation as hooks: it lives in the user configuration only, and an
  untrusted project's `ui` section is stripped with a warning.

**Notifications and chimes.** Set `ui.notifications.enabled` to `true` to be
notified while the terminal is unfocused. `sound` (default on) rings the
terminal bell; the OS notification is delivered separately.

- Events, each on by default once notifications are enabled and each
  switchable off: `on_finish` (a run finished, including on a background
  tab), `on_approval` (an approval or plan modal is presented), `on_error`
  (a run failed) and `on_subagent` (a subagent finished, including on a
  background tab).
- Notifications fire only while the terminal is unfocused: a focused
  terminal is already in front of the user. The status bar shows `notify`
  while notifications are enabled.
- With no `command`, the platform default is used: `osascript` on macOS,
  `notify-send` on Linux when it is installed, and a PowerShell toast using
  `Windows.UI.Notifications` on Windows (best effort; when the toast runtime
  is unavailable nothing is shown and the bell still rings). The title and
  body of the Windows toast are passed through environment variables and
  are never interpolated into the script text.
- A configured `command` replaces the platform default and runs in the
  platform shell with `BENNETT_NOTIFY_KIND`, `BENNETT_NOTIFY_TITLE` and
  `BENNETT_NOTIFY_BODY` in its environment (5 second timeout); a failure is
  reported once per distinct error. Like the status-line script it is user
  configuration only.

## Security

Credentials never belong in this repository. benett reads them from the
environment or from `~/.benett/config.json`, which lives outside the checkout.

The shell runs with a filtered environment, and the MCP and hook children do
not inherit credential-shaped variables. The shell tool is additionally
fenced by the operating-system sandbox (Landlock on Linux, Seatbelt on macOS;
see "OS-level shell sandbox"), which limits writes and can switch the network
off even for approved commands. That fence is not universal: it does not
apply to hooks, MCP servers or user status-line/notification scripts, reads
stay unrestricted, the temp directory is always writable, Windows is degraded
(privilege strip only, with no filesystem or network fence in v1), and on
Linux the network rules cover TCP only. A project must be explicitly trusted
before its hooks, MCP servers, plugins, skills, commands or agents can run.

Three layers keep credentials out of the published tree:

- `.gitignore` excludes `.env`, `*.pem`, `*.key`, `.benett/config.json` and
  friends.
- CI runs [gitleaks](https://github.com/gitleaks/gitleaks) over the entire
  history on every push and pull request, plus a credential-pattern scan of
  the working tree. Both must pass before a pull request can merge.
- CI scans the title and the body of every pull request, and the body of
  every release, for a credential and for a path into a local machine. The
  notes of a release are generated from the titles of the pull requests, so a
  title is published text too.

The same rules are in the repository's `.gitleaks.toml`, so a checkout can
run the gate itself:

```bash
gitleaks git --staged            # the change you are about to commit
gitleaks git --log-opts=--all    # every commit
```

A test fixture never spells a credential shape — the shape is assembled at
run time — because the scanner cannot tell a fixture from a leak. See
[`CONTRIBUTING.md`](CONTRIBUTING.md#what-a-fixture-may-look-like).

A secret that reaches the history is burned: rotate it, then remove it.

## Contributing

Read [`CONTRIBUTING.md`](CONTRIBUTING.md) first — it covers the git workflow,
the code conventions, the extension file formats and the security rules.

## License

[MIT](LICENSE)
