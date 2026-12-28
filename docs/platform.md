# Cross-platform strategy and the headless event stream

[Architecture index](ARCHITECTURE.md)

## 12. Cross-platform strategy

| Concern | Approach |
|---|---|
| Paths | `path/filepath` everywhere; no string concatenation of separators |
| Shell | Platform-selected, declared to the model in the tool description |
| Line endings | LF in the repo, `core.autocrlf=input`; tools normalize on read |
| Env vars | Credentials come from the environment; `~/.benett` holds the user configuration, the global skills and the session transcripts, on every platform |
| Binary | `dist/{benett,benett.exe}`; CI matrix builds all three |
| Terminal | No ANSI-only assumptions beyond Bubble Tea's capabilities; no full-screen mode required for `--print` output |

`benett --print "<task>"` runs one task non-interactively and exits with the
final message on stdout. This is the mode used by CI, scripts and tests.

### Headless event stream (v1)

`benett --print "<task>" --format json` writes NDJSON events to stdout
instead of the human text, flushed per event. Text mode stays the default
and byte-for-byte unchanged; JSON is opt-in. The session identifier still
goes to stderr. `--quiet` suppresses only `tool_result` events.

Every event carries `"v":1` and `"type"`. The schema is versioned because it
is a public contract: a breaking change ships as v2. The events are
independent of resume, model and profile flags, and future capabilities such
as a fork or file attachments layer over the same stream without changing
it.

| `type` | Fields |
|---|---|
| `session` | `id` |
| `step_start` | — |
| `text` | `text` |
| `tool_started` | `id`, `name` |
| `tool_completed` | `id`, `name`, `args` (object; `args_error` string replaces it if marshalling fails) |
| `tool_result` | `id`, `name`, `output`, `error` (bool) |
| `step_finish` | `usage`, `cost_usd` |
| `notice` | `text` |
| `subagent_started` | `name` |
| `subagent_activity` | `name`, `activity` |
| `subagent_finished` | `name`, `usage` |
| `subagent_failed` | `name`, `error` |
| `error` | `error` |
| `run_finished` | `id` |

`usage` is `{input_tokens, output_tokens, cache_read_tokens,
cache_creation_tokens, unmeasured}`: raw provider counts, with the total
input equal to `input_tokens + cache_read_tokens + cache_creation_tokens`.
`unmeasured: true` says the provider gave no accounting. `step_finish` also
carries a top-level `cost_usd`: the estimated cost of that step in US dollars
under the model that served it (a skill or command model override included)
and the configured prices, or `null` when the model is unpriced or the usage
is unmeasured. It is additive in v1 and never
inside `usage`, which keeps exactly its five keys; `subagent_finished` has
no `cost_usd`.

`step_start` is emitted lazily before the first `text` or `tool_started` of
a step and before a `step_finish` of a step that had neither; `step_finish`
closes the step on `TokenUsage`. `ToolCallDelta` is ignored — script noise,
since `tool_completed` carries the full arguments. A command of the session
(`/factory`, `/btw`) or a provider that streams nothing returns its text
without stream events: the run emits `step_start` and `text` before the
terminator and no `step_finish`. `run_finished` is the last event on
success; `error` is the last event on failure (and the run exits non-zero,
with no `run_finished` after it). Tool output is emitted verbatim, the same
exposure as text mode; redaction is a separate concern.

---

