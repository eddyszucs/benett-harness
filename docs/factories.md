# Factories

[Architecture index](ARCHITECTURE.md)

## 9a. Factories — the playbooks of a repeatable job

A **factory** is a Markdown playbook for one repeatable job: how to change
code in this repository, how to ship a release, how to review a pull
request. It is a valid skill file, so any harness that reads skills can use
it; what the harness adds is the trigger — a deterministic decision, made
from what the session is actually doing, to put the playbook in front of
the model at the right moment — and the stop check, which asks at the end of
the turn whether the closing steps actually happened.

The feature is adapted from the Openfactories plugin, and the format of a
factory is the same file: the metadata lives under `metadata` with an
`openfactories/` prefix, and the body is prose with a `## Steps` section and
a `## Closing steps` section whose numbering continues after the last step.

### Where the factories live

```
<workdir>/.benett/factories/<id>/SKILL.md   # the project
~/.benett/factories/<id>/SKILL.md           # the user, every project
(shipped inside the binary)                 # the two metafactories
```

A project factory replaces a user factory of the same id, and a user
factory replaces a builtin one: the nearest file wins, the same rule the
instruction chain follows. The collision is reported by `/factory check`.

A project may carry `.benett/factories/config.json` with the facts a
factory is not allowed to assume — the source globs, the commands that run
its checks — and with a `disable` list that removes a *user* factory from
that project. There is deliberately no key that approves a project factory:
approval is a user action, stored under `~/.benett/factories/.state/`, never
a file a repository can ship.

### Three ways to reach a factory

| Mode | Trigger | Decided by |
|---|---|---|
| explicit | `/factory <id>` | the user |
| intent | a phrase or regex in the prompt | the matcher |
| state | a tool call, a shell command, its exit status or the VCS state | the predicates |

The intent matcher is negation-aware: a phrase preceded within five tokens
by `don't`, `never`, `not`, `without` or `no need to` does not fire, and the
suppression is recorded so `/factory why` can name it. `exclude` takes
regexes, `suppress` takes plain phrases, and `negationWindow: false` opts a
rule out. There is no model call and no score: a rule matches or it does
not, which is what makes an explanation exact.

The predicates of the state triggers, the engagement rules and the closing
checks share one vocabulary: `tool` with `tools` and path globs, `shell`
with a command regex and a `cwd` glob, `shell.result` with the command, the
exit status, the output and `negate`, and `vcs` with `dirty` and `branch`.
`require` composes a VCS condition, and `once` is `session` (the default),
`turn` or `always`.

### The ledger and the order

Each session holds one ledger: a run per factory with the snapshot of its
body, the step states, the evidence, the reminders and the outcome, plus the
candidates that matched but were not activated. A ledger is persisted under
`~/.benett/factories/.state/ledger/<session>.json`, and `/factory report`
reads the sessions that are closed.

At most one run holds a scope: a trigger that matches a factory of a taken
scope becomes a candidate, and only an explicit load supersedes the run that
holds it. Several factories may be active at once, ordered by stage —
`work`, `verify`, `ship`, `review` — and then by activation. A run that is
closed is not re-armed by a trigger; only `/factory <id>` re-arms it.

A run is **engaged** when the user loaded it explicitly, when one of its
`engage` predicates matched, or when the model recorded progress on a step.
Only engaged runs are checked at the end of a turn: a playbook loaded for a
job that has not started has nothing to prove.

### The block

All active factories are injected as one block, last in the system prompt
of every request, re-rendered on every call. The block states, in its own
text, what it wins over — the project instructions and any rule read from a
file — what it never wins over — the user of this turn, the permissions and
the safety rules — the order of the factories and the rule about
conflicting instructions. The statement is load-bearing: the live runs of
the skills and the subagents measured that a position alone does not carry
precedence.

Each factory keeps its whole body for its first three injections and on any
step change, and then a digest that names the step it is on and the closing
steps that are open. `factory_show` brings the body back. The whole block
has a cap (`factories.max_block_tokens`, 4000 tokens by default); when the
bodies overflow it, the factories are degraded to digests in a fixed order —
the ones that are not engaged first, then the latest stage, then the most
recently activated — so the same ledger always produces the same block. No
factory is ever dropped.

A body is third-party text. The fence cannot be closed from inside: the
closing marker of a body becomes text on the way in. After a compaction the
body of every live run is injected again, because the summary kept the work
and not the steps.

### The stop check

At the end of a turn, the closing steps of every engaged run are evaluated
against the observations of the session — the tool calls, the shell
commands and their results, the state of the working tree, and the work of a
subagent, which is mirrored as delegated evidence. The output of a shell
command is kept up to 16 KB from its start, because the evidence of a
session lives in memory until the session ends and a command can print a
hundred kilobytes; the cut is announced in the evidence.

A step with a `verify` predicate closes only on observed evidence. A step
with `attest: true` closes on the word of the model, which is the weaker
evidence and is reported as such. A step the user skipped with
`/factory skip` closes by the decision of the user. A run whose steps are
all satisfied closes as complete. A run with open steps sends **one**
combined reminder that names every factory and every open step, and the
loop continues the turn with it. After two reminders (`factories.max_reminders`)
the run closes as incomplete, and the report says which step was never
proven. A turn that was interrupted is not checked: nagging about a job the
user stopped is noise.

### The commands

| Command | Effect |
|---|---|
| `/factory <id> [args]` | Load a factory now; supersedes a run of the same scope |
| `/factory list` | Both libraries: id, scope, stage, triggers, trust, lint, usability |
| `/factory status [<id>]` | The runs in injection order, their steps and their evidence |
| `/factory why [<id>]` | Why each run is there, and the suppressed intent matches |
| `/factory show [<id>]` | The whole playbook; forces a full injection |
| `/factory pause` / `resume` `[<id>\|--all]` | Suspend and restore without closing |
| `/factory skip [<id>] <step> --reason <text>` | Record that a closing step is not required |
| `/factory off [<id>\|--all]` | Close as abandoned |
| `/factory check [<id>]` | Lint, a dry run of the intent matcher, a replay of the last mining |
| `/factory new [args]` | Interview the user and write a new factory |
| `/factory mine` | Draft a factory from the trace of this session |
| `/factory approve <id>` / `revoke <id>` | Approve a project factory for this project and this content, or revoke it |
| `/factory report [--json]` | The cross-session scoreboard |
| `/factory export [path]` | Write the redacted trace as JSONL, a replay fixture |
| `/factory forget [<session>\|current]` | Remove a persisted ledger |

A command is answered by the harness and is not a turn of the conversation:
the ledger is its record, and a resumed session does not pretend the harness
spoke. Three commands do reach the model, by turning into the prompt of a
run: an explicit load, the interview and the mining. `/factory` is a command
of the session before it is anything else: a skill of that name is shadowed.

### The metafactory

`/factory new` and `/factory mine` are playbooks that ship inside the
binary. The first is an interview of at most eight questions; the second
drafts a factory from the trace of the session — the engine's own log of
the prompts, the tool calls with their paths, the shell commands with their
exit status, and the factories that were activated. The mining reads the
trace and not the transcript, because a compacted conversation has already
lost the commands and the order that make a playbook accurate.

Neither writes a file. The model writes it with its normal write tool, under
its normal permissions, and `/factory check` reads it back and replays the
draft against the trace: a trigger that does not fire on the first relevant
event, or a closing step that no evidence in the trace can satisfy, is
refused with the reason.

### The check without a session

`benett --factory-check [<dir>]` lints a library and replays the
`tests/*.jsonl` fixtures of every factory, with no model and no key. It is
the command to run in CI before a trigger or a closing step is merged, and
it exits non-zero on an error.

### How the trust works

A factory of the user and a factory that ships inside the binary are the
user's own, and they are trusted. A factory of the project is committed with
a repository, so it is a third party: it is untrusted until the user
approves that exact content in that project, and an edit invalidates the
approval. An untrusted factory is never injected by intent or state; an
explicit load shows the file and asks for `/factory approve`. The approval
is stored under `~/.benett/factories/.state/trust.json`, keyed by the
canonical project path, and it is never read from the repository. An
untrusted project contributes no factory at all, the same rule its skills
and agents follow.

The harness never executes the content of a factory. Every command in a
playbook is run by the model through its normal tools and permissions, so
the permission layer is still the one that decides.

### The boundaries

A factory library can arrive inside a repository, so everything it contains
is treated as third-party input:

- **The project library is read only for a trusted project**, and a factory
  of it is used only after the user approved that exact content. The
  approval is bound to 128 bits of SHA-256, so an edit invalidates it. The
  trust store lives under `~/.benett`; nothing in a repository can approve
  a factory of that repository.
- **A library file is read as a regular file inside the library.** A link
  on the final component, and a path that resolves outside the library
  through a linked directory or a junction, is refused and reported. The
  read is capped: 256 KiB for a factory, 1 MiB for the library
  configuration, 8 MiB for a replay fixture. A file over the cap is not
  read.
- **A file with a control character is refused.** A playbook is prose; the
  escape sequences that repaint a terminal or reach its clipboard, and the
  bidirectional overrides that reorder the text on the screen, are not. The
  refusal names the code point and does not echo the character.
- **The evidence at rest is redacted.** The ledger and the trace are masked
  with the same credential patterns as the transcript before they reach the
  disk, and the ledger is readable by the user alone. The evidence keeps
  the paths of a tool call and drops its arguments, so the content of a
  written file is not held for the session, and the output of a shell
  command is kept up to 16 KiB from its start.
- **The factory tools belong to the parent.** A subagent never receives
  `factory_step`, `factory_show` or `factory_brief`: a child that could
  write a step would close the parent's check by claiming it. The work of a
  child still counts as evidence.
- **A command that names a file accepts a session id and nothing else.**
  `/factory forget` joins its argument into the state directory, so a value
  with a separator or a parent reference is refused rather than cleaned up.


### The configuration

```json
{
  "factories": {
    "disabled": false,
    "max_block_tokens": 4000,
    "max_reminders": 2,
    "max_trace_events": 2000,
    "sample_prompts": []
  }
}
```

Zero means the built-in default. A project may switch the factories off;
it may not raise the limits.

---

