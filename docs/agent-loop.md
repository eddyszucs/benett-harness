# The agent loop and the system prompt

[Architecture index](ARCHITECTURE.md)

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
         │     └─ yes → partition the calls into batches (a run of
         │            consecutive concurrency-safe calls is one batch,
         │            every other call is a batch of its own); for each batch:
         │            ├─ for each call, in order:
         │            │     ├─ record the call in the transcript
         │            │     ├─ unloaded deferred tool → error, point at search_tools
         │            │     ├─ validate the args → error, PostToolUseFailure
         │            │     ├─ read-before-write gate → refused (no hook, no prompt)
         │            │     ├─ duplicate-failure gate → refused (no hook, no prompt)
         │            │     ├─ PreToolUse hook (may block)
         │            │     └─ permission.Decide(name, args)
         │            │           ├─ allow ─► run
         │            │           ├─ deny  ─► feed error back to the model
         │            │           └─ prompt─► TUI approval dialog
         │            ├─ execute the approved calls (a safe batch runs together)
         │            └─ PostToolUse / PostToolUseFailure hook, results in call order
         │
         └─► append tool results as tool-role messages
```

### The turn cap (wrap-up)

`MaxTurns` (default 25, `DefaultMaxTurns`; `agent.max_turns` or
`BENNETT_MAX_TURNS` in the configuration) counts the model round-trips of
one request, including the wrap-up turn. The cap wraps a run up instead of
cutting it off:

- **Warning turns**: `warnTurn = MaxTurns*4/5` (integer, turns 0-based). From
  turn `warnTurn` through the turn before the last, every request carries
  the budget warning in its trailing per-call block (see Context
  management) that tells the model how many turns remain
  (`MaxTurns-turn` of `MaxTurns`) and asks it to converge on the final status
  report. It is added to every such turn, not once. When `warnTurn` falls on
  the final turn (small caps such as 1, 2, 3 or 5), there is no warning turn.
  A loop configured with the `SystemPrompt` string alone keeps it as the
  first system block of the requests that carry a trailing block, while its
  other turns stay on the `System` string.
- **The final turn** (index `MaxTurns-1`) is the wrap-up: the request carries
  no tools and `WebSearch` is off (neither `toolDefinitions` nor
  `allowServerSearch` runs), and its trailing per-call block states that it
  is the final turn, the tools are disabled, and asks for a concise status
  report (done / not done / next step) with no tool calls.
- **Tool calls on the final turn** are dropped from `resp.Content` before the
  assistant message enters the conversation or the transcript, no tool from
  that turn runs, and the sink of that one call suppresses the tool-call
  events (`ToolCallStarted`/`Delta`/`Completed`) so the interface never shows
  a phantom call; text, usage and thinking still pass through. The usable
  report check is made on the filtered content before anything is stored: at
  least one text block must have non-whitespace content. When it does, the
  assistant message is appended and recorded as usual (opaque blocks beside
  the text are kept), a stop reason of `tool_use` becomes `end_turn` because
  the tool calls were dropped, the factory stop check still runs for a
  non-delegated loop (`TurnEnd`; its reminder is discarded and cannot extend
  the run), the `Stop` hooks fire, the response is returned, and a single
  notice `turn limit reached (N turns): returning the final status report`
  is emitted. In `--print` mode the report is printed and the process exits
  0; in `--format json` the stream ends with a `notice` event and the normal
  `run_finished` terminator. If there is no usable text (a tool call alone,
  an opaque block without text, whitespace-only text, an empty response, or
  a bare pause), no assistant message is appended or recorded, the run fails
  with `agent: gave up after N turns without a final answer`, and the JSON
  stream ends with `error` (exit 1).
- **No extension past the cap**: a `pause_turn` continuation or a factory
  `TurnEnd` reminder does not continue past the final turn. On a non-final
  turn both keep their existing behavior.
- **Subagents** inherit the parent's `MaxTurns`, so a child runs the same
  warning and wrap-up turns, and a notice of the child (including its
  turn-limit notice) is forwarded to the session's notice sink through the
  runner's notice path.

### Empty response retry

A non-final turn that returns neither usable text (a text block with
non-whitespace content) nor a tool call is not accepted as an answer:
whitespace-only text, an empty text block, reasoning/opaque-only content and
server-tool-only content all count as empty. `pause_turn` is not an empty
answer and continues the loop as before; a final wrap-up turn still fails
with `gave up after N turns`. The first empty response of a run emits the
notice `the model returned an empty response; retrying once`, appends a
synthetic user message (`Your previous response was empty. Please answer
now.`, plus a tool hint when tools are registered), records it as a
`user_message` event, advances `userTurns`/`BeginTurn` like a verification or
factory reminder, and continues the loop without appending or recording an
empty assistant message; the retry consumes one turn of `MaxTurns`. A second
empty response fails the run with `the provider returned an empty response`.

### Stuck-loop detection and recovery

A model that repeats a failing call unchanged burns its turn budget without
learning anything. The loop keeps a failure streak per run
(`internal/agent/stuck.go`) and refuses the duplicate once the same failure
has happened twice.

- **Fingerprint**: `sha256` hex of the tool name, the canonical arguments and
  the normalized result text, separated by NUL bytes. The canonical arguments
  are `encoding/json` of the call input map (map keys sorted; numbers as
  decoded, so the same call is consistent within a session); an argument that
  cannot be marshaled falls back to its Go representation. The result text is
  the built tool result (already redacted and bounded), with CRLF folded to LF
  and trailing whitespace trimmed.
- **Failure**: a result with `IsError` set, or a `shell` result whose trailing
  exit status line is a positive status. A non-zero shell exit is output, not
  a Go error, so it is read from the text; a missing status line (`-1`, e.g. a
  background command) is not a failure by exit.
- **Exempt tools**: `shell_output` and `agent_wait` (resolved through
  `tools.PermissionName` like the other policy checks) are polling tools whose
  repeated calls are expected: they neither count toward nor reset the streak.
- **Streak**: a success of a non-exempt tool resets the count and signature to
  zero. A failure with the same fingerprint increments the count; a different
  fingerprint starts a new count at one. The state resets at the start of every
  `run()` and when `drainSteer` delivered a steer between turns.
- **Duplicate gate**: in the gate phase, after the read-before-write gate and
  before `PreToolUse`, a call that matches the tool and canonical arguments of
  a streak of at least two is refused with
  `<tool>: duplicate call refused: the identical call has already failed twice
  (<first line of the last error>); change the arguments or the approach
  instead of repeating it`. It is an immediate refusal: no hook, permission
  question, snapshot or tool run. The report phase skips the streak update for
  that refusal, so a refusal never feeds the streak; read-before-write refusals
  are ordinary failures and do count.
- **Recovery**: when the streak reaches two in the report phase, the loop
  queues a recovery text — `Recovery: the call <tool> with the same arguments
  has now failed twice with: <first line>. Do not repeat the identical call.
  Diagnose the error, change the arguments or your approach, or use a different
  tool.` The first line is capped at 200 bytes of the redacted result and is
  sanitized to valid UTF-8 (a partial trailing rune is dropped, and invalid
  bytes inside the line are removed without losing the rest of the prefix).
  Queued recoveries are joined with a blank line, so a second trigger in the
  same report phase is never overwritten; a success resets the streak but does
  not clear a recovery already queued. After the results of the response are
  appended, the recovery is appended as a `RoleUser` message; a non-delegated
  loop increments `userTurns` and calls `BeginTurn`, and the message is
  recorded as a user_message event (no new event type). It is never injected
  on the final wrap-up turn, which runs no tools and returns before this
  point.
- **Parallel batch overrun**: the streak updates in the report phase, after a
  batch ran, so identical concurrency-safe calls in one response may all
  execute; the duplicate gate refuses starting with the next response. This is
  accepted and documented.

### The factories in the loop

The loop carries a playbook and reports what it does; it does not decide
what a playbook is worth. The seam is four calls of `internal/factories`:

- **The admission** — the text of the prompt goes to the intent matcher
  before the first request. A prompt that implies a job puts the playbook in
  the system prompt of the call that follows.
- **Every request** — the active playbooks are rendered again for every
  call, last in the trailing per-call block (after the rules, the project
  files and the body of an invoked skill, which ride there too; see
  Context management). A state trigger that fired in the middle of the
  turn reaches the call after it, and the digest window is computed from
  the calls that were made.
- **Every tool** — a call that is about to run is an observation, once the
  hooks and the permission layer allowed it and before the tool runs. A
  shell command and its exit status are observations too. A call that was
  refused did not happen, so it starts nothing.
- **The end of the turn** — the closing steps of every engaged run are
  checked against what the session observed. A run with an open step sends
  one reminder, and the loop continues the turn with it as a user message.
  A run that is complete closes, and a run at its reminder limit closes as
  incomplete and is reported.

A subagent reports the same tool and shell events to the engine of the
parent, and is never injected and never triggers: the playbook is the
parent's. Its work still counts as evidence for the parent's closing check,
which is why `factory_brief` exists.

### The verification gate

A model that edits source files and answers without running anything has not
shown that the change works. At the candidate-final branch of a non-delegated
run — the model answered with no tool call, on a turn that is not the
wrap-up — the loop checks that the edit was followed by a check:

- **What counts as an edit.** A successful call of `write_file`, `edit_file`
  or `apply_patch`, recorded in the report phase in call order, only when the
  call returned no error. Paths are classified by their lowercased
  extension: `.md`, `.markdown`, `.mdx`, `.txt`, `.rst`, `.adoc` and `.org`
  are documentation and do not start the gate; every other path, including a
  file with no extension, is source. One non-documentation path of an
  `apply_patch` is enough to mark the run as edited.
- **What counts as a check.** A successful foreground `shell` call whose
  output ends with `exit status 0` after the last recorded edit. Any command
  counts; the command line is never parsed. A background `shell` call and
  `shell_output` are not a check, and an edit after the successful shell
  resets the state. Nothing else verifies an edit.
- **What the gate does.** When the run has edited source files and has not
  verified them, it holds the candidate answer back:
  1. If `agent.verify_command` is set, the gate runs it through the
     registered `shell` tool with a bounded `timeout_ms` (60 s). It runs only
     when a permission layer is configured and, asked directly (`Decide`
     with the agent rules in context), returns `allow` without asking, the
     mode is not `plan`, and the shell tool is registered: no approver, no
     hook, no auto-review and no permission prompt ever sees this command.
     With no permission layer configured the command is skipped like a
     denial. A canceled run skips it too, instead of reporting a failed check.
     Exit status 0 marks the run verified, a notice says so, and the
     candidate answer proceeds. A failure injects a redacted user message
     with the command and its output (the output body is capped at 4 KiB;
     the header, command and footer add a few lines on top) and counts as
     one reminder. A skip (plan mode, prompt, deny, no permission layer, no
     shell tool or a canceled context) emits a notice saying why and falls
     through to the reminder. The result of the command, pass or fail, is
     also reported to the factory engine as shell evidence
     (`shell.result`), without hooks or an approver: a closing step with a
     shell result predicate can be proven by the configured check.
  2. Otherwise the gate appends one short user message naming the changed
     files (up to five, then `and N more`) and saying that no successful
     check was observed after the last edit.
  3. The gate holds an answer back at most twice (`MaxReminders`,
     `DefaultVerifyMaxReminders = 2`). When the cap is reached the answer
     proceeds.
- **Merging with the factory stop check.** The gate runs before the factory
  `TurnEnd` of the same candidate answer. When both hold the turn back, their
  texts are joined into one user message and one loop continuation, so a
  factory reminder is never consumed unseen. The message is recorded as a
  `user_message` event and advances the user-turn count and the checkpoint
  turn exactly like the factory reminder.
- **Subagents.** A delegated (subagent) loop has no gate of its own: no
  reminder and no verification command. Its successful edits and shell
  checks are reported to the tracker of the parent loop, which the child
  shares (guarded by a mutex, because background agents run concurrently
  with the parent), so the parent's gate sees the work a subagent did: a
  model cannot skip verification by delegating the edit. The text of an
  `apply_patch` is scanned for operation markers only between the
  `*** Begin Patch` and `*** End Patch` lines, anchored like the patch
  parser.
- **Bounds.** The gate never extends the run past the turn cap: the wrap-up
  turn returns before the candidate-final branch, so it runs no verification
  command and injects no reminder. The gate is off for a loop whose
  `Options.Verify` is nil; the composition root enables it unless
  `agent.verify_disabled` is set.
- **Trust.** `agent.verify_command` is a shell command, so it is a trusted
  project setting: an untrusted project's value is stripped with the agent
  warning, while a trusted project may set it (the same posture as hooks).
  `agent.verify_disabled` only takes power away, so it is OR-merged and an
  untrusted project may set it; the load reports a warning that the project
  switched the gate off, and no later layer can switch the gate back on.

### The working directory of the session

The session runs in the directory it declares. `--workdir <path>` names one;
without it the session runs in the directory it was started in. The paths are
resolved and the configuration is read **before** the move, so the
configuration of the directory the user pointed at is the one that is used,
and the move happens **before** the session is built: the tools, the shell and
the MCP servers all run where the session says it runs.

A directory that cannot be entered is an error the user sees: a session that
runs somewhere else than it says is worse than a session that does not start.
The move is not undone — the session owns the directory for as long as it
lives.

`--worktree` builds on that flow: after the working directory and its trust
decision are resolved and before `enterWorkDir` probes the configuration, the
harness creates a git worktree of the directory, makes the worktree directory
the effective working directory of the session, and continues as usual. The
session therefore reads the configuration of the checkout itself, moves into
it, and records it as its working directory. `--worktree` and an explicit
`--workdir` are refused together because the worktree is created from the
working directory. The `--worktree` value is the label of the branch
(`session` when bare). `WorktreeManager.Create` checks the directory is a git
repository with a commit, creates `benett/<slug>-<hex>` under
`~/.benett/worktrees/<project-key>/`, runs the create hooks with
`BENNETT_WORKTREE_DIR`, `BENNETT_WORKTREE_BRANCH` and `BENNETT_WORKTREE_ROOT`,
and copies the untracked files matched by the include list (ignored files
included, because the list is read with `git ls-files --others -z` and no
`--exclude-standard`). Any failure of a hook or of the copy aborts the
creation and removes the worktree and its branch. `Finish` keeps a dirty
worktree and does not run the remove hooks; a clean worktree runs the remove
hooks (a failure becomes a warning in the report), is removed, keeps its
branch when commits are ahead of the base commit, and deletes the branch when
there are none. The `Session` carries the worktree and calls `Finish` in
`Close`; `Run` prints the report on stderr after the session ends.

### Attachments and expansion order

`@`-references expand in `internal/agent/attach.go`, on the final
user-message text, immediately before the message is appended to the
conversation and recorded. Expansion runs only for a prompt the user typed
at the top level: a delegated child brief, a scheduled-loop prompt, a
factory prompt and a custom-command expansion are passed through as raw
text and keep their `@` tokens. The order is:

1. `/factory` commands, `/btw` asides, custom commands and skills are
   resolved first. A `/btw` aside returns before expansion and is never
   expanded; the body and arguments of a skill go to the system block and
   keep their `@` tokens.
2. A custom command has already expanded its shell blocks into the prompt
   text; that expanded text is passed through raw, so an `@` reference
   it carries (including one printed by a shell block) is not expanded.
3. The prompt string is tokenised on whitespace (paths with spaces are not
   supported). `@<path>[#<range>]` resolves relative to the working
   directory, accepts absolute paths as typed, and expands a leading `~/`
   to the home directory.
4. Each reference becomes a block after the prompt text block: a text
   `<file path="..." lines="...">` block (redacted, per-file 32 KiB cap with
   a line-boundary cut, 128 KiB total text budget), a directory listing
   (directories first, 200-entry cap), or an image block (PNG/JPEG/GIF/WebP
   by extension, 10 MiB cap). A failed reference is reported and skipped;
   it never fails the prompt.
5. The user message records the prompt text and every text block verbatim,
   and an image block as its placeholder. A subagent brief is not expanded:
   the child receives the raw text through `Loop.Run`, the same as a
   scheduled-loop prompt.

The parser (`ParseReferences`) is shared by the expansion and the TUI
preview line, so the two cannot drift. The TUI lists completion candidates
from a per-tab `Files` function: `git ls-files --cached --others
--exclude-standard` inside a repository, otherwise a bounded walk that skips
`.git`, `vendor` and `node_modules` (capped at 5000 paths). The session
caches the list and refreshes it in the background (stale-while-revalidate,
30 s TTL; the first call of a session computes it synchronously, after
that asking for it never spawns git on the typing path, and a refresh
that lands while the `@` token is open reaches the candidates on the next
keystroke.

### Deferred tools and `search_tools`

A server with many tools would fill the context of the model with schemas it
never reads. The tools of an MCP server are therefore **deferred** by
default: they stay registered, but their schemas are withheld from the
provider's tool definitions until the model loads them — and a call made
before loading fails with an error that points at `search_tools`. The
built-in tools stay eager; `"always_load": true` on a server in `.mcp.json`
opts its tools out of deferral.

`search_tools` (`internal/tools/search_tools.go`) is the client-side tool
that does the loading. It is always eager, self-approved, and allowed in the
plan mode, because loading a schema changes nothing on the machine. Its
arguments are `query` (required) and `limit` (default 5, clamped to 1–20).
An exact match of the wire name or the display name (`server/tool`) wins
alone; otherwise BM25 ranks the deferred tools that are not loaded yet over
their names, their descriptions and the property names and descriptions of
their schemas. Already-loaded tools are left out of the corpus, so a
repeated search does not report them again. It is in memory, rebuilt on
every search, with no network and no embeddings. The hits are marked loaded
before the result returns, so the next request carries their schemas; the
result carries the third-party notice, the name, the description and the full
schema JSON of every hit. A query with no hit says so, names the servers
that were searched and suggests a retry with a server or tool name.

The loaded state is a set on the `Loop`, sticky for the session. It is **not**
rebuilt from the transcript on resume: a resumed session starts with every
deferred tool unloaded and the model searches again. A tool removed by a
refresh of its server (§8, a `tools/list_changed` notification) is pruned
from the set on the next request.

**The catalog.** `Loop.Options.DeferredBlock` — `mcp.Manager.CatalogBlock`
and `tools.DeferredCatalog`, wired by the composition root — rides in the
trailing per-call block before every model call (`trailingTexts`), the
same pattern as `MemoryBlock`.
It has one line per not-yet-loaded deferred tool:
`server/tool —` and the first sentence of the description (third-party
notice stripped, whitespace collapsed, capped at 120 runes). Loading is not
approval: the permission prompt of an MCP tool is unchanged. A call to a
deferred tool that is not loaded fails with an error result that says the
tool exists but is not loaded and points at `search_tools` — not "unknown
tool" — and runs no `PreToolUse` hook and no permission check; like a tool
error, it fires `PostToolUseFailure`. The suggestion for an unknown name
gives the same pointer.

**Subagents.** A child receives its allowlist-filtered deferred tools in the
deferred state, plus its own `search_tools`, bound to the child's own loaded
set, when the definition allows it (an allowlist must name `search_tools`; a
deny wins) and the child has a deferred, offered tool to load; the allowlist
still decides which deferred tools the child has at all, and the child's
deferred catalog is shown only then. The parent's `search_tools` is never
inherited, and the loaded sets of parent and child are independent.

### Argument validation

`tools.ValidateArgs` (`internal/tools/validate.go`) checks the arguments of
a call against `Tool.Schema()`: `required`, `type` (`string`, `number`,
`integer`, `boolean`, `array`, `object`), `enum`, nested properties, `items`
and `additionalProperties: false` when it is declared. A schema that is
empty or unknown is a no-op — a key the validator does not understand is not
a reason to refuse a call. `additionalProperties: false` is not enforced
when the schema declares its fields only through composition keywords
(`allOf`, `anyOf`, `oneOf`, `$ref`) the validator does not read: rejecting
every key would refuse a valid call. The validator is as tolerant as the
argument helpers of the tools have always been: a null value for an
optional (non-required) argument is treated as absent, the strings `"true"`
and `"false"` satisfy a boolean argument, string enum membership is
case-insensitive and trims surrounding whitespace (matching the argument
normalization tools already apply, e.g. `loop_create`'s `kind`), and a
boolean enum member accepts the strings `"true"` and `"false"`.

The check runs after the call is recorded and before the `PreToolUse` hooks
and the permission layer: an invalid call never prompts the user and never
runs a `PreToolUse` hook. The failure is an error result `<tool>: <precise
message>` that fires `PostToolUseFailure`. A call naming no registered tool
is refused at the same gate with `unknown tool: <name>` (with a suggestion
when a close name exists), firing `PostToolUseFailure` and running no
`PreToolUse` hook and no permission check.

### Parallel batches

A tool may declare `tools.ConcurrencySafe` (`ConcurrencySafe(args) bool`);
a tool that does not implement it is sequential. The built-ins that declare
`true` are `read_file`, `read_files`, `ls`, `glob`, `grep`, `shell_output`,
`memory_read`, `web_fetch` and `web_search`. `shell` stays sequential in v1
(a known limitation). A tool of an MCP server declares `true` only when the
server's `annotations.readOnlyHint` is `true`; that is a scheduling hint
only and never a permission bypass.

For one response, consecutive safe calls form a batch and run concurrently,
bounded at 10 workers; every other call is a batch of its own. The hooks and
the permission check of a batch's calls are evaluated sequentially, in call
order, and run before that batch executes. Each call is recorded before it
runs, and the result messages come back in the order the model made the
calls.

### Context management

- Every request carries the full message list; providers that support prompt
  caching reuse the cached prefix.
- The system blocks are built once per session (the static half and the
  dynamic half) and never change between calls. Everything volatile —
  the memory recollection, the deferred-tools catalog, the compacted
  state block, an invoked skill's body, the factory injection, the
  `UserPromptSubmit` hook context and the turn-cap warnings — rides in
  one trailing text block at the very end of the request, built fresh
  per call on a request-local copy of the conversation
  (`Loop.trailingTexts`, `withTrailing`): it is never appended to the
  stored conversation or the transcript. The order inside the trailing
  block keeps the old precedence (recollection first, the turn's
  instructions last), but a change there — a todo update, a factory
  digest — rewrites only the tail of the request. The trailing block is
  marked `Content.Ephemeral`, and the Anthropic rolling cache breakpoint
  steps over ephemeral blocks to land on the last stable block before
  them, so a trailing change does not cool the cached prefix either.
- Prompt caching on the Anthropic format places one rolling `cache_control`
  breakpoint on the last markable content block of the last message (text,
  image, tool_use or tool_result); the system prompt keeps its own static
  block and the request stays within the API limit of four breakpoints. An
  explicit `Content.Cacheable` on a message block suppresses the rolling
  mark. The cache covers the prefix up to the breakpoint, so anything that
  rewrites the head of the request — micro-pruning an old tool result or
  compaction — cools the cached prefix and the next call writes it again;
  editing the tail after the breakpoint does not, and neither does a
  trailing-block change, which sits at the very end. The OpenAI format
  ignores the flag but gets the same prefix stability for its automatic
  prompt caching.
- Per-model context window from config, with a conservative default.
- The size of the context is measured, not guessed: the provider reports the
  size of the input of every call, and the counters of the cache are part of
  it.
- Reserved budget for system prompt + tool schemas + the next response:
  the compaction ceiling is the window minus a reserve of
  `max(16,000, 15% of the window)` (never below half the window), so the
  answer always has room. An explicit `agent.compaction_threshold` keeps
  its old meaning — a fraction of the window — and only an unset one
  uses the reserve rule.
- When history crosses the ceiling, **compact**: summarize the oldest
  messages into a single summary message and keep the recent tail
  verbatim — the most recent ~20,000 estimated tokens by default (an
  explicit `agent.compaction_keep_tail` message count still wins when
  one is set). The tail never starts with a tool result, and the latest
  unanswered user prompt is never summarized away.
- The measurement is anchored to the provider's report, with the growth
  since that report (the answer and tool results appended after it)
  estimated on top by the full-request estimator (`internal/provider`
  `EstimateRequestTokens`: system + messages + tool schemas). A provider
  that reports no usage falls back to that estimate as the compaction
  signal once it has been seen to report none; the first call of such a
  session still goes out uncompacted, as it always did.
- The summary call is a fork of the parent request shape — the same
  system blocks with the compaction template appended last, the same
  tool definitions, the conversation itself as the message prefix, and
  the summarization instruction (with any `/compact` focus) last. The
  identical tools are a deliberate trade: they keep the provider's
  cached prefix valid for the summary call, and nothing the summary
  call names is ever executed — the loop reads only its text, and a
  tool-only or heading-less reply earns one nudge retry before the
  compaction fails (not the session). When the fork itself overflows,
  the oldest round groups are dropped whole (at most three) and the
  call falls back to the rendered transcript with tool results clipped
  head-and-tail. A reply that begins from a previous
  `<conversation_summary>` updates it: newer history wins, resolved
  items are dropped. The summary body has any framing tags it quoted
  neutralised, so it cannot close its own `<conversation_summary>`.
- A provider rejection for size anyway (context-length, 413, media
  limit) is recovered reactively: one real compaction and retry, then a
  shrink ladder aiming at 0.85, 0.7, 0.5 and 0.35 of the rejected size —
  oldest round groups dropped whole, then oldest texts clipped, the
  newest exchange never omitted — and a classified error with the size
  breakdown when nothing fits. Auto-compaction has a circuit breaker:
  three consecutive failures, or three refills to the ceiling within
  three model responses of a compaction, stop it (the run continues
  uncompacted, the breakdown is reported once, and a manual `/compact`
  still works and resets it).
- Compaction must preserve: the user's original task, decisions made, file
  paths touched, the current plan, the verification that passed and the
  failed attempts that were abandoned. A summary that drops the active task
  is a bug. The built-in compaction prompt (`internal/prompt/templates/compaction.md.tpl`)
  asks for all of these under their own headings.
- A tool result that exceeds a size cap is truncated with a marker rather
  than silently cut.
- Old tool results are micro-pruned in memory (`internal/agent/prune.go`)
  **only under context pressure**: when the measured context is at least
  75% of the compaction ceiling (`prunePressureRatio`) and below it the
  conversation is
  left byte-identical and the cached prefix stays warm. A provider that
  reports no usage, or a model without a window, never prunes. A compaction
  clears the measured context to zero and the iteration that just compacted
  never prunes, so pruning and auto-compaction stay off until a fresh
  measured response arrives. When pruning runs, the results of the latest
  turn (after the last assistant `tool_use` message) are always kept whole;
  among the results of earlier turns, the five most recent are kept and
  older ones larger than 4096 bytes are replaced with a bounded placeholder:
  the old marker `[tool result from <tool> pruned (<n> bytes` plus one
  argument summary (path, paths, command or query, sorted keys and capped at
  160 bytes; `apply_patch` lists at most 256 files of the patch), the
  call-it-again hint, and the first and last non-empty line of the result
  (each collapsed to one line and capped at 120 bytes; a single-line result
  shows only the first line). Argument values and the result text are
  redacted with `session.Redact` before any truncation, so a credential that
  straddles a cap is replaced whole rather than cut into a fragment, and the
  final placeholder is redacted again as defence in depth. A result whose
  tool call reads a path changed by a successful `write_file`, `edit_file`
  or `apply_patch` since the last compaction summary stays whole, so an
  in-flight edit keeps the content it just read. Both sides resolve relative
  paths against the working directory (`filepath.Join` + `filepath.Abs`,
  then `filepath.Clean`, case-insensitive on Windows); a `grep` without a
  path searches the working directory and its result stays whole when a
  changed file is the grep path or lies under that directory. The transcript
  on disk is untouched.
- After the first compaction, the trailing per-call block carries a
  structured state block (`internal/agent/state.go`, rendered by
  `trailingTexts` after the
  deferred-tools catalog and before the skill and factory blocks, never for
  a subagent): the todo list (status + content, capped at 20), files changed
  (ordered, deduplicated, capped at 20 plus the count), the 5 most recently
  changed files, the live background subagents and background shell jobs
  (running first, capped at 5 each, read from their registries — never
  from the summary), the last 3
  successful foreground shell checks (exit 0), up to 5 unresolved failures
  (a later success of the same tool clears them; a non-zero shell exit
  carries the redacted capped command), the permission mode, and the git
  branch plus porcelain status lines capped at 20 rendered lines in total
  (branch + status + truncation marker). Every entry is redacted and capped
  at 160 bytes, and the whole block including the separator `trailingTexts`
  prepends stays within 4096 bytes; a truncated block still closes with
  `</session_state>`. Tool identity in the tracker is the wire tool name the
  model called (`call.Name`), the one identity the transcript carries back
  on resume, so live and restored sessions key failures and successes the
  same way. The state is session-scoped, not reset by a compaction; it is
  rebuilt from the messages on resume, where a compaction summary is
  recognised only when the head user message carries the full framing
  (opening tag, framing sentence and closing tag). `Reset` clears the state
  tracker, the measured context, the last-compaction baseline and the git
  cache, so a rewind to before a compaction starts uncompacted again. The
  git state is read at most once per `Run` under one shared 2s timeout with
  a 64 KiB read cap, CRLF normalized, skipped silently outside a repository,
  never per request. The block rides in the trailing per-call block at the
  end of the request, so a state change rewrites only that tail and the
  cached prefix before it stays warm; it is deterministic with no
  timestamps, so unchanged state renders byte-identical text - only a
  change of state changes the block.
- Resume limitation and subagent limitation: the tracker behind the state
  block is rebuilt from the messages of the restored session (tool calls and
  results), so it knows the files, checks and failures recorded after the
  compaction; details of the pre-compaction work come from the summary,
  which is why the summary prompt asks for the verification and the failed
  attempts. A subagent loop is delegated and keeps its own tracker: the
  parent's Files changed list does not include files changed only by a
  subagent.

### The system prompt

The system prompt is a Go template, rendered with the environment of the
session. It has three parts:

1. **The rules** — the section structure of the built-in template
   (`<critical_rules>`, `<communication_style>`, `<code_references>`,
   `<workflow>`, `<decision_making>`, `<editing_files>`,
   `<task_completion>`, `<error_handling>`, `<testing>`, `<tool_usage>`,
   `<proactiveness>`, `<final_answers>`).
2. **The project instructions** — one `<file path="...">` tag per file of
   the instruction chain, in the `<project_context>` section, and the global
   files of the user in `<user_preferences>`. The files are not concatenated
   into one blob: the model has to be able to tell which rule came from
   where.
3. **The environment** — the `<env>` block: working directory, workspace
   root, whether the directory is a repository, the branch, the platform,
   the date and the status of the working tree.

The user may replace the template: `~/.benett/prompts/system.md`, or
`--prompt <file>` for one run. The replacement is a template too and gets
the same data.

The template carries a split marker:

```
<!-- benett:split -->
```

Everything before the marker is the same from session to session and is
sent as a cacheable block; everything after it is rendered again for every
session. The Anthropic client turns that block into a `cache_control`
breakpoint, so the rules and the project instructions are read once and
then served from the cache. The conversation carries a rolling breakpoint
of its own (see Context management). The OpenAI format has no cache control,
so the blocks are sent as one system message there.

The cache lifetime defaults to five minutes: the request carries no `ttl`
field, byte-identical to the requests sent before TTL selection existed. A
model declared with `cache_ttl: "1h"` sends `ttl: "1h"` on every breakpoint
of the request and the `anthropic-beta: extended-cache-ttl-2025-04-11`
header. The beta header follows the resolved policy of the request and is
passed to the HTTP call as a parameter rather than kept on the client,
because one client serves concurrent calls. A provider with
`cache_control: false` receives no `cache_control` block at all (system and
conversation) and no beta header, for a gateway that rejects the field.

---

