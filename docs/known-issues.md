# Known issues

[Architecture index](ARCHITECTURE.md)

## 13a. Known issues

### The factories have not been verified against a live model

The tests of the factory feature reach the highest layer a unit test can
reach: a scripted provider asserts that the block is on the request, that a
state trigger reaches the next call, that the reminder continues the turn,
and that a subagent is not injected. The command path and the wire format
were exercised end to end against a local server that speaks the Anthropic
stream format. What is unverified is the behaviour of a real model: whether
it follows a playbook over a contradicting project file, and how it reacts
to the reminder. The decisions are the ones measured for the skills and the
subagents, but the measurement has not been repeated here.

### A factory ledger is not pruned with its session

The transcripts keep the hundred most recent sessions (`sessions.max_count`)
and remove the oldest; the factory ledgers under
`~/.benett/factories/.state/ledger/` are one file per session and are not
pruned. `/factory report` is the reason they outlive the session, so the
count is not the same number. A future pass should prune them by the same
rule, or tie the two counts together.

### The TUI shows a factory only through the command

There is no factory panel: the block reaches the model, the reminder is a
user message, and the state is read with `/factory status`. A panel would
need the TUI to observe the engine, and the engine belongs to the loop and
not to the interface. It is a design task, like the visual pass.

### The TUI needs a visual pass

The first working TUI had two problems: the layout was not finished, and
some text was cut off.

The cut-off text was a defect, not a look, and it is fixed (`6d94b13`).
Bubble Tea cuts a line that is wider than the terminal at the right edge, and
it cuts the top of the view when the view is taller than the screen; four
places produced lines that were too wide. The greeting line was a fixed 48
columns, the status bar cut the key hint off its end, the modal boxes had a
minimum width wider than a narrow terminal, and the truncation helpers
counted runes instead of columns, so CJK text came out twice as wide as the
budget. `internal/tui/layout_test.go` now renders seven scenarios at six
widths and three heights and asserts that nothing overflows.

What is left is the look, and it is deliberately not done yet:

- The palette is a first guess. Nothing has been checked against a real
  terminal, in a light theme or a dark one.
- The conversation has no structure: no separation between a turn and the
  next, no timestamps, no model badge.
- A tool call is one line, with its output hidden behind a key.
- The modal is a plain box.

That is a design task, not a bug hunt: it needs a designer and a human at a
terminal, not a test.

### The approval modal shows a diff, but not a real one

The modal renders what a call would change, so the user decides on the
change and not only on the arguments. The diff is built from the common
prefix and the common suffix of the two texts, which is the shape of nearly
every change a model makes. A file with several scattered changes shows one
block, not several hunks.

The preview is also computed by the tool, not by the TUI: the TUI asks the
tool what it would do. That keeps the diff logic in one place, and it means
a tool without a `Preview` implementation shows no diff at all.

### The model cannot invoke a skill yet

A skill is invoked by the user, with `/name` in the prompt. There is no tool
that invokes a skill, so a skill with `user-invocable: false` is listed in
the system prompt and cannot be run at all: the model may ask the user for
it, and nothing more.

**The decision: the tool is not built yet, and it waits for a later
phase.** The plan allows the current phase to take it, and it is the one item
of the past that the phase may take. It is left out on purpose: the
condition on it is not negotiable, and the condition is that the body of the
skill has to reach the **system prompt** of the next turn and not the result
of the tool. A tool result is a message in the conversation, and a live run
measured that a body injected as a message loses against the rule of a
project `AGENTS.md` that is already in the system prompt. The tool therefore
needs the loop to rebuild the system blocks of the request after the call,
and a loop that rebuilds its own system prompt in the middle of a turn is a
change to the part of the harness that the skills and the subagents both
had to fix by hand. The web tools, the task list, the plan and the keymap do
not depend on it, and a change of that weight wants a phase of its own with
a live check of its own.

What it takes, when it is built: the tool returns the name of the skill, the
loop resolves the name in the registry of the skills and appends the body to
the system blocks of the next request, and the body is placed at the end of
the system prompt and states that it wins over the rules of the session and
over the instructions of the project files. The skill has to be hidden from
the model of a subagent for the same reason the `task` tool is hidden from
it.

### The nearest instruction does not always win

A live run measured that the body of a skill at the end of the system prompt
beats the rule of a project `AGENTS.md`. A second live run measured that the
same placement is not enough for the definition of a subagent: it answered in
the language of the project file and ignored the language of the definition,
with the definition at the very end of the system prompt.

The model reads the system prompt as one block, and a rule that is stated
in the `<project_context>` of the session outweighs a rule that is merely
nearer. The definition of a subagent therefore *states* the precedence in
its own block, and then the definition wins. The lesson generalizes: a
position is a weak guarantee, and an instruction that has to win has to say
that it wins.

Since Tier 1 the body of an invoked skill rides in the trailing per-call
block at the end of the request rather than at the end of the system
prompt, so the system blocks stay byte-identical between calls. The
precedence measurement above was made for the system-prompt placement;
whether the trailing placement wins the same way against a contradicting
project file has not been re-measured against a live model.

### A model that is offered a delegating tool delegates

The first live run of the subagent runner had the subagent call `task` to
greet the user, get the refusal of the depth limit, and then explain that the
delegation had failed: a child that believes it is a parent answers as one.
The `task` tool of a subagent is now hidden from the model, and the depth
limit is structural rather than advisory.

### The model hunts for an allow rule after a refusal

The standing live check of the harness asks for a file that the permission
layer refuses. The model reads the allowlist of the project, finds the rule
that permits another file, and writes that one instead. The file the request
named is not created, so the safety rule holds; but the model reached for a
different target after a refusal, which the critical rules forbid. This is
a behavior of the model, not of the permission layer — the layer refused
both writes that were outside the allowlist and approved the one inside it —
and it is not fixed yet.

### The HTTP transport of MCP is not verified against a real server

The streamable HTTP transport is implemented: a POST per message, an answer
that is a JSON object or a stream of server-sent events, the session of a
legacy server, the version header of a modern one. The unit tests cover the
framing and the headers, and the live check ran against a stdio server — the
official filesystem server of the MCP project — because a server that speaks
HTTP has to be somewhere to talk to. An HTTP server is the one part of the
MCP layer that is unproven against a real one.

### A model may call a tool of a server by its bare name

The tools of an MCP server are named `server/tool` and exposed under a provider-safe alias. The first live run of
the MCP client called `read_text_file` instead of `filesystem/read_text_file`,
because the model knew the tool of the server and forgot the server. The
error of such a call now names the tool that does exist, so the model calls
it again — but the mistake happened, and a model that gives up on the server
after one refusal loses the server for the rest of the turn.

### A plugin of the project is a third party too

A hook of the user and a hook of the project may refuse a call; a hook of a
plugin may only ask. A team that ships a plugin with its project therefore
gets the weak rule: the `PreToolUse` hook of its plugin turns a call into a
call the user has to approve, and it does not stop the call by itself.

This is deliberate — a plugin is a bundle that may come from anywhere, and
the plugin layer is the first channel through which the harness accepts code
from outside the repository — but it is a weaker guard rail than a team may
expect. The strong behaviour is one file away: the same hook in
`.benett/hooks/hooks.json` belongs to the project, and it refuses.

### The trust of a plugin cannot be raised

There is no list of trusted plugins. A plugin may only ever ask, whatever
the user thinks of it, and the user has to answer every call that the plugin
asks about — the approval is not remembered for the session, because the
refusal of the plugin is not the decision of the user and must not become
one by repetition.

A future phase may add a trust list to the user configuration. It is not
part of this one, because a trust list is a decision the user has to make
about code that runs on their machine, and the first version of the feature
should be the one that cannot be wrong in the dangerous direction.

### A plugin cannot be mounted into a running session

The plugins are read when the session starts, like the skills and the
subagents. A plugin that is copied into a directory while a session runs is
mounted by the next session, and not by this one. The alternative — mounting
it live — would mean adding a hook to a session that is running calls, and a
hook that arrives in the middle of a turn is a hook that decides about a call
the user did not know was being watched.

### The hooks of a session are not reloaded either

The same rule holds for the hooks: the `hooks.json` of the user, of the
project and of the plugins is read once, when the session starts. A hook that
is edited while the session runs is the hook of the next session. The
reason is the same, and stronger for the hooks: a hook that changes in the
middle of a session is a check that changes while it is being applied.

### The catalog of the skills is read once per session

The catalog — the name and the description of every skill — is part of the
static half of the system prompt, so it is read once and served from the
cache. A skill that is written while the session runs is seen by the next
session, not by the running one.

### A resumed session does not carry the body of a skill

The transcript holds the conversation, not the system prompt, and the body of
a skill is part of the system prompt of the turn it was invoked in. A
resumed session therefore knows what the user asked and what the skill
answered, but not what the skill said. The project instructions are read
again on resume; a skill is not.

**The decision: the name only, and the session says what it lost.** The body
of a skill is not put into the transcript: it is a document, it is large, and
a transcript that carries every body of every skill is a transcript that
grows with the documents a session happened to read.

The name of the skill is enough to know what happened, and the session
tells the model that the body is not in the context. The transcript
records the invocation of a skill as an event, the resume reads the
events, and the names of the skills go into the dynamic half of the system
prompt of the resumed session:

```
<resumed_skills>
The skills review, audit were invoked in this session before it was
resumed. Their bodies are not part of this context: the transcript holds
the conversation and not the system prompt. Invoke a skill again if you
need what it says.
</resumed_skills>
```

A skill that was invoked twice is named once: the session lost the body,
not the number of the times it was used. The model may invoke the skill
again, and it is the tool of the model-side skill — when it is built —
that lets it do so.

### A message that starts with a slash is a command

`/usr/local/bin` at the start of a message is refused as an unknown
command. The command of a message is the first word, and the rules of
Claude Code are the same: a message that starts with a slash is a command
unless the harness knows the name of a skill.

### The race detector needs a C compiler

`go test -race` needs cgo and a C compiler. Without one on the PATH the
race detector runs only in CI, on Linux. With MinGW-w64 installed the whole
tree passes with `-race` on Windows as well.

### The size of the context is measured at the last call, estimated between two calls

The compaction trigger anchors to the measurement of the last call and
estimates the growth since it — the answer and the tool results appended
after it — on top, so one turn of tool results no longer sails past the
ceiling uncounted. The reserve rule (the window minus the larger of
16,000 tokens and 15% of the window) is the headroom that growth, and the
answer itself, need.

A provider that does not report the input size of a call is measured by
the local full-request estimate instead, once it has been seen to report
none; its first call still goes out uncompacted, because nothing is known
about it yet. And a request a provider nevertheless rejects for size is
recovered reactively — compact, retry, then shrink — rather than ending
the run, with a circuit breaker that stops auto-compaction if the window
keeps refilling.

### The spend of a session counts the tokens that came from the cache

The status bar shows the whole input of every call, the tokens that were
served from the cache included. It is the volume of tokens the session
moved, not the bill: a cached prefix is counted again on every call that
reads it, although it costs much less than a fresh one. The estimated cost
separates the shares — cache reads and writes are billed at their declared
cache rates, falling back to the input rate when unset — while the token
count stays the volume.

### The transcripts are pruned by age of the session, not by age of the file

The directory of the sessions keeps a hundred transcripts, the default, and
the oldest ones are removed when there are more. What decides which one is
oldest is the time the transcript was written last, and the identifier
breaks the tie: two transcripts can carry the same timestamp, and the order
has to be the same every time.

The session that is open is never removed, even when it is beyond the
count. A running session cannot be pruned under its own feet.

The count is a setting of the user (`sessions.max_count`), and a negative
value keeps every transcript. The memory of a session belongs to the user,
so the harness does not delete it unless it was told how much of it to
keep, and it says on the standard error output how many transcripts it
removed.

### The allowlist cannot pre-approve a write outside the working directory

This is on purpose and it is documented in §6 of this document. A write
outside the working directory is refused by the permission layer when the
workspace resolver is active; approval alone cannot widen the area. The user
adds an approved root with `permissions.additional_dirs`, and from then on
the write is confined to it as well. A rule that names the outside path is
still recorded, but it does not turn the path into an allowed root.

### The instruction chain is read on every start

The chain is read from the root of the filesystem down to the working
directory, and every `AGENTS.md` and `CLAUDE.md` on that path is read. On
Windows that path is short, but a project inside a deeply nested directory
still reads a handful of files that do not belong to it.

### The publish hygiene is enforced by the CI

A path into a local machine must not leave it: not in a pull request title
or body, not in a commit message, not in a tracked file, not in a release
note. It is not a secret, but it publishes the layout of the computer of the
author to every reader.

Three checks in the CI enforce it, and they share one pattern:

- the `local path scan` job greps the tracked tree;
- the `pull request text scan` job reads the title and the body of the pull
  request;
- the release job reads the messages of the commits of the tag and the body
  of the release, which is generated from the titles of the pull requests.

The same pattern covers the shapes of a credential, so a key in the title of
a pull request is refused as well. The pattern lives in the workflow
itself, in one place: a check that carries a copy of it is a check that
drifts.

### The shell is not confined to the working directory

The write tools are confined: the permission layer resolves the path of a
call against the working directory of the session and refuses the write
that leaves it. The shell is not, and the difference is deliberate: the
scope of a shell call is its command line, and a command that may not name
a path outside the working directory is not a shell.

What the layer does instead: the shell is not in the read-only set, so
every command asks in the default mode and in the acceptEdits mode, and
the user reads the command — with its paths — before it runs. A rule of
the allowlist may refuse a command, and a rule may approve one. Output
redirections are the one place the layer looks inside the command: a
redirection is a write of its target, so a target outside the allowed
area prompts with no rule able to pre-approve it, and a target in a
protected tree (`.git`, a benett configuration directory, a sensitive
credential store) is denied — see §6.

The gap this leaves: a command that writes outside the working directory
through its arguments (`cp`, `rm`, a script that opens a path) runs as
soon as the user approves it, and the layer does not look inside the
command for such a path. A rule that refuses a path cannot be written for
the shell; the rule refuses the text of the command.

### The blocks of a server tool are not in the transcript

The search of the provider runs on the servers of the provider, and the call
and its result come back as blocks of the assistant turn. The blocks are
kept in the conversation of a running session — the provider checks that the
call and its result are paired, so they are sent back as they came — but
they are not in the transcript: the transcript holds the text of a turn and
the calls of the tools of the model, and a block of the provider is neither.

A resumed session therefore does not carry the search: the model of the
resumed session does not see the pages that were found. It is the same
family as the body of a skill, and it is a known gap rather than a hidden
one.

### The search of the provider: what the live runs measured

The search of the provider is verified against the live API of MiniMax. The
live runs of the first of December 2026 found two things that the tests of
the client could not have known.

**MiniMax serves the tool.** A request with
`{"type": "web_search_20250305", "name": "web_search", "max_uses": 5}` comes
back with `server_tool_use` and `web_search_tool_result` blocks, and the
model answers with what the search found: a live run asked for the latest
Go release and the answer carried the release notes of go.dev, the release
dashboard and the announcements of the Go blog — facts that were in the
pages the search found and nowhere else.

**The order of the provider is the order of the protocol.** The first live
run failed with

```
invalid params, tool call result does not follow tool call (2013)
```

The reason was the harness, not the provider. The loop puts the text of a
turn before the calls of the turn, because the transcript records the text
and the calls apart and the rebuild puts the text back first. That is
right for a turn of the model and wrong for a turn with a tool the provider
ran: the result of a search answers the call of the turn before it, and a
text in front of the result breaks the pair. The provider refuses the
request.

So the order of the provider wins when the turn holds a block the harness
does not model — the calls of a server tool and the reasoning of a provider
that thinks. The reasoning is not shown to the user and it does not reach
the context of the model, but it belongs to the turn and it is not the
harness's to move.

The `pause_turn` continuation is verified the same way: the transcript of
the live run holds **two** assistant messages for one user message, the
first one being the text of the paused turn and the second one the answer.
The provider paused, the harness sent the content back, and the model went
on.

What is left: the blocks of a tool the provider ran are not in the
transcript, so a resumed session does not carry the search.


### A resumed session does not carry the TUI diff of a tool call

The unified diff of a file change is shown by the interface but is not
part of the model's result (Tier 1: the model just produced the content
the diff repeats), so the transcript stores the summary line alone. A
resumed session therefore shows the summary where the live session
showed summary plus diff — the same family as the skill body above.

### A steered prompt is delivered raw, and not always at once

A prompt typed while a run is in flight is queued into the loop's steer
queue and delivered as a user message before a later model call of the
same run — or, when the model is already finishing its answer, into the
conversation as the run ends, so the next run's first call carries it.
Two limits ride along: the delivery is the text as typed (no
`@`-reference expansion runs on a steered prompt), and the loop drains
the queue only after the first call of a run, so a steer never precedes
the prompt it steers.

### The two grep engines do not ignore exactly the same files

`grep` prefers ripgrep when it is on the PATH and no sensitive-path
predicate is wired (the production wiring always wires one, and ripgrep
cannot be given the predicate's exclusions, so production searches run
the Go engine). Ripgrep also honors `.ignore`/`.rgignore` files, a
repository's global ignore files, `.git/info/exclude` and ignore files
above the search root; the Go fallback reads only the `.gitignore`
chain from the search root down, and ripgrep never reports the skipped
(binary/oversize) files the Go engine counts. A user ripgrep config
file is deliberately not read (`--no-config`). On a machine without
ripgrep a search can therefore surface a file that the same search on a
ripgrep machine skips (and the reverse for a global rule). Both engines
are pinned to the same output by `TestGrepEnginesAgree` on the cases
they share.

---

