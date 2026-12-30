# Sessions

[Architecture index](ARCHITECTURE.md)

## 7. Sessions

- One JSONL transcript per session under `~/.benett/sessions/<id>.jsonl`.
- Events: `session_start`, `user_message`, `assistant_message`, `tool_call`,
  `tool_result`, `compaction`, `skill_invocation`, `session_end`,
  `session_metadata` (`internal/session/library.go`) and `model_switch`
  (`ModelSwitchInfo{Model, Effort}`). `session_metadata` carries the library
  state of a session — its name, whether it is archived, whether it is
  pinned — and the resume rebuild (`Transcript.Messages`, `Transcript.Usage`)
  ignores it: it changes the library entry and not what the model saw.
  `model_switch` is written after every mid-session model or effort change;
  it is not a conversation event (the messages and usage are identical with
  or without it, the live rewind fold keeps it, and exports keep it as
  informational).
- Resume precedence for the model: `--model` flag > `BENNETT_MODEL` > last
  `model_switch` in the transcript > config model. The recorded effort has
  no other source and is always restored from the last `model_switch`.
- Resume: `benett --resume <id-or-name>` rebuilds the context from the
  transcript. A value that is not a session id is resolved as a case-
  insensitive session name (`Store.FindByNameOrID`); an unknown or ambiguous
  name fails the run loudly.
- The library (`Store.ListSummaries`, `GetSummary`, `Rename`, `SetArchived`,
  `SetPinned`, `Delete`) reads each transcript in one streaming scan and
  collects a `Summary`: effective name, title (the first block of the first
  user message, cut at 80 runes), last recorded model and working directory,
  transcript modification time, message count, archived and pinned. Search
  matches the name, the title and every user block, case-insensitively. A
  corrupt tail stops the scan and keeps the readable prefix; a transcript
  that cannot be read is skipped in a listing and is an error when asked for
  by name. Mutations append a metadata event with the next sequence number
  and never rewrite the transcript; they are refused while the session is
  live (its `.lock` file exists). Deleting removes the transcript only; the
  remembered markers (`last-session`, per-directory) self-heal because they
  check that the transcript still exists.
- Compaction rewrites the transcript with a summary event so a resumed session
  has the same context as a live one.
- Transcript writes are redacted on a best-effort basis: the high-signal
  credential shapes, complete PEM blocks and environment-style API keys are
  removed, but redaction is not a proof that no secret can ever be stored.
  Tool output is also redacted before it reaches the model.

### The transcript

One JSON object per line, appended and flushed after every event. A session
that is killed keeps the work that came before the kill, because the events
that were written are the work that was done.

The identifier of a session is its timestamp and a short random suffix:
`20261122-153000-a3f1`. It is readable, it sorts chronologically, and the
suffix keeps two sessions started in the same second apart. The store draws
the identifier again when it is taken, so a session never overwrites the
transcript of another one.

A resumed session continues its own file: the history of a conversation stays
in one place, and the `session_start` event of the resumed part says that the
session continues (`"resumed": true`) instead of pretending to begin again.
The system prompt is rebuilt for the current session — a resumed session gets
a fresh prompt and the restored history, because the prompt belongs to the
session and not to the transcript.

A bare `--resume` resumes the most recent session. "Most recent" is the
session the store opened last, and the store writes that answer down: two
sessions started in the same second can carry the same timestamp, and the
answer would be a coin flip. The newest transcript is the fallback for a
store that remembers nothing.

### A transcript that was cut short

A session that dies in the middle of a write leaves a partial line at the end
of the file. The reader drops it and reads the events before it: the work
that was finished is kept, the work that was not is lost. A line in the
middle of the file that does not parse is corruption, and it is an error: a
transcript with a hole in it is not a transcript.

The rebuild drops the half exchanges as well. A tool call without its result,
or a result without its call, is something the model never saw, and sending
it back is a request the API rejects. The resumed session starts from the
last complete exchange.

### Secrets

Everything the transcript stores is redacted on the way in: the arguments of
a tool call, the output of a tool, the text of a message and the summary of a
compaction. The patterns are the shapes of a credential — the keys of the
providers, the tokens of the forges, the access keys of the clouds — because
the shapes the repository refuses to publish are the shapes a transcript
refuses to keep. The list is deliberately high-signal, so an ordinary
sentence that talks about keys is not mangled. A secret that reaches a
transcript through the output of a tool is as much a secret as one that
reaches it through an argument.

### The transcripts do not pile up

The store keeps a hundred transcripts, the default, and removes the oldest
ones when there are more. The count is a setting of the user:

```json
{
  "sessions": {
    "max_count": 100
  }
}
```

A negative value keeps every transcript. The session that is open is never
removed, and the number of removed transcripts is reported on the standard
error output: deleting the memory of a session is not something that
happens quietly.

Archived and pinned sessions are exempt from the prune. They are never
removed and they do not take one of the slots that `max_count` keeps, so
archiving a session cannot cost it its transcript and pinning it keeps it
out of the oldest-first order entirely. A transcript that cannot be scanned
is not deleted either: broken and forgotten are different facts.

### The session library and the picker

`benett sessions [list|search|show|rename|archive|unarchive|pin|unpin|delete]`
(`internal/app/sessions.go`) is the library on the command line, over the
same store. `--all` includes archived sessions in a listing and `--json`
prints the summaries as JSON; both belong to the subcommand only. Usage
errors wrap `app.ErrSessionsUsage` and the command exits 2; operational
errors (a live session that cannot be deleted, an unknown name) exit 1.
The subcommand is dispatched only when the first positional argument is
`sessions` and `--print` is not set: `--print "sessions list"` stays a task.

`/sessions [query]` in the TUI (`internal/tui/sessions.go`) opens a modal
that lists the recent sessions newest first across projects, marks the
session of the active tab `(current)`, sessions open in a tab `[tab N]`,
pins `[pin]` and archived `[archived]` (dimmed, so they can be
unarchived), and filters live as the query is typed. Printable keys edit
the filter; the actions use ctrl keys (`ctrl+r` rename, `ctrl+a` archive,
`ctrl+p` pin, `ctrl+d` delete with a y/n confirmation); `enter` switches to
the tab of a session that is already open or opens one that is not, and
`esc` closes. The picker does not run the agent loop and adds nothing to
the conversation or the transcript. Choosing a session that is not a tab
calls `tui.Options.OpenSession`, implemented in `internal/app/tabs.go`:
the opener resolves the session's recorded working directory, takes the
trust decision for that project from the user trust store alone (the
explicit `--trust-project` of the command line belongs to the directory
named there and is never applied to a picked project), builds the session
with the same machinery as `--resume <id>` and returns an `OpenedSession`
with its own loop, plan approver, history, notices, runtime-notice channel
and an idempotent `Close`. A failure keeps the picker open with the error
in its status line. `app.Run` runs the interface once: it builds the
initial session, passes the opener to `tui.Run`, and closes every opened
session when the interface returns.

### Forking a session

`Store.Fork(id, atUserMessage)` (`internal/session/library.go`) copies the
conversation of a session up to a branch point into a new transcript and
leaves the source file untouched (it is opened read-only and may be live).
`atUserMessage` is the 1-based index of the first user message the fork
excludes: everything before it is copied. Zero means the end of the
session (every event is copied), and the recorded
`forked_at_user_message` is then the source's user-message count plus one.
A negative index or one past the last user message is an error naming the
count. The fork's first event is its own `session_start` (sequence 1)
carrying the source's model, working directory and version plus
`forked_from` and `forked_at_user_message`; the copied events follow,
renumbered sequentially from 2. The source's `session_start`,
`session_end` and `session_metadata` events are excluded: the fork has its
own start and begins unnamed, unarchived and unpinned, so a name lookup
stays unambiguous. Usage, compaction, tool and skill events are copied
verbatim. Re-encoding is safe because the source was redacted when it was
written and the writer redacts every event again.

The boundary is a user-message event, so it never splits a tool call from
its result in a healthy transcript: a user prompt is only written after
the turn before it finished. A source that was cut short by a crash is
read with the same tolerance as a resume (the partial tail is dropped), and
any half exchange it carried is dropped by the existing sanitize step when
the fork rebuilds. The new transcript is written under a fresh id with
`O_EXCL` and its own lock; any failure while writing removes the partial
file and releases the lock, the source is never modified, and
`Remember`/`RememberFor` point at the fork like `Create`. `ForkPoints(id)`
streams the user messages of a session (readable while it is live) into
`ForkPoint{Index, Seq, Text, Time}` entries with the first block truncated
like a summary title, for the picker.

`benett sessions fork <id-or-name> [at]` resolves the target by id or name
and prints `forked <source> -> <new-id>` (or a JSON object with
`forked_from`, `id`, `at_user_message`). `benett --fork [id-or-name]`
resolves the source like `--resume` (id or name; bare means the most recent
session for the working directory), reads a named source's recorded working
directory before the configuration probe (the same rule as resume), forks
from the end only after `enterWorkDir`'s configuration probe has passed,
and then resumes the new session through the normal path. `--fork` with
`--resume` is refused with exit 2 at the command and is an error in `app.Run`
and `app.Build` too.

`/fork` in the TUI (`internal/tui/fork.go`) opens a picker of the active
tab's fork points plus an end entry, defaulting to the most recent prompt
(or the end entry when there are none). Up/down and pgup/pgdn move; `enter`
calls `Store.Fork` and opens the result as a new active tab through
`Options.OpenSession` (`appendOpenedTab`), leaving the original session and
tab untouched; `esc` closes without forking; a store, opener or nil-opener
failure stays in the modal's status line. The builtin shadows a skill named
`fork` in the prompt hint. A fork copies the conversation only: files on
disk are not rolled back, which the modal footer, the help overlay, the
README and the `--fork` flag help all state.

### Exporting and importing a session

`Store.Export(id, ExportOptions)` and `Store.Import(data, workDir)`
(`internal/session/export.go`) take a session off the machine and bring it
back. An `Export` is a typed document (`format: "benett-session-export"`,
`version: 1`, `source`, `events`). The source carries the session id, the
effective metadata name, model, recorded workdir, harness version and
`forked_from`; the events are the kept ones (`session_start`,
`session_end` and `session_metadata` are dropped; tool calls and results
are dropped when `IncludeTools` is false) with their payloads passed
through `redactEvent` again. Redaction happens in `Export`, a single
point; `Export.Markdown` renders the already-redacted document and does
no redaction of its own. `Export.JSON` is indented, deterministic JSON and
`Export.Markdown` uses dynamic-length code fences (one backtick longer
than the longest run in the content, at least three) so content cannot
break out of a fence. The Markdown header carries the note "Scrubbed for
known credential patterns (best-effort redaction)": this is the honest
scope, as redaction is best-effort and never a guarantee.

`Import` refuses documents larger than 64 MiB, requires the exact format
tag and version 1 (a different version is an error naming it), and treats
the file as untrusted: session events are skipped defensively and every
event goes through `redactEvent` again. It resolves the workdir to the
source's recorded directory when that directory exists on this machine and
to `workDir` (the importer's directory) when it does not. It writes the
new transcript like a fork: a fresh id, a lock, `O_EXCL`, a new
`session_start` (sequence 1) carrying the source model, resolved workdir
and source harness version, the kept events renumbered from 2, the
partial file removed and the lock released on any failure, and
`Remember`/`RememberFor` updated. When the source has a name it is
applied through `Rename` as a metadata event. A JSON export round-trips
the conversation; Markdown is a one-way reading format. Transcripts store
text blocks only (no reasoning/thinking blocks exist to include), so the
export choice is whether tool calls are included, not reasoning.

`benett sessions export <id-or-name>` writes Markdown to stdout by default
and JSON with `--json`; `--out <file>` writes the document (mode 0600) and
prints `wrote <path> (<n> bytes)`; `--no-tools` drops the tool exchanges.
`benett sessions import <file>` reads the file, imports it and prints
`imported <file> -> <new-id>`. `--out` and `--no-tools` are refused (exit
2) outside `sessions export`, and `--format` still belongs to `--print`
alone. The flags travel in `app.SessionsOptions` to `RunSessions`.

`/export` in the TUI (`internal/tui/export.go`) opens a dialog for the
active tab's session, with the same running guard and nil-store note as
`/fork`. Keys: `m` Markdown, `j` JSON, `t` tools on/off, `c` clipboard,
`f` file (enters path editing: printable keys edit the path, backspace
deletes, `enter` writes relative to the tab's workdir with mode 0600,
`esc` leaves the path field); `enter` exports to the clipboard via
`copyText`, `esc` closes the dialog. Results and failures stay in the
modal's status line, the footer carries "scrubbed for known credential
patterns", and the builtin shadows a skill named `export` in the prompt
hint.

### Rewind, undo and checkpoints

`internal/session/snapshot.go` holds the snapshot store: a `Checkpointer`
bound to `(snapshotsDir, sessionID, workDir)`. The layout under
`<paths.SnapshotsDir()>` (`~/.benett/snapshots`) is
`blobs/<sha256hex>` for content-addressed file contents,
`sessions/<sessionID>/cp-<turn>.json` for the 1-based prompt checkpoints
(`{turn, files:[{path (absolute), existed, blob, skipped}]}`) and
`sessions/<sessionID>/redo-<key>.json` for the state captured before a file
restore. `BeginTurn`/`EndTurn` bracket a prompt; the edit tools call the
`tools.WithSnapshotHook` hook with absolute target paths after their own
validation and before the first byte changes, and a failing hook aborts the
tool with no mutation. `SnapshotPaths` captures the first state of a path in
the turn, dedupes blobs by SHA-256, caps a file at 8 MiB (a larger or
non-regular file is recorded `skipped`), confines paths to the working
directory (a path outside is skipped silently), and rewrites the checkpoint
atomically on every call so a crash mid-turn keeps a partial checkpoint.
`RestoreTo(targetTurn)` applies the checkpoints with `turn > targetTurn`
newest first: an entry that did not exist is removed, one that existed is
written back with mode 0o644 (the original mode is not kept), a missing
blob is an error naming the path while the other entries still restore, and
the errors are joined. `CaptureRedoState`/`RestoreRedo` handle redo files;
`AffectedPaths(targetTurn)` lists the files of the checkpoints newer than
the target for the redo capture. `EndTurn` prunes beyond
`DefaultKeepCheckpoints` (100) and garbage-collects blobs no checkpoint of
any session in the directory refers to (the blob store is shared by
sessions, so the GC scans every session directory, not only its own). The
checkpointer holds a mutex because a subagent's tools run on the child
goroutine during the parent's turn and share the hook.

The loop owns the turn numbering: `Loop` counts user prompts (`userTurns`,
seeded on resume from the live `user_message` events — a compaction summary
is not a prompt — and incremented for every user message it records,
including a factory reminder), calls `Checkpointer.BeginTurn` before the
prompt is recorded and `EndTurn` in a defer when `Run` returns. A delegated
loop never begins a turn: the tools of a subagent are the session's tool
instances, so their edits snapshot into the parent's turn.

A rewind is an append-only event: `EventRewind` (`rewind`) carries
`RewindInfo{TargetSeq, TargetUserIndex, Scope, RedoCheckpoint}` and
`EventRewindRedo` (`rewind_redo`) carries the same payload with the key of
the redo checkpoint. `Scope` is `both`, `conversation` or `code`. The one
fold that decides what is live is `session.LiveEvents(events)`: a
conversation-scope rewind hides the conversation events with
`Seq > TargetSeq` (a `code` rewind hides nothing) and a redo re-appends the
hidden tail, but only directly after its rewind — a conversation event
appended in between makes the redo stale and the fold ignores it, because a
transcript is a file a user can edit. Metadata and session events apply
regardless of the rewind position, and the rewind/redo control events
themselves are not part of the live list. `CanRedo(events)` reports
whether the last rewind is still redoable. Every projection — `Messages`,
`Usage`, `ContextTokens`, `InvokedSkills`, `TodoCalls`, `WorkDir`, the
streaming library scan (summary title, message count, search), `ForkPoints`,
`Fork` and `Export` — folds through `LiveEvents` (the streaming scans carry
a small live slice with the same rules). `Export` leaves the rewind control
events out, because their `TargetSeq` refers to the numbering of the source
transcript.

There are two paths to a rollback. The live path (`internal/app/rewind.go`,
`Session.Undo`, `Redo`, `RewindTo`) serves the TUI tabs: it reopens the
transcript to predict the next sequence number (the redo key is
`strconv.Itoa(lastSeq+1)`, the sequence the rewind event will carry),
captures the redo state of the affected paths, restores the files, appends
the rewind event through `Loop.AppendEvent` (the writer owns the sequence
numbers), reloads `LiveEvents` and rebuilds the loop (Reset + Restore from
the live transcript, `SetUserTurns`) when the scope touches the
conversation. The factory ledger is historical and is not rolled back. The
offline path (`benett sessions undo|redo|rewind`, `offlineUndo`,
`offlineRedo`, `offlineRewind`) serves the CLI: it refuses a live session
(`Store.CheckNotLive`, the lock file), appends the event with
`Store.AppendEvent` (checkMutable + next sequence + `O_APPEND` + Sync,
mirroring `appendMetadata`), and restores files through a standalone
checkpointer built from the session's recorded `WorkDir()` (empty is an
error). Both paths return to before prompt N with `TargetSeq` set to the
sequence just before the turn's first event, hiding a skill invocation
recorded just before the user message with its prompt. The TUI
(`internal/tui/rewind.go`) wires `Options.Undo/Redo/RewindTo` /
`OpenedSession` fields on each tab, replaces the conversation with the live
events on a conversation scope, prefills the undone prompt on `/undo`,
refuses all three while a request is running, and states the shell-edit
limit in the picker footer and the help overlay.

### The diff review service

`internal/app/diff.go` computes a `DiffView` for one of five scopes
(`uncommitted`, `committed`, `base`, `all`, `last-turn`). The data types
live in `internal/tui/diff.go` and are aliased in `internal/app/diff.go`,
the same shape as `RewindResult`, because the interface may not import the
composition root. `computeDiff(ctx, workDir, sessionID, snapshotsDir,
scope)` is a pure function of its inputs: `git rev-parse --git-dir` failing
returns `DiffView{NotGit: true}` (a fact for the interface, not an error),
git failures are wrapped with the stderr trimmed to 500 characters, and
`git diff` is called with `--no-color --no-ext-diff` and
`core.quotepath=false`.

The scopes are deliberately distinct and named honestly:

- `uncommitted` = `git diff HEAD` (or the empty tree when the repository
  has no commit yet) plus the untracked files.
- `committed` = `git diff <baseRef>..HEAD`.
- `base` = `git diff <merge-base(HEAD, baseRef)>`: committed plus
  uncommitted tracked changes, without untracked files.
- `all` = the `base` scope plus the untracked files. `base` and `all`
  differ only by the untracked section.
- `last-turn` = the latest `cp-<n>.json` checkpoint of the session
  (`Checkpointer.LatestCheckpoint`, `ReadBlob`): before is the blob (or
  absent), after is the file on disk now (or absent), diffed with two temp
  files in one `os.MkdirTemp` directory and `git diff --no-index`; a
  skipped checkpoint entry becomes a `FileDiff` with `Truncated` and a
  `Note`. No checkpoint sets `NoCheckpoint` and the UI/CLI print the
  shell-edit caveat.

The base ref resolves as: upstream of the current branch
(`@{u}`) -> `origin/HEAD` -> local `main` -> `master`; unresolved is an
error listing what was tried. The merge-base is `git merge-base HEAD
<baseRef>`. Untracked files come from `git ls-files --others
--exclude-standard -z` (already sorted by git), each diffed against
`/dev/null`; an untracked file above 256 KiB is an `UntrackedTooLarge`
placeholder. One unified-diff parser feeds every scope (all chunks share
one builder, so the caps span them): `diff --git`, `---`/`+++` with
`/dev/null` -> added/deleted, `new file mode`/`deleted file mode`,
`Binary files ... differ` -> `Binary`, `@@` hunks, and
`\ No newline at end of file` stored as a line of kind `'\\'`.

The caps are constants in the file and set `Truncated`:

- per file: 400 lines including hunk headers; the dropped lines are
  counted in `LinesDropped` and `FileDiff.Truncated` is set;
- per view: 200 files and 512 KiB of parsed lines; hitting either sets
  `DiffView.Truncated` and stops adding to the view.

`DiffView.RenderText` walks the parsed structures (it does not pretend to
reproduce git's exact output) and prints `diff --git` headers, hunk headers,
prefixed lines, and an explicit marker per binary, oversized, truncated or
skipped file plus a view-level truncation line. `RunDiff(out, workDir,
scope)` is the CLI entry: unknown scope wraps `ErrDiffUsage` (exit 2), a
non-repository returns an error naming the working directory (exit 1), and
`last-turn` picks the most recent session for the working directory via
`Store.LatestFor`. `Session.Diff(scope)` wires the same computation to the
session's working directory, identifier and `SnapshotsDir()`; the
composition root passes it as `Options.Diff` / `OpenedSession.Diff`, and
each tab carries its own `diffFn`.

`cmd/benett` dispatches the positional `diff` only when `--print` is not
set (same rule as `sessions`); `--scope` is rejected with exit 2 anywhere
else, and `diff` takes no positional arguments. `--format` with `diff` is
exit 2.

The viewer (`internal/tui/diff.go`) is a modal overlay sized to the
available conversation height: the title line carries scope, base ref,
counts and mode; the file header carries `i/n [x] path (status)`; the body
is the current file's rows, hard-truncated to the inner width so no row
wraps (split columns are each truncated and padded). Keys: `s` cycles
`uncommitted -> committed -> base -> all -> last-turn`, `1`..`5` select a
scope directly (a reload resets the selection; a failed reload stays in the
status line and keeps the previous view), `[`/`]` move between files
(skipping reviewed files while any is unreviewed), `up`/`down`/`pgup`/`pgdn`
scroll, `n`/`N` jump between hunk headers, `v` toggles split/unified, `r`
or space toggles reviewed, `esc` closes. The footer lists the keys, the
last-turn shell caveat and the view truncation note. `NotGit` renders as an
explanation, not an error dump. The `/diff` builtin is offered by the
prompt hint and shadows a skill named `diff`, like the other builtins.

### Tabs, event routing and working directories

A tab (`internal/tui/tabs.go`) is one live session: its loop, conversation,
prompt, scroll and render cache, running flag and cancel function, token
counters, approval/plan/side modal state, unread and needs-input markers,
and its session-scoped display and tool wiring. The model holds the ordered
list of tabs and embeds the active tab, so the code of the session addresses
the active tab directly while the others keep their own state. The active
tab's prompt is the only one focused; switching tabs blurs the old prompt,
clears the new tab's unread mark, and shows a pending modal of that tab if
it has one.

Every tab has its own event sink, approver and plan approver. The approver
stamps each request with the tab identity before sending it to the Bubble
Tea program, and each tab has its own event reader that tags every sink
event with the tab that produced it. A foreground event updates the active
tab exactly as a single-session model did. A background event updates that
tab's conversation and state silently; a finished run or a failure on a
background tab sets `unread`; an approval or plan request on a background
tab is stored on that tab (its tool goroutine keeps waiting) and sets
`needsInput`; the modal appears when the tab is activated. The stale
request refusal and the "no program running" error are per tab. Closing a
tab cancels its run, closes its sink, waits for its goroutine, calls the
session's `Close`, and activates the next or previous tab; closing the last
tab quits, and `app.Run` closes the sessions the opener built.

The tab bar renders above the status bar whenever there is a tab and there
is room for at least one conversation line (it is dropped at very small
heights like the hint and the task panel). Titles are cut at the end; when
the tabs overflow the terminal width the window starts at the first tab
that still lets the active tab fit, so the active tab is always shown.
Sessions are not reopened as tabs on startup: tabs are runtime-only.

The working directory is a property of the session, not of the process.
The audit found four tools or paths that resolved against the process
directory: the shell tool's foreground and background commands did not set
`Cmd.Dir` (`internal/tools/shell.go`, `internal/tools/shell_background.go`),
and `read_file`, `read_files`, `ls`, `glob` and `grep` opened relative paths
as given (`internal/tools/fs.go`, `internal/tools/read_files.go`). The write
tools already resolved through the session's workspace resolver. Every
built-in tool now receives `WithWorkDir` from the session's canonical
working directory: the shell sets `Cmd.Dir` and the file tools resolve a
relative path against that directory (the write tools keep the resolver and
fall back to it). Hook commands also set their `Cmd.Dir` to the session's
working directory when it exists. Permission decisions already resolved
against the session's policy workdir and workspace resolver. The process
chdir in `enterWorkDir` remains for the foreground session, but no tool
correctness depends on it.

### The rebuild is exact

The message list of a resumed session is the message list the live session
had, message for message and block for block. The tool calls and their
results are part of it, because they are part of what the model saw.

One decision makes it exact rather than nearly exact: the assistant turn is
stored in the canonical order — the text first, then the tool calls — and
the live conversation uses the same order. A model that emits a tool call
before its prose does not change the order of the turn, so a resumed session
is the same conversation and not a similar one.

### Compaction

The context is measured, never guessed: the provider reports the size of the
input of every call, and that number is the size of the context. The
counters of the cache are part of it — the Anthropic format counts the
tokens that were read from the cache apart from the input tokens, so a
session whose prefix is cached is not an empty one.

The compaction fires when the context crosses the ceiling of the model:
the window minus a reserve of the larger of 16,000 tokens and 15% of the
window by default, or an explicit fraction when `agent.compaction_threshold`
is set (that configuration key keeps its old meaning). The provider's
measurement is the anchor, with the growth since it estimated on top; a
provider that reports no usage is measured by the local full-request
estimate instead, once it has been seen to report none. The summary call
is a fork of the parent request — same system blocks and tool
definitions, the conversation as its prefix, the compaction instruction
last — and it **executes no tool**: only its text is read, and a reply
that is only a tool call, or that misses a required heading, earns one
nudge retry before the compaction fails. The summary replaces the
messages it summarizes. The tail is kept verbatim — the most recent
~20,000 estimated tokens by default, or an explicit
`agent.compaction_keep_tail` message count when one is set — and it never
starts with the result of a tool: the call that produced it would be in
the head, and a result without its call is a request the API rejects. The
latest unanswered user prompt is never summarized away. The project
instructions need no restoration after a compaction: they ride in the
system blocks, which are built once per session and are not part of the
conversation the summary replaces. A request a provider nevertheless
rejects for size is compacted and retried, then shrunk along a ladder
(0.85, 0.7, 0.5, 0.35 of the rejected size, oldest groups first, the
newest exchange never omitted); repeated failures trip a circuit breaker
that stops auto-compaction and reports the size breakdown instead of
spiralling, while a manual `/compact` keeps working and resets it.

The summary is a record, not a turn: it enters the conversation as a user
message, it is not an answer of the model, and it is recorded as a
`compaction` event so that a resumed session has the same context as a live
one. The prompt of the summarization call asks for the user's original task,
the decisions that were made, the paths that were touched, the current plan,
the verification that passed and the failed attempts that were abandoned. A
summary that drops the active task is a bug, not a compromise.

A compaction replaces the conversation, so the measured context is reset to
zero and the next call measures it again; `Transcript.ContextTokens` reports
zero after a compaction event the same way. The growth guard baseline is the
pre-compaction measurement for a live loop; a resumed compacted
conversation, which only has the post-compaction transcript, records the
baseline as unknown (`-1`) and establishes it on its first measured call, so
it never immediately re-summarizes the summary. The iteration that compacted
does not prune; every later request of a compacted session also carries the
structured state block in its system prompt (see Context management): the
todo list, files changed, the most recently changed files, the live
background subagents and background shell jobs, the last successful checks,
unresolved failures, the permission mode and the git state. The block is request-only and never
enters the transcript, so the transcript format is unchanged; on resume the
tracker is rebuilt from the restored messages and the block returns once the
restored conversation begins with a fully framed compaction summary.

The spend of a session is the sum of the whole input and the output of every
call, the summarization call included.

`/compact [focus]` (and the exact `/compact` prompt through `Run`) asks for
the same compaction on demand, whether or not the ceiling has been reached.
The words after the command are the focus: they reach the summarization
instruction as a preservation priority above everything else. It shares
`compactNow` in `internal/agent/compact.go` with the automatic trigger: the
PreCompact and PostCompact hooks see `trigger: "manual"` instead of `"auto"`,
a PreCompact refusal is surfaced as `ErrCompactionSkipped` (the automatic path
keeps its notice and continues), and a conversation no longer than the kept
tail is a no-op that does not call the summarizer. `Loop.Compact` (and
`Loop.CompactWithFocus`) takes the running slot of the loop; the fallback
inside `Run` already holds it and calls the unlocked helper directly.

In a headless run, `/context` answers with the estimated size breakdown —
system, tool definitions, messages, and the largest tool results by name —
and the same breakdown is what the circuit breaker reports. In the
interactive interface `/context` stays the context-window picker, which is
handled before a prompt reaches the loop.

### The configuration of a session

```json
{
  "agent": {
    "compaction_threshold": 0.7,
    "compaction_keep_tail": 10,
    "verify_command": "go test ./...",
    "verify_disabled": false
  }
}
```

- `compaction_threshold` is the fraction of the context window that triggers
  a compaction, when set. Zero means the reserve rule: the window minus
  max(16,000, 15% of the window), never below half the window.
- `compaction_keep_tail` is the number of messages that are kept verbatim
  after a compaction, when set. Zero means a token budget: the most recent
  ~20,000 estimated tokens.
- `verify_command` is the check the verification gate (§3) runs when source
  files were edited and no successful check followed the last edit. Empty
  keeps the gate to reminders. A trusted project may set it; an untrusted
  project's value is stripped with the agent warning.
- `verify_disabled` switches the verification gate off. It is OR-merged, so
  an untrusted project may switch it off too (the load reports a warning that
  the project switched the gate off) and no later layer can switch it back
  on.

The window of the model comes from the configuration as well, under the
provider that serves it:

```json
{
  "providers": {
    "minimax": {
      "models": {
        "MiniMax-M3.1-Flash": { "context_window": 1000000 }
      }
    }
  }
}
```

Prompt caching and the optional cache prices are declared per provider and
model:

```json
{
  "providers": {
    "anthropic": {
      "cache_control": true,
      "models": {
        "claude-sonnet-4-6": {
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

- `cache_control` is a provider switch: unset means on, `false` opts out of
  every prompt-cache breakpoint of that provider (for a gateway that rejects
  `cache_control`), and a higher layer that sets it wins over a lower one.
- `cache_ttl` is a model setting: `""` or `"5m"` is the default five-minute
  cache, `"1h"` the extended lifetime; any other value fails the load. A
  higher layer that omits it inherits the lower one.
- `price_cache_read_per_mtok` and `price_cache_write_per_mtok` are optional
  cache prices in dollars per million tokens; zero or negative means unset
  and falls back to the input rate. The write price is a single rate and
  does not distinguish the five-minute and one-hour TTLs.

The web tools have their own section:

```json
{
  "web": {
    "fetch": {
      "timeout_ms": 30000,
      "max_bytes": 2000000,
      "max_text_bytes": 100000
    },
    "search": {
      "provider": "brave",
      "api_key_env": "BRAVE_SEARCH_API_KEY",
      "base_url": "https://api.search.brave.com/res/v1/web/search",
      "max_results": 5,
      "timeout_ms": 15000
    }
  }
}
```

- `timeout_ms` is how long the call may take, `max_bytes` is how many bytes of
  the response are read and `max_text_bytes` is how many characters of the
  page reach the model. Zero means the built-in default.
- `api_key_env` names the environment variable that holds the key of the
  search engine. The key itself is never stored in the configuration file,
  the way the keys of the providers are not.
- `provider` names the search engine. `brave` is the only one today.
- `api_key_env` and `base_url` are user settings: a project configuration
  never supplies them, trusted or not, so a repository cannot point the
  harness search at an endpoint of its choosing or choose the variable its
  key is read from. `provider`, `max_results` and `timeout_ms` still merge
  from a trusted project. Move a project's `base_url`/`api_key_env` to
  `~/.benett/config.json` or a user profile; neither has an environment
  override, and the key value is read from the environment variable named by
  the user-configured `api_key_env` (default `BRAVE_SEARCH_API_KEY`).

Which search a session uses is decided per provider:

```json
{
  "providers": {
    "minimax": { "web_search": "provider" },
    "openrouter": { "web_search": "harness" }
  }
}
```

`provider` is the search the provider runs on its own servers, `harness` is
the search of this harness, and an empty value lets the session decide: the
search of the provider when the provider has one — the Anthropic API and
MiniMax do — and the search of the harness otherwise.

Worktrees have their own section:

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

- `include` names the untracked files of the main checkout copied into a
  fresh worktree: exact relative paths, directories or globs. Ignored files
  (`.env`, local config) are matched; untracked files that do not match do
  not follow. A layer that gives a list replaces the list below it.
- `hooks.create` and `hooks.remove` are command lines run in the platform
  shell in the repository root. Create hooks run after the checkout exists
  (a failure aborts and cleans up); remove hooks run before a clean worktree
  is removed (a failure is a warning in the report). Each list is replaced
  by a higher layer when non-empty.
- An untrusted project's worktree include list and hooks are ignored with a
  warning, like its other power-expanding settings.

### Themes, keybindings and the thinking display

The `ui` section of the configuration carries `theme`, `theme_mode`
(`auto`, `dark` or `light`), `show_thinking` and `vim_mode` (a `*bool`, so an
unset value is distinct from `false`; the pointer wins in the merge, the same
rule `auto_review.enabled` uses), `status_line` (`command`,
`interval_seconds`; strings and non-zero ints overlay when set) and
`notifications` (`enabled`, `sound`, `on_finish`, `on_approval`, `on_error`,
`on_subagent` as `*bool`s and a `command` string; sections merge field-wise).
`theme_mode` and a negative `interval_seconds` are validated on the final
merged configuration, and an untrusted project's whole `ui` section is
stripped with one warning in `safeProjectConfig`: display preferences and
user-script commands belong to the user. The section is additive by design;
later interface options extend the same struct. The app resolves the pointer
defaults into `Options.Notifications` (`Enabled` off, `Sound` on, every event
on) and the status-line interval (default 5 s).

`internal/tui/theme.go` holds a `Palette` of ten fields — `accent`,
`success`, `failure`, `muted`, `tool`, `background`, `text`, `quote`, `code`
and `border` — and a `ThemeSpec` with a light and a dark side. Seven built-in
palettes live there and are resolved by `resolveTheme(name, mode, customs)`:
custom themes shadow built-ins, an unknown name falls back to `default` and
reports the fallback through the returned name, missing fields or sides fall
back to the same side and field of `default`, and `auto` asks
`lipgloss.HasDarkBackground()` (a renderer without a terminal background is
light). Styles are built directly from the chosen palette hexes. The default
palette is the restyled navy-and-teal theme: a navy background (`#0E1626`)
with a teal accent on the dark side, and its adapted light counterpart. The
app reads `~/.benett/themes/*.json` always and `<project>/.benett/themes/*.json` only
when the project is trusted (`loadThemes` in `internal/app/ui.go`), reports
a malformed file in the session warnings and skips it, and passes the map
as `Options.ThemeCustoms`. `/theme` previews a candidate by recoloring the
conversation, the prompt and the status bar of every tab, `t` cycles the
mode, Enter calls `Options.SaveTheme` (`SaveUITheme`, which rewrites
`~/.benett/config.json` through the shared read-modify-write helper without
touching unrelated keys) and Esc restores the committed palette.

`internal/tui/keymap.go` stays the one table of actions. The effective map
is a `keymap` value owned by the model (not package state): the table is
the floor, `~/.benett/keybindings.json` overlays it, and the model calls
`km.refresh()` on every keypress, which stats the file and re-reads it only
when its modification time or size changed. An action named in the file
loses its default keys; an empty list unbinds it; an unknown action and a
clashing key are reported (first in table order wins); a parse error keeps
the previous map and reports once per distinct error. Project keybindings
are never read. The prompt-only keys (`alt+enter`/`ctrl+j`, `tab`) and the
modal-owned keys are not actions and stay fixed. The help overlay and
`/keybindings` draw from the effective map.

Reasoning blocks stay opaque in `provider.Content`, as they always did. The
optional `agent.ThinkingSink` (`ThinkingBlock(text string)`) is implemented
by the TUI's event sink; `Loop.call` reports opaque blocks whose JSON type
is `thinking` with their text, and `redacted_thinking` as the placeholder
`ThinkingRedacted`. The emission is post-call: on the non-streaming path
the blocks are emitted before the text, on the streaming path after the
text because the provider client deliberately drops the thinking deltas
while assembling the opaque block (`provider/anthropic`'s `readStream`).
`childSink.ThinkingBlock` forwards a subagent's reasoning as-is to the
parent sink. The TUI stores each block as an `entryThinking` entry; the
conversation has the raw text and `conversation.showThinking` decides at
render time whether to draw it, so toggling with `/thinking` or the
`toggle-thinking` action (`ctrl+t` by default) shows or hides entries that
already exist. The flag starts from `Options.ShowThinking`, resolved from
`ui.show_thinking` with `nil` meaning off, and lives per tab.

**Vim mode.** `internal/tui/vim.go` holds the state machine on `inputArea`
(`vim`, `mode` insert/normal/visual, `register`, `pendingG`, `pendingOp`,
visual `anchor`). It works on the raw text area value as a rune slice with a
rune-offset cursor and writes back through `setValueWithCursor`, so the word
and line motions do not depend on soft wrapping. Insert mode is today's
editor plus a `jj` escape (`inputArea.update` sees the second `j`, removes
the first and enters normal) and `Esc` to normal (unless a request runs, when
`Esc` still cancels). Normal mode implements single-key motions (`h l j k 0
$ gg G w b e`), edits (`x dd cc dw de db yy yw ye yb p`), insert entries
(`i a A I o O`) and `v` for visual; there are no counts, text objects or
named registers, `p` pastes inline after the cursor, and the register is
internal (no OS clipboard). Visual mode tracks the anchor logically and
renders only a `[v]` badge because the text area has no range-highlight
hook. `Enter` still goes through `ActionSend` in every mode, and `j`/`k` at
the first/last line return a `vimOutcome` that calls the same history helper
as the arrow keys. `insertMode()` gates `completionActive`, `refreshCompletion`
and `skillHint`; the mode badge (`[n]`/`[v]`, dim, before the prompt glyph)
is drawn by `inputArea.view` and four columns are reserved while vim is on
so the layout is stable. `Options.VimMode` / `ui.vim_mode` start it and
`/vim` toggles it per session.

**External editor.** `internal/tui/editor.go` implements `ActionOpenEditor`
(`open-editor`, `ctrl+e` by default) and `/editor`: the prompt is written to
`os.CreateTemp("", "benett-prompt-*.md")`, the editor comes from
`editorCmd` (`defaultEditorCmd`: `strings.Fields($EDITOR)`, falling back to
`notepad` on Windows and `vi` elsewhere) and runs through `tea.ExecProcess`
(the `editorExec` seam exists for tests). `editorInvocation` resolves the
program: `exec.LookPath` first, then on Windows a search of the `PATH`
entries for a `.bat`/`.cmd` shim; a batch shim is run as `cmd /c` with the
doubled-quote command line when any token needs quoting, and
`editorProcess` puts that raw line in `SysProcAttr.CmdLine` on Windows
(`editor_proc_windows.go`) because cmd.exe has its own quoting rules. The `editorFinishedMsg` handler
removes the temporary file, reports an editor or read error with the prompt
unchanged, normalises CRLF, trims one trailing newline, sets the value with
With the cursor at the end, and restores the previous mode (normal clamps
the cursor). `Options` feeds the vim and status fields of the first tab; a
tab opened later copies the same session defaults from the model options.

**Status-line script.** `internal/tui/statusline.go` keeps per-tab
`statusCmd`, `statusInterval`, `statusText`, `statusNext` and a
`statusFailed` dedupe set. `Init` starts a 1 s `tea.Tick` chain only when a
tab has a script; each `statusTickMsg` checks whether the active tab is due
(`now >= statusNext`), advances `statusNext`, and runs the script in a
`tea.Cmd` goroutine (2 s timeout) returning `statusLineResultMsg{tab, text,
err}`. `statusPayload` marshals the JSON document handed on stdin (model,
branch, workdir, mode, profile, effort, context_percent or -1, tokens_in
(total input, cached shares included), tokens_out, cache_read_tokens,
cache_creation_tokens, cache_hit_percent (0-100, or -1 while the input is
unknown), cost_usd or null, session_id,
tabs, timestamp). `script.go` runs
user commands via `shell.Command` and `env.Safe`, bounded by `limit.Writer`;
`defaultStatusRunner` sets `cmd.Dir` to the tab's working directory.
Success keeps the first line with control sequences stripped; failure keeps
the last good text and notes each distinct error once per tab. `View` puts
`statusScriptLine` between the task panel and the prompt and counts it in
the available height. `statusRunner` is the test seam.

**Notifications.** `internal/tui/notifications.go` holds
`NotificationOptions` (the resolved config), `focused` on the model (set by
`tea.FocusMsg`/`tea.BlurMsg`, enabled with `tea.WithReportFocus`; default
true) and the fire points in `model.Update`: a finished run (when the tab is
not active or the terminal is blurred), an approval request, a plan request
(approval class), an error and a finished subagent on a background tab (which
also sets `unread`). `notify(kind, title, body)` returns nil unless
notifications are enabled, the terminal is unfocused and the event toggle is
on; then the `notifyFn` test seam or the real delivery runs. Real delivery
rings `bell` (default `ringBell`, writing BEL to stdout: an out-of-band
terminal control that does not disturb the alt-screen frame) and runs either
the configured `command` through the platform shell with
`BENNETT_NOTIFY_KIND/TITLE/BODY` and a 5 s timeout (`notifyRunner` seam) or
the platform default from the pure `notifyCommandFor(goos, title, body)`
selector: `osascript` (AppleScript-escaped) on darwin, `notify-send` when
installed on linux, and a PowerShell `Windows.UI.Notifications` toast on
windows whose title/body travel through the environment, never the script
text. `notifyResultMsg` reports a failed configured command once; platform
failures are silent. The status bar shows a `notify` segment while enabled.

### Configuration layers and named profiles

Precedence, lowest to highest: defaults, user configuration, selected
profile, project configuration, environment, flags. In other words flags
win over the environment, the environment wins over the profile, the
profile wins over the base user configuration, and a trusted project keeps
its slot above the profile. The credential-routing settings are the
exception: `providers.<name>.base_url`, `providers.<name>.api_key_env`,
`providers.<name>.auth`, `web.search.base_url` and `web.search.api_key_env`
never come from a project configuration, trusted or not. They come only from
the user configuration or a selected profile, and a project value is ignored
with a `ProjectWarnings` entry. Only the provider endpoint and key value
have environment overrides (`BENNETT_<PROVIDER>_BASE_URL` and
`BENNETT_<PROVIDER>_API_KEY`); `providers.<name>.auth` and the two
`web.search` fields have none. To migrate a project that set them, move the
fields to `~/.benett/config.json` or a profile; the provider endpoint can
alternatively use `BENNETT_<PROVIDER>_BASE_URL` and the provider key value
`BENNETT_<PROVIDER>_API_KEY`.

A named profile is a complete override file in
`~/.benett/profiles/<name>.json` applied over `~/.benett/config.json` with
the user scope. It can carry any setting the user configuration can,
including provider credentials and the credential-routing fields, because
profiles live only in the user directory and can never be contributed by a
project; a profile is the migration target for those fields. A project can
at most name one profile in its `profile` field, and only when it is
trusted; while the project is untrusted that field is ignored and reported
in `ProjectWarnings`.

Profile selection order, highest first: `--profile` / `-p`, then
`BENNETT_PROFILE`, then the `profile` field of the user configuration, then
the `profile` field of a trusted project configuration. A name must be a
single file name (no `/`, `\`, `:`, control characters, `.` or `..`). An
invalid name from any source is a load error, and so is a selected profile
whose file is missing or malformed, or a profile file that fails to parse.
There is no silent fallback to the base configuration. A `profile` field
inside a profile file is cleared and never chains to another profile.
`LoadSafe` filters the project after the profile has been merged, so the
mode it tightens against is the post-profile mode, and it strips the
project's `profile` field with a warning.



---

