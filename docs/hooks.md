# Hooks

[Architecture index](ARCHITECTURE.md)

## 10. Hooks

| Event | When | Can block |
|---|---|---|
| `SessionStart` | session begins | no |
| `UserPromptSubmit` | a user prompt is submitted, before the model sees it | yes (non-zero exit refuses the prompt; exit 0 stdout becomes turn context) |
| `PreToolUse` | before a tool runs | yes (non-zero exit) |
| `PostToolUse` | after a tool succeeds | no |
| `PostToolUseFailure` | after a tool fails | no |
| `Stop` | agent finishes responding | no |
| `SessionEnd` | session closes | no |
| `Notification` | an approval is about to be asked, the plan modal opens, or a background tab's run finishes | no |
| `SubagentStart` | before a subagent runs (foreground or background) | yes (non-zero exit aborts the spawn) |
| `SubagentStop` | after a subagent returned or failed | no |
| `PreCompact` | before a compaction summarizes the conversation (trigger `auto` or `manual`) | yes (non-zero exit skips this compaction) |
| `PostCompact` | after a compaction succeeded (trigger `auto` or `manual`) | no |
| `PermissionRequest` | a call would prompt the user after auto-review declined | yes (stdout JSON decision) |
| `PermissionDenied` | the permission layer denied a call | no |
| `TaskCreated` | a `todo` call added an item | no |
| `TaskCompleted` | a `todo` call moved an item to `completed` | no |

Model-switch and interrupt events are not in the list: benett has no moment
for them yet (model switching arrives with the model-switch feature), and an
event with no fire point is a promise the harness cannot keep.

### The decisions of the hooks

**Where the hooks live.** `~/.benett/hooks/hooks.json` for the hooks of the
user, `<project>/.benett/hooks/hooks.json` for the hooks of the project, and
`hooks/hooks.json` inside a plugin for the hooks of that plugin.

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "shell", "command": "$CLAUDE_PROJECT_DIR/scripts/check.sh", "timeout": 15 }
    ]
  }
}
```

**What the matcher is.** A regular expression matched against the whole name
of the tool: `shell` matches the tool `shell` and not `my_shell`, and
`read_.*` matches `read_file`. An empty matcher and `*` match every tool. A
matcher that is not a regular expression is reported and the hook is
skipped: a hook that could never be selected would never run, and a silent
hook is a trap.

**What the hook reads.** The arguments of the call reach the command on its
standard input, as JSON:

```json
{
  "session_id": "…",
  "event": "PreToolUse",
  "tool_name": "shell",
  "tool_input": { "command": "rm -rf build" },
  "tool_response": "…",
  "project_dir": "…",
  "plugin": "my-plugin",
  "prompt": "…",
  "agent_name": "reviewer",
  "brief": "…",
  "category": "shell",
  "reason": "…",
  "trigger": "auto",
  "kind": "approval",
  "result": "…"
}
```

The common fields are followed by the fields of the event: `prompt` on
`UserPromptSubmit`; `agent_name` and `brief` on `SubagentStart`/`SubagentStop`
with `result` (capped) on the stop; `trigger: "auto"` on
`PreCompact`/`PostCompact`; `kind` on `Notification` (`approval`, `plan` or
`background-finished`); `category` and `reason` on
`PermissionRequest`/`PermissionDenied`; `reason` on `SessionEnd`; and the raw
`tool_input` and `tool_response` on `TaskCreated`/`TaskCompleted`. All the
event fields are omitted when empty.

The environment carries the directory of the session in `CLAUDE_PROJECT_DIR`,
the id of the session in `BENNETT_SESSION_ID`, the event in `BENNETT_EVENT`
and `BENNETT_HOOK_EVENT`, and the name of the tool in `BENNETT_TOOL_NAME`.
The command runs in the platform shell, the same one the shell tool uses.

**MCP handlers.** An entry may call an already-connected MCP tool instead of
a shell command with `"mcp": "server/tool"`. The arguments of the call are
the request payload as a JSON object; the tool text is the output of the
hook. A result the server marks as an error has the exit status 1, so it
refuses a blocking event like a non-zero shell exit, with the same trust
rule: a plugin's MCP refusal does not block. A server that is not running,
does not exist or does not expose the tool is an error outcome, which
refuses a blocking event and is reported on a non-blocking one. The executor
calls the tool through the manager of the MCP servers, which
starts the servers on demand the way the loop prepares its tools. A hook
call has no approval boundary of its own, so only a tool the server
annotated read-only (`readOnlyHint`) may run as a handler; any other tool
is refused before the server is asked. Setting
both `command` and `mcp` is a load warning and the entry is skipped.

**Asynchronous hooks.** An entry with `"async": true` runs on a goroutine on
the events that cannot block: `Fire` returns without an outcome, and a
failure of the hook is reported through the notice callback of the executor
(the loop's notice sink, wired by the composition root). On a
blocking-capable event (`PreToolUse`, `UserPromptSubmit`, `SubagentStart`,
`PreCompact`, `PermissionRequest`) the flag is ignored and the hook runs
synchronously: a decision cannot be taken after the fact.

**When the new events fire.** `UserPromptSubmit` runs in `Loop.Run` after
the `/factory` and `/btw` branches and before the skill, checkpoint and
transcript work, and never for a delegated child. Its non-refused stdout
(trimmed, capped at 8 KiB) is appended to the system blocks of that turn as
`hook context (<Event>, <source>)`, with a plugin's source labelled
`plugin "<name>"`; the label tells the model who wrote the text.
`SubagentStart` runs in both `Spawn` and `SpawnBackground` before the child
is built, with the agent name as the matcher; a refusal aborts the spawn and
the error carries the reason. `SubagentStop` runs on completion of both
paths. `PreCompact` runs before the summary call: a refusal skips the
compaction for this attempt with a notice and the run continues
uncompacted; `PostCompact` runs after a compaction has been recorded and
its output is informational. `Notification` with kind `approval` fires in
`decide` when a call is about to ask the approver; kinds `plan` and
`background-finished` reach the executor through the per-tab `HookNotify`
callback of the composition root when the plan modal opens and when a
background tab's finished or failed run sets its unread mark.
`PermissionRequest` runs after auto-review has declined and before the human
is asked, including a git-guard prompt: a JSON `approve` allows the call
with the reason `hook approved (PermissionRequest)`, a JSON `deny` refuses
it with the hook's reason, an unparseable stdout is ignored, a plugin's
JSON is ignored entirely, and an `approve` is never honoured for a git
write (the hard rule beats the hook). `PermissionDenied` fires once from the
deny choke point of `decide` for every denied call, with the tool and the
reason. `TaskCreated`/`TaskCompleted` fire after a successful `todo` call:
the tool replaces the whole list and reports the difference (`added: …`,
`moved: … (… → completed)`), and the call is classified from that
difference; the payload carries the raw input and output. `SessionEnd` runs
in `Session.Close` with the reason of the close, before the shell jobs and
the MCP servers are stopped.

**What the environment of a hook does not carry.** The hook does not inherit
the environment of the harness. It gets an allowlist — `PATH`, `HOME`,
`USERPROFILE`, the temporary directories, the variables of the system on
Windows, `SHELL`, `LANG`, `LC_ALL` and `TERM` — and a variable whose name
says that it carries a credential is dropped even when it is on that list.
The rule is on the name and not on the value, because the harness cannot
know what a value holds, but a name that says "key" or "token" is a
credential everywhere. The filter prevents inheritance, not access: `HOME`
is visible, and a hook process can read files below it. A project hook is not
loaded until the project is trusted.

**What the exit code means.** Zero is a pass. A non-zero status on a
blocking-capable event refuses or skips the moment: `PreToolUse` refuses the
call (the tool does not run, and the model reads the refusal as a fact — it
names the hook, the status it exited with and what it said),
`UserPromptSubmit` refuses the prompt (the run returns the hook's reason as
an error and the model is never called), `SubagentStart` aborts the spawn
with the reason in the task tool error, and `PreCompact` skips the
compaction with a notice while the run continues. A non-zero status on any
other event blocks nothing: the event cannot block, and the failure of the
hook is reported to the user.

**PermissionRequest decisions.** A hook of the user or of the project on
`PermissionRequest` may write a JSON object on its standard output:
`{"decision":"approve"|"deny","reason":"…"}`. Only a successful hook that
exited zero is read; an output that is not that JSON object is ignored and
the human decides. A deny from any user/project hook wins over an approve;
an approve turns the call into an allow without asking the human. The git
guard is the exception: an approve never allows a git write, because a git
write always prompts a human (AGENTS.md §9), and a deny still refuses it. A
hook of a plugin may not decide: its JSON is ignored entirely.

**How long a hook may run.** Thirty seconds by default, and the file may
ask for another time with `timeout` (in seconds), up to ten minutes. A hook
that takes too long is killed, and it is reported as a timeout. A check that
did not happen is not a check that passed: a `PreToolUse` hook that timed
out **refuses** the call.

**Who may refuse a call.** This is the question of the feature, and the
answer has three levels:

| Source | May refuse or decide |
|---|---|
| the user (`~/.benett/hooks/hooks.json`) | yes |
| the project (`.benett/hooks/hooks.json`) | yes, after the project is trusted **and** the hook entry is hash-approved |
| a plugin (`<plugin>/hooks/hooks.json`) | **no — it may only ask or be ignored** |

A hook of the user may refuse anything, and the refusal stops the moment. A
hook of the project may do the same **only after the project is trusted**;
an untrusted project's hooks are not loaded at all. A project hook is code,
not merely text: the earlier claim that it adds no power over the project
instructions was wrong. It can execute commands, read files below `HOME` and
observe the arguments of every call. Trust is therefore a decision about code
that runs on the user's machine, not a formality.

**Hash-pinned project hooks.** Project trust is the gate to load the hooks
at all; the hash pin is the change detector on top. At load, each project
hook has a SHA-256 hash over its canonical entry (event, matcher, command or
`mcp`, timeout in seconds, async flag — not its source or path) plus, for
the hash the trust store pins, the digest of every script file the command
references (`$CLAUDE_PROJECT_DIR/...` expansions and relative or absolute
script paths): editing the script behind an approved command changes the
hash, so what was approved is what runs. The trust
store lives under the user directory at `~/.benett/hooks/trust.json`:

```json
{
  "version": 1,
  "projects": {
    "<canonical project directory>": ["<sha256 of an approved entry>"]
  }
}
```

The executor consults the `Trust` checker for every project hook on every
fire; the composition root supplies a closure that reads the store (a
missing, unreadable or malformed store approves nothing). A project hook
whose hash is not approved for the project is skipped, and the skip is
reported once with a notice that points at `/hooks` — it is not a silent
absence. Approving writes the hash to the store atomically: a temporary
file in the `~/.benett/hooks/` directory (`0755`), written `0600` and
renamed over the target. An existing malformed store is an error and is
never silently replaced. Editing the hook changes its hash, so the changed
entry is skipped again until it is approved again. Hooks of the user and of
plugins are not hash-pinned.

**`/hooks`.** The `/hooks` command opens a modal that lists every loaded
hook with its event, source (plugin name for a plugin), matcher, handler
(command line or `mcp server/tool`) and status: `active`,
`skipped-unapproved`, or `changed` (the project already has an approved
hash, and this entry's hash is not one of them). `a` approves the selected
project hook: the approval is written to the trust store at once, the list
is reread so the row shows active, and the next fire of the event runs the
hook. Escape closes the modal; the modal never becomes a turn of the
session. Like `/permissions` it is read-only except for that approved write
and can be opened while a request is running.

A hook of a plugin is a third party, and a third party may not take a
decision away from the user. The refusal of a plugin does not stop the
call: it **turns the call into a call the user has to approve**, and the
approval modal shows the refusal and the reason of the plugin, so the user
decides with the reason in front of them. The model is told what happened.
On the other blocking-capable events the plugin's refusal is ignored with a
notice and the moment proceeds (`UserPromptSubmit`, `SubagentStart`,
`PreCompact`), and on `PermissionRequest` its JSON decision is ignored
entirely so the human answers the question. On the events that cannot block,
a plugin's exit code changes nothing; a failure is reported as a notice at
most.

Two cases follow from that:

- **Nobody can answer.** The session is headless, and an unanswered question
  is a refusal: the call does not run, and the model reads that the plugin
  asked and that nobody decided. This is the rule of the tools of an MCP
  server, applied to the instruction domain.
- **The session is in bypass mode.** Bypass means "do not ask me about
  anything", and a third party may not turn that into a refusal: the call
  runs, and the user is told that a plugin asked for something and that the
  call ran anyway.

**What the model reads.** A refusal by a hook of the user or of the project:

```
shell was refused by the PreToolUse hook of the user: the hook exited with the status 1.
the hook said:
this command is not allowed
```

A refusal by a plugin in a session with nobody to decide:

```
read_file was refused: the plugin "audit" asks that this call does not run, and there is nobody to decide.
the plugin said:
no reading here
```

Both are tool results marked as errors. The model reads a fact, not a
suggestion: the call did not happen, and this is why.

**What a hook can put into the context.** A refusal is a tool result, and
the output of the refusing hook is included in it, so hook output does reach
the model as part of the refusal. On `UserPromptSubmit`, the stdout of a
hook that exited zero (trimmed, capped at 8 KiB) is appended to the system
blocks of that turn as a block labelled by the event and the source
(`hook context (UserPromptSubmit, user)` or `…, project` or
`…, plugin "name"`), and plugin output is labelled as a plugin's. The label
tells the model who wrote the text: it is third-party or project text to be
read as context, and the context block never carries the system prompt's
authority. Hook output is not invisible; the guarantee is that it is framed
and cannot replace the system prompt. Similarly, a hook process can read
files below `HOME`; the environment filter does not make the files private.

**What a subagent may not walk around.** The hooks of the session surround
the calls of a child as well. The child is a loop of its own, and it gets
the hooks of its parent with the identity of the session. A guard rail that
a subagent walks around is not a guard rail.

**When the events fire.** `SessionStart` runs when the session starts,
before the first request. `PreToolUse` runs **before** the permission
check: a hook that refuses the call must not make the user answer a question
about a call that is not going to happen. `PostToolUse` and
`PostToolUseFailure` run after the tool, with what it returned. `Stop` runs
when the model has answered and waits. A call that was refused before it ran
fires neither of the two post events: the tool did not run.

---

