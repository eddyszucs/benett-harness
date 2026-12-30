# Skills, subagents, plugins

[Architecture index](ARCHITECTURE.md)

## 9. Skills, subagents, plugins

- **Skills** are discovered from user, project, and plugin roots. The model
  sees only the `name` + `description` of every skill in the system prompt
  (cheap), and the full body is injected only when invoked. This is the
  context-budget discipline that makes many skills affordable.
- **Custom commands** are Markdown prompt templates in `commands/<name>.md`
  under the user or the trusted project directory. `/name` expands the body
  into the prompt: the shell blocks run first and splice their current
  output in, then the arguments are substituted. A command may name an agent
  and a model to delegate to.
- **Subagents** run in-process: own goroutine, own message list, own context
  window, own tool permission set. The parent receives a final result string.
  Subagents may not spawn further subagents (depth limit 1) — this keeps the
  recursion bounded and the TUI comprehensible. The main session can also
  spawn several of them in the background (`agent_spawn`), steer, wait on and
  close them, and watch them in the `/agents` dashboard.
- **Plugins** are directories with a `plugin.json`. Mounting a plugin mounts
  its skills, agents, hooks and MCP servers, all namespaced `plugin/<name>`.
  A plugin is mounted when the session starts and stays mounted for the
  session: there is no hot unmount, because a plugin that is switched off
  takes its hooks with it and the hooks of a running session cannot be
  pulled out from under a call.

### Background agents, steering and the dashboard

A background agent is the same child a `task` call runs, with a handle and
its own lifetime. `SubagentRunner.SpawnBackground` validates the agent and
brief, builds the child (rules, isolated environment, filtered tools, system
prompt) before returning the handle — a spawn that cannot start is an error,
not a handle that fails later — and then runs `child.Run` on its own
goroutine. The child derives from the **session** context installed by
`Loop.StartSession` (falling back to the call context, then a background
context, for tests), so it outlives the turn that spawned it.
`Loop.CloseAgents` cancels every handle and the session context, and
`Session.Close` calls it before closing the tools and the transcript.

Each handle carries its state, its last 50 activity lines (oldest dropped),
its result or error, and the child loop. The state is derived: `done` or
`failed` once terminal, `needs-input` while a counting approver wrapper has
a pending `Approve`, `working` otherwise. The handle's sink wraps the child
sink to record the same one-line activities the session sees, and the
approver wrapper forwards to the session approver (an absent approver still
refuses). On completion the child's usage is added to the session once,
the handle is marked, its `done` channel closes and the `SubagentFinished` /
`SubagentFailed` event reaches the session sink. Closing a running handle
cancels its context; when the child returns it becomes `failed`, and closing
it again discards it. `List` snapshots the handles in spawn order.

**Steering.** `Loop.EnqueueSteer` appends to a bounded queue (32 messages,
oldest dropped); blank text is ignored. The loop drains the queue at the top
of every turn after the first, so a steer never precedes the first model
call: a message that arrives before the child starts is part of the brief.
Each drained message becomes a `user` message of the conversation and, when
the loop has a recorder, a `user_message` event. A delegated child has no
recorder, so recording is a no-op there.

The five `tools/agent.go` tools sit behind a consumer-side
`AgentController` interface implemented by `*agent.Loop`; the runner's
fields are unchanged from the foreground path except for the handle table.
`childToolsFrom` filters all five names out of the children's registries,
preserving the depth limit. `--agent <name> --print <brief>` is
`Loop.RunAgent`: it validates the agent before touching the conversation,
appends and records the brief as a `user` message (with the turn bookkeeping
of a prompt), then runs the foreground `Spawn` with the call context; nothing
of the child's conversation enters the transcript.

The dashboard (`tui/agents.go`) polls `Agents()` on a one-second `tea.Tick`
while it is open; a tick that arrives after the modal closed schedules no
next tick, so no ticker leaks. It groups by state in the order working,
needs-input, done, failed, keeps the selection on the same handle across
refreshes, and the peek view shows the last 15 activities, the result or
error, and a steer line that calls `SteerAgent`.

### Scheduled loops and the scheduler

A scheduled loop is a prompt of the session that fires again later. The
scheduler lives in `internal/agent/schedule.go`, beside the loop it drives:
`Scheduler` owns the `Job` table of one session, a single tick goroutine and
the file the jobs are persisted to. `JobKind` is `interval`, `once`, `cron`
or `selfpaced`; `Job` carries the prompt, the kind's parameters, the next
fire time, the run count and cap, the expiry and the creation time, with
JSON tags for the saved file.

**Lifecycle.** The composition root creates the scheduler with
`agent.NewScheduler(filepath.Join(paths.SchedulesDir(), sessionID+".json"))`
and passes it through `agent.Options.Scheduler`; `Loop.New` attaches the
loop as its driver. `Loop.StartSession` starts the scheduler (loads the
saved jobs, arms the tick goroutine on a context derived from the session's),
and `Loop.CloseScheduler` — called by `Session.Close` before
`Loop.CloseAgents` — cancels that context and waits on the scheduler's
`sync.WaitGroup` for the ticker and any scheduled run in flight. `Stop` is
idempotent. The goroutine discipline mirrors the background agents of
feature 17: the session context, a wait group, and a `Close` seam that
cancels before the transcript closes.

**Ticking.** One goroutine ticks every 250ms (`scheduleTick`). The clock is
`Scheduler.now`, injected for tests, so `tick` is the whole deterministic
unit. A tick first drops every job whose expiry passed — expiry is a hard
cap, due or not — with a notice (`scheduled <id> expired`). It then scans
the jobs in creation order for a due one. When the loop is busy the fire is
**skipped, not queued**: the next slot is computed (`interval` advances its
anchored stride past now, `cron` asks `NextCron`, `selfpaced` waits the 10s
refire delay, `once` is dropped) and the session notes
`scheduled <id> skipped: session busy` once per skip streak
(`Scheduler.skipped`). At most one job is fired per tick; the firing job is
marked in flight and its slot is consumed before the run starts, so a run
longer than its interval does not pile up missed slots. A notice
`scheduled <id> running: <first line>` precedes the fired prompt.

The prompt is prefixed `[scheduled <id>] ` and handed to `Loop.Run` through
the same path as a user prompt, with the session context: the permission
checks, the approver, the hooks, the transcript and the compaction are the
ones of the session. The scheduler never approves anything, so a scheduled
turn in an unattended session is refused where a user turn would be
unanswered. On completion `run` settles the job under the scheduler mutex:
if the job was deleted or marked done while it ran (pointer identity check)
it is not resurrected; `Runs` increments; a `once` job is removed; a job
that reached `MaxRuns` is removed with `loop <id> finished after N runs`; an
`interval` job advances its anchored stride past the completion time, a
`cron` job recomputes its next match from the completion time, and a
`selfpaced` job waits 10s from the completion. A failed run still counts
toward the cap. Every mutation saves the file.

**The busy guard.** Only one turn runs on the conversation at a time.
`Loop.Run` acquires an `atomic.Bool` (`running`) with a CAS at entry and
releases it at exit; the body lives in the unexported `run`. A second
concurrent `Run` returns `errLoopBusy` immediately instead of interleaving
two turns on `l.messages`. The scheduler checks `Loop.Busy()` (a driver
method) before firing, and treats an `errLoopBusy` returned from the race
window as a skip. The TUI's `tab.running` stays a UI mirror; if the user
sends a prompt while a scheduled run is in flight the user's goroutine loses
the CAS and the failure is shown as a run error note ("loop busy") —
documented, and safe: no concurrent Run body ever runs. Because the
scheduler fires through the sink, a scheduled turn while the tab is idle
appends its text and notices to the conversation; the spinner is driven by
`tab.running`, so it may not spin for a scheduled turn (cosmetic).

**Cron.** `internal/agent/cron.go` is a hand-rolled five-field parser
(minute hour day-of-month month day-of-week) with `*`, `*/n`, `a`, `a-b`,
`a-b/n` and comma lists; no names, macros or seconds. Day-of-month and
day-of-week follow the standard OR rule when both are restricted (neither
is `*`); 7 is accepted as Sunday. `NextCron(expr, after)` works at minute
granularity in the location of `after`, skipping whole days and months that
cannot match, and gives up after five years with an error (an expression
such as `0 0 31 2 *` can never fire). Validation errors name the field.
`ValidateCron` is the shared validator.

**Tools and caps.** `internal/tools/schedule.go` holds `loop_create`,
`loop_list`, `loop_delete` and `loop_mark_done` behind a consumer-side
`ScheduleController` interface implemented by `*agent.Scheduler`
(`CreateSchedule`, `ListSchedules`, `DeleteSchedule`, `MarkScheduleDone`).
The caps live as exported constants in `tools` —
`MinScheduleInterval` (5s), `DefaultScheduleMaxRuns` (100),
`MaxScheduleMaxRuns` (1000), `DefaultScheduleExpiry` (30 days),
`MaxScheduleExpiry` (30 days) — and both the tool validation and the
scheduler enforce them; a one-shot reminder must fall within the expiry
window, and one session holds at most 100 jobs. The tool parses arguments
and validates kinds, durations and integer ranges; the cron parser cannot be
imported by `tools` (which `agent` imports), so `NewLoopCreate` takes a cron
validator function that `app` wires to `agent.ValidateCron`, with a
field-count fallback and the scheduler re-validating on create. The four
tools are in `selfApprovedTools` and `planModeTools` (they change session
state only; scheduled turns still obey the plan mode's read-only rule), and
`childScheduleTools` filters all four out of every subagent's registry.

**Persistence.** The scheduler owns its file: `PersistPath` is set by `app`
to `paths.SchedulesDir()/<session-id>.json` (`~/.benett/schedules/`), the
document is `{"seq": n, "jobs": [...]}`, and every mutation writes the whole
list via a temporary file and `os.Rename` (directory 0755, file 0600).
`Start` loads the file: expired jobs and finished jobs are dropped with a
count notice, a `once` job whose `at` passed while the session was closed
is dropped with its own notice, interval jobs advance their anchored next
run past now, cron jobs recompute from now, self-paced jobs wait the refire
delay, and the id sequence continues after the loaded ids. An unreadable
file is a notice, not a failed session.

**Wiring and interface.** `app.Build` creates the scheduler after
`openSession` mints the session id, passes it in `agent.Options.Scheduler`,
registers the four loop tools after the loop is built (beside the task and
agent tools) and stores it on `app.Session.Scheduler`. `app/loops.go`
converts `tools.ScheduleInfo` to `tui.LoopView` and builds the
`Loops`/`CreateLoop`/`DeleteLoop` callbacks for the initial `tui.Options`
and for every `tui.OpenedSession` tab. `tui/loops.go` parses `/loop`
(`<interval> <prompt>`, `once <RFC3339> <prompt>`, `cron:<expr> <prompt>`
with a single-token expression, `<prompt>` self-paced, `list`,
`stop <id>`), renders the `/loops` modal (id, kind, next run relative to
now, runs/max, expiry, first prompt line; `up`/`down`, `d` deletes, `esc`
closes; refreshed on open and after a delete, no polling) and shows
`loops <n>` in the status bar while any loop exists. `loop` and `loops` are
built-in command names, so they appear in the slash hint, shadow user skills
of the same names, and are listed in the help overlay.

**Out of scope.** Cloud or external triggers (an API call or a GitHub event
starting a task while benett is closed) are a separate product decision.
This feature schedules prompts inside a running session only; a job does not
fire while benett is not open.

### The decisions of the skills

A skill is a directory with a `SKILL.md` in it. The file carries a
frontmatter — the flat `key: value` block between the `---` markers — and
the body of the skill. Four decisions shape the rest.

**What the frontmatter is.** `name`, `description`, `user-invocable` and
`model` are read; every other field is ignored, so a file written for Claude
Code that carries fields this build does not know is still a skill. A file
without a name *and* without a description is not a skill: it is skipped and
reported on the standard error output. A skill without a name takes the name
of its directory. A project skill shadows a user skill of the same name: the
nearest file wins, the same rule the instruction chain follows.

**What an invocation injects, and where.** The invocation is
`/name <arguments>`. The harness handles it, not the model: the body of the
skill and the arguments reach the model as one block, the body in a
`<skill name="...">` tag and the arguments in an `<arguments>` tag. The
block rides in the trailing per-call block at the **very end of the
request** of that turn — after the system prompt and after the whole
conversation — so the skill is the nearest instruction and has the last
word. (Until Tier 1 it sat at the end of the system prompt; it moved so
the system blocks stay byte-identical between calls for prompt caching.
Whether a live model still weighs it above a contradicting project file
from the trailing position has not been re-measured — see known issues.)
The message of the user stays what the user typed, so the transcript
holds the words of the user and not a copy of the skill.

**Who may invoke a skill.** Both, by different doors. The user invokes it
by typing `/name` in the prompt; a skill with `user-invocable: false` is
refused there. The model invokes it with the `skill` tool, which takes the
name (and optional arguments) and hands the resolution to the loop: the
loop records the invocation and appends the rendered block to the trailing
per-call texts of the next request — never as a tool result, and never in
the static half, so the system blocks stay byte-identical. That door is
open to every skill, including one the user may not invoke by name. A
model-loaded block states its place: it is the procedure for the task,
within the rules of the session and the instructions of the project files,
and those win where they contradict; a skill of a plugin keeps its plugin
provenance line in the block as before. The `skill` tool is excluded from
subagents by its policy declaration, so a child cannot load skills; a
subagent still runs the skills its definition preloads. A skill may
declare `allowed-tools:`; while it is active, calls outside that list are
refused in the gate.

**The shipped defaults.** The binary embeds six skills (`verify`,
`debug`, `review`, `tdd`, `security-review`, `commit`) and two read-only
subagents (`plan`, `explore`), registered below the user and project
roots: a file of the user or of the project with the same name shadows
the embedded one, and nothing is written to the home directory. The
bodies are procedures, not authority overrides — the `commit` default
opens with the gate that nothing is committed, pushed, tagged, merged or
opened as a pull request unless it was explicitly asked for in this
conversation.

**What `model:` does.** It is the model of that turn, not of the session:
the request of the invocation carries the model of the skill, and the window
of that model drives the compaction of the run. The model has to be one of
the provider of the session: a skill that asks for the model of another
provider is refused, because the session is wired to a single backend and
the model of another one cannot be reached from here.

**What a command that is not a skill does.** A message that starts with a slash
names a command. `/factory` (the commands of the factory engine are listed in
§9a) and `/btw <question>` are built into the harness and shadow a skill or a
custom command of the same name. `/btw` answers a side question from the
context of the session with the model of the session, in a modal of its own:
the model is offered no tools, nothing of the exchange enters the conversation
or the transcript, and an empty question is a usage error with no model call.
A custom command (below) is checked before the skills and shadows a skill of
the same name. Any other slash command that names no skill and no custom
command is an error, and the error is shown to the user. The text of such a
message is not sent to the model as if it were a request: a command the
harness cannot do is not something the model should answer.

The catalog of the skills — the name and the description of every skill and
nothing else — is part of the static half of the system prompt, so it is
read once and served from the cache. With the skill tool shipped, the
catalog also carries the one-line nudge that the model may load a skill by
name with that tool; the nudge exists only because the tool does.

### The decisions of the custom commands

A custom command is a Markdown file in `~/.benett/commands/<name>.md` (the
user) or `.benett/commands/<name>.md` (the project), parsed by the `commands`
package. The name is the stem of the file name and must match
`[a-z0-9][a-z0-9-]*`; the frontmatter reads `description`, `agent`, `model`
and `argument-hint`. A project command shadows a user command of the same
name. A missing directory is not an error; a command file that does not parse
or has an invalid name is an error that names the file, because a file that
looks like a command is a prompt that runs shell blocks.

**Trust.** The composition root passes the project commands directory only
when the project is trusted, exactly as it does for project skills: an
untrusted project contributes no commands. A shell block is code execution
wearing a prompt's clothes, so it gets the same gate as every other
executable component of a project.

**Expansion order.** `agent.Expand` runs in two steps and the order is the
contract. First the shell blocks (`` !`command` ``) run on the raw body: each
one runs through `shell.Command` in the working directory with the filtered
environment (`env.Safe`), a 30 second timeout, its combined output capped at
32 KiB with a marker, and its trailing newlines trimmed; the output replaces
the block and is never substituted. Then the arguments are substituted into
the text around the blocks: `$ARGUMENTS` is the raw arguments string, `$1` to
`$9` are the words (the words respect quotes and backslash escapes; an
unmatched quote is an error), missing words are empty, `$$` is a literal
dollar sign and `$10` is `$1` followed by `0`. Shell blocks first means an
argument can never become a shell block or a variable; the command line of a
block does not see the arguments. A shell block that fails (non-zero exit,
timeout, cancellation, unclosed backtick) fails the expansion and nothing is
recorded, so the prompt is not sent with a hole where the output should be.

**Dispatch in the loop.** `Loop.Run` checks the custom commands after the
built-ins (`/factory`, `/btw`) and before the skills, so a built-in beats a
command and a command beats a skill. In plan mode a command whose body holds
a shell block is refused before anything executes. The invocation is recorded
as a `command_invocation` event. Without `agent`, the expanded text becomes
the prompt of the turn and the command's `model` overrides the session model
through `modelFor`; the transcript records the expanded text as the user
message, because that is what the model saw. With `agent`, the expanded text
is the brief of `SubagentRunner` (with the command's `model` overriding the
model of the definition), the transcript records the expanded user message
and the result as an assistant message without usage (the runner accounts
the spend of the child in the live totals, so transcript usage is best
effort for a delegated command), and the result is returned as the answer
of the command and sent to the sink. An unknown slash command still goes
through `skills.Resolve` and is the same error as before.

### The decisions of the subagents

A subagent is a markdown file with a frontmatter, in the same format as a
skill: `.benett/agents/<name>.md` for the project and
`~/.benett/agents/<name>.md` for the user. The frontmatter carries `name`,
`description`, `model`, `tools`, `disallowed-tools` and `skills`; the body
is the system prompt of the subagent.

**One parser, not two.** The skills and the subagents read the same
frontmatter, so the parser lives in `internal/frontmatter` and both use it.
Two parsers would drift apart, and a file that works for one would break
for the other.

**What a valid definition is.** The name and the description are both
required: the model calls the subagent by its name, and it decides by its
description. A file without them is skipped and reported. A project subagent
shadows a user subagent of the same name — the nearest file wins, the same
rule the instruction chain follows. A subagent that preloads a skill which
does not exist is skipped and reported too: the skill is the body the
subagent runs with, and a body that is not there is not a body.

**What `isolation:` does.** `isolation: worktree` runs the subagent in a
fresh git worktree on a branch of its own; any other value is refused when
the definition is parsed. The agent package knows nothing about git: it
defines the consumer interface `agent.Isolator` (`Create(ctx, label,
parentMode) (*Isolated, error)`) and `agent.Isolated` (`Dir`, `Tools`,
`Permission`, `Finish`). The composition root implements it in
`internal/app/worktree.go`: the isolator creates the worktree through the
`WorktreeManager`, builds a `workspace.Resolver` and a tool registry rooted
at the worktree directory (the snapshot hook is nil because the session's
checkpointer is confined to the parent working directory, so isolated edits
are not rewind-snapshotted), and builds a permission policy with the parent
mode at spawn, the same allowlists and global rules, the worktree directory
and workspace, and an empty `LocalPath` so "allow always" from a subagent's
prompt degrades to a session approval instead of writing a project allowlist.
That policy refuses writes into the main checkout as outside the allowed
area. `SubagentRunner.runChild` filters the isolated tools through the same
allowlist/denylist filter as the parent's tools, swaps the child's loop
working directory, permission and tools, and calls `Finish` after the loop.
The report is appended after truncation as `[worktree: ...]`; a cleanup
failure is appended as `[worktree cleanup failed: ...]` and does not fail the
spawn. A runner without an isolator fails to spawn a subagent that asks for
a worktree; a definition without the field takes the unchanged parent path.
The worktree lifecycle configuration (`worktrees.include`,
`worktrees.hooks.create`, `worktrees.hooks.remove`) is read by the manager; a project
configuration may not supply the include list or the hooks until the project
is trusted, with a warning for each.

**What the model sees.** The name and the description of every subagent, and
nothing else, in the static half of the system prompt — the same
context-budget discipline as the skills. The body of a subagent is injected
into the system prompt of the subagent, when it runs.

**What the subagent inherits.** The rules of the session and the
instructions of the project, because the subagent works in the same project
as its parent. Not the conversation: the brief of the parent is the one
thing the child knows. Not the tools: `tools` is an allowlist,
`disallowed-tools` is a denylist, a deny wins over an allow, and without
either the child gets every tool of the session.

**Where the definition lands.** At the end of the system prompt of the
subagent's turn, after the rules, the project files and the environment —
and the block says so, in words: the definition is the nearest instruction
of the turn, it wins over the rules of the session, over the instructions of
the project files and over any rule the subagent reads from a file while it
works.

That last sentence is not decoration. The position alone did not carry the
precedence: with the definition at the end and nothing else, a live run
answered in the language of the project file and ignored the language of the
definition. The model reads the whole system prompt as one block, and a
rule that is stated in the `<project_context>` of the session outweighed a
rule that was merely nearer. A rule that is *also* stated — in the block
that carries the definition — wins. Measured, not assumed: a live run with a
project `AGENTS.md` that contradicts the definition is answered by the
definition.

**What the permission of the subagent is.** The same policy as the parent:
the same mode, the same allowlist, the same git guard, the same approval —
amended by the ordered rules of the definition (`permissions:` in its
frontmatter). The per-agent rules are appended after the global list, so a
read-only researcher whose definition says `deny write_file` literally
cannot write, even in bypass mode. The call of the `task` tool itself needs
no approval of its own — it changes nothing, and every tool the subagent
calls is decided on its own — but a write by the subagent asks exactly
like a write by the parent asks. In an unattended run the write is refused.

**What the depth limit is.** One: a subagent does not spawn another
subagent. The child keeps a `task` tool that refuses, and the loop of the
child **hides** it from the model. Offering it was a mistake, and a measured
one: a model that is offered a delegating tool delegates, and a child that
believes it is a parent answers as one — the first live run of the subagent
runner had the subagent call `task` to greet the user, get the refusal, and
then explain that the delegation had failed. The tool stays runnable, so a
model that calls it anyway reads the refusal of the depth limit and not
"unknown tool".

**What reaches the parent.** The final result of the subagent, and nothing
else. The conversation of the child stays in the child; the text of the
child is not streamed into the conversation of the parent, and what the
child does is reported as one line, so the user sees that a subagent works
and what it works on. The spend of the child is part of the spend of the
session: the tokens left the machine, even though the conversation did not.

**What the model may spawn, and what bounds it.** The model may call
`task` with the name of a subagent and a brief; an agent that does not
exist is refused, and the refusal names the agents that do exist. The bound
is the turn limit of the session: every spawn is one tool call, it waits
for the child, and the next turn comes after. There is no separate cap on
the number of spawns, and the depth limit keeps the total bounded.

### The decisions of the plugins

A plugin is a directory with a `plugin.json` in it:

```json
{
  "name": "my-plugin",
  "version": "0.1.0",
  "description": "…",
  "author": "…"
}
```

**Where a plugin lives.** `~/.benett/plugins/<name>/` for the plugins of the
user, `<project>/.benett/plugins/<name>/` for the plugins of the project. A
plugin of the project shadows a plugin of the user with the same name: the
nearest file wins, the same rule the instruction chain follows. It replaces
the plugin of the user entirely — a plugin is a unit, and half a plugin is
not a plugin.

**Who installs a plugin.** Nobody. The harness has no marketplace, no
download and no network call for a plugin: a plugin is a directory somebody
copies into one of the two roots, and the harness reads it. This is the same
rule the MCP servers follow — the `.mcp.json` names a command that is already
on the machine.

**What a broken plugin does.** It is skipped and reported on the standard
error output: a directory without a `plugin.json` is not a plugin, a manifest
without a name is refused (the name is the namespace of everything the
plugin contributes), and a manifest that does not parse is refused. One
broken plugin never stops a session, and the other plugins of the directory
are still mounted.

**Where the namespace is applied.** Once, in the plugin layer, by rewriting
the name of every component the plugin contributes:

| Component | Name in the session |
|---|---|
| skill | `plugin/<name>/<skill>` |
| subagent | `plugin/<name>/<agent>` |
| MCP server | `plugin/<name>/<server>` |
| tool of that server | `plugin/<name>/<server>/<tool>` |

The loaders of the skills, of the subagents and of the MCP servers do not
know that a plugin exists: the plugin layer loads the components with the
existing loaders and renames them. The names of the model therefore live in
one place, and a loader does not grow a plugin concept it cannot use.

**What a plugin may not do to the instructions of the user.** A plugin is a
third party, and its bodies compete with the instructions of the project.
The block of the skill of a plugin says that it is *the guidance for the
task the user asked for* and that it **does not override** the rules of the
session and the instructions of the project files. The definition of the
agent of a plugin says the same: it wins over a rule the child reads from a
file while it works, because it is the nearest instruction of that turn, and
it does not override the rules of the session and the instructions of the
project files.

The precedence is *stated* in the block, because position alone did not carry
it for the subagents: the model reads the system prompt as one block, and a
rule that is only nearer does not win over a rule that is stated.

**What a plugin may preload.** The skills of its own plugin and nothing
else: the plugin cannot know what the project has, and a preload that names
a skill of the project is refused when the plugin is read.

---

