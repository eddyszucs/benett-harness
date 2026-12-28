# Providers

[Architecture index](ARCHITECTURE.md)

## 4. Providers

### Interface

```go
type Provider interface {
    Name() string
    Complete(ctx context.Context, req Request) (*Response, error)
    ContextWindow(model string) int
}

type Streamer interface {
    Stream(ctx context.Context, req Request, sink EventSink) (*Response, error)
}
```

`Request` carries messages, tool definitions, model id, max tokens, and
provider-specific options. `Response` carries content blocks, tool calls, stop
reason and usage.

### Anthropic format

- `POST {base_url}/v1/messages`, `anthropic-version: 2023-06-01`.
- Auth: `x-api-key` header, or `Authorization: Bearer` when configured.
- Content blocks, not string concatenation: `text`, `tool_use`, `tool_result`.
- Streaming: SSE with `content_block_delta`, `input_json_delta`,
  `message_delta`.
- Used by Claude models **and** MiniMax M3 (MiniMax exposes an
  Anthropic-compatible endpoint), and by the catalogue's Z.ai (GLM) and
  Moonshot (Kimi) endpoints.
- Preserved thinking on the Anthropic-format GLM and Kimi endpoints:
  thinking blocks are forwarded unmodified, as for Claude.

### OpenAI format

- `POST {base_url}/chat/completions`, Bearer auth.
- `messages` with `role`/`content`, `tools` as function definitions.
- Streaming: SSE with `choices[].delta`.
- Used by OpenRouter, OpenAI, Groq, vLLM, Ollama, LM Studio, the catalogue's
  Gemini-compatible, DeepSeek, xAI and Qwen endpoints, and any gateway that
  speaks OpenAI.

Wire quirks of the compatible endpoints:

- `reasoning_content` is captured from the response and replayed on the
  assistant turn; DeepSeek, GLM and Kimi require it when tools are present.
  Ollama names the same text `reasoning`.
- Gemini's compatible endpoint omits the tool-call `index` in streaming chunks
  (calls are paired by id and function name, with synthetic indices) and
  requires the `extra_content`
  (`thought_signature`) of a tool call to be replayed with it.
- xAI deprecates chat-completions in favour of its Responses API; benett uses
  chat completions and does not rely on `finish_reason`.

`reasoning_content` and the tool-call `extra_content` are persisted in the
transcript (redacted like every other field) and replayed on resume.
Anthropic-format thinking blocks are forwarded unmodified within a live
session but are not persisted across resume — the behavior benett already had.

### Output limits and truncated tool arguments

When `Request.MaxTokens` is zero, the Anthropic client sends the catalogued
`output_tokens` capped at 32768 — a smaller published limit is sent as it is,
never raised to 8192 — and falls back to 8192 when the model is unknown; the
OpenAI client sends the same capped value when catalogued and omits
`max_tokens` when the model is unknown, so local runtimes keep their own
default. A thinking budget still raises `max_tokens` to at least
`budget + 4096` (clamped to a known `output_tokens`).

A tool call whose argument stream is cut by the output cap (`max_tokens` on
the Anthropic stream, `length` on the OpenAI stream and non-streaming
response) is not treated as malformed JSON: the returned `BlockToolUse` keeps
its tool name and id, carries an empty `Input` and a pre-rendered additive
`Content.InputError` naming the tool, the bytes received and the stop reason,
and is emitted without a `ToolCallCompleted` sink event. A cut is recognized
from the JSON scanner's error position and message, so a cut after a
backslash, inside a `\u` escape, inside a number or inside a partial literal
counts like an unterminated string. The loop refuses the marked call with an
error tool result asking the model to split the content and retry. Genuine
invalid JSON (a bad byte inside the document) under any stop reason stays a
hard deterministic error, and a truncated server-tool block is never
salvaged: it hard-errors too, while a complete server-tool block is valid
and replays as usual.

### Retries and stream timeouts

Both clients share the retry machinery of `internal/provider/retry.go`
(`RetryPolicy`, `Do`, `HTTPStatusError`, `ParseRetryAfter`). The defaults
are five attempts, a 500 ms base delay, a 30 s cap on one delay and a 180 s
wall-clock elapsed budget per request (`DefaultMaxAttempts`,
`DefaultBaseDelay`, `DefaultMaxDelay`, `DefaultMaxElapsed`).

- **Retryable failures** are transport errors and the transient HTTP
  statuses 408, 409, 425, 429 and every status of 500 or above. A
  non-streaming 2xx body that breaks while it is being read (for example an
  unexpected EOF) is a transport failure and is retried. Bad requests, auth
  errors, decode failures and argument errors are reported on the first
  answer and never retried.
- **Delay**: a `Retry-After` header (delta-seconds, clamped when it would
  overflow a duration, or an HTTP-date) wins over the backoff when it is
  present, and a present `Retry-After` of zero (a zero delta or a past
  HTTP-date, carried by `HTTPStatusError.HasRetryAfter`) asks for an
  immediate retry instead of the backoff. Otherwise the delay is
  `BaseDelay<<attempt` capped at `MaxDelay` with equal jitter: half fixed,
  half scaled by the random source (a NaN random value counts as zero). The
  elapsed budget is measured from the first attempt and includes the
  duration of the attempts themselves; it is checked before sleeping, so a
  single in-flight attempt may exceed it. If the next delay would push the
  request past the budget, the last error is returned immediately without
  sleeping, and the last attempt never sleeps a backoff at all. Context
  cancellation stops the pause at once and the run returns
  `context.Canceled`.
- **Error text** keeps the legacy shape `<provider>: request failed (status
  N): <snippet>`; the snippet is capped at 512 bytes, redacted of the API
  key, and carried as an `HTTPStatusError` so callers can inspect the status
  and the `Retry-After` hint.
- **Stream idle timeout**: a streaming attempt is bounded by
  `DefaultStreamIdleTimeout` (120 s) of silence, covering both the wait for
  the response headers and the gap between two SSE lines. Every scanned line
  resets the watchdog, so a slow but flowing stream runs for as long as it
  needs. A stall aborts only the attempt, with `context.Cause` set to
  `provider.ErrStreamIdleTimeout`; the client returns
  `anthropic: stream idle timeout` or `openai: stream idle timeout` wrapping
  that sentinel.
- **Pre-emission retry rule**: the sink is wrapped in a tracker that records
  every call (`TextDelta`, the tool-call events, `TokenUsage`). A stream is
  retried only while nothing has reached the sink, the parent context is
  live, and the failure is not deterministic. Malformed stream events
  (`json.SyntaxError`, `json.UnmarshalTypeError`), an over-long event
  (`bufio.ErrTooLong`), invalid tool-call arguments and protocol-shape
  errors (an argument delta without a tool call start) are deterministic
  and never retried; in a non-streaming `Complete`, a body that breaks
  while reading is retryable while a decode error is not. Before any emission, transport errors, a missing
  completion signal, an in-stream `error` event and an idle timeout are
  retryable; once anything was emitted, failures are returned as they are
  rather than replaying a partial answer.
- **`stream_options` refusal** (OpenAI format): a gateway that rejects
  `stream_options` is retried without the option inside the same attempt,
  only while nothing was emitted; the refusal is remembered for the
  remaining attempts of that Stream call, so the optional field is sent only
  until it is refused once. The attempt budget counts attempts, not HTTP
  requests: the fallback adds at most one extra HTTP request per Stream call
  (worst case `MaxAttempts+1` HTTP requests). The response is marked
  `Usage.Unmeasured` only when the fallback carried no usage chunk; a
  fallback that reports its own usage stays measured.
- **Web search double-bill**: a request that fails after the provider
  already ran a server-side search and is then retried may be billed for the
  search again. The retry decision looks at the transport and the stream,
  never at the content of the request, and does not special-case
  `web_search`.
- **Redirects on credential-bearing HTTP clients**: the provider clients
  (both the complete and the streaming client of each wire format), the MCP
  HTTP transport, the credential-carrying OAuth calls (dynamic client
  registration, the code exchange and the refresh token POST) and the Brave
  search client install `internal/httpguard.CheckRedirect`. A redirect is
  followed only when the target has the same origin as the first request —
  scheme, hostname and effective port (explicit port, or 80/443 by scheme) —
  and a chain longer than ten hops is refused; a non-http(s) target is
  refused. Every refusal
  returns `http.ErrUseLastResponse`, so `http.Client.Do` returns the 3xx
  response with a nil error, which each callsite already turns into a
  non-retryable status error and closes the body. The provider clients
  classify the refusal by the response status, so a truncated 3xx body is
  non-retryable too. That sentinel is
  deliberate: a custom error would surface as a transport failure, which the
  provider retry classifies as retryable, and the refused redirect would be
  requested again up to the attempt budget. With the sentinel the refusal is
  exactly one request. The OAuth discovery GET (it carries no credential)
  and the `doctor` probe keep the default client; `web_fetch` has its own
  redirect guard (five hops, host guard on every hop).

### Image blocks

`provider.Content` carries an additive `BlockImage` with `MediaType` (the
MIME type) and `Data` (the raw bytes); `Text` holds the display path of the
source file. Image blocks appear only in user requests — response parsing is
unchanged, and the request paths of `Complete` and `Stream` share the
translation.

| Format | User-message image encoding |
|---|---|
| Anthropic | `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"<base64>"}}` |
| OpenAI | content part `{"type":"image_url","image_url":{"url":"data:image/png;base64,<base64>"}}` |

An OpenAI-compatible model that is text-only rejects the part provider-side;
the run error is the provider's answer. The transcript never stores the
bytes: recording a user message replaces the block with
`<image path="..." media_type="..." bytes="...">`, the compaction summarizer
reads the same placeholder, and a resumed session rebuilds the message as
text, so an image survives only in the live conversation.

### Model routing

A model string is `provider/model` (e.g. `minimax/MiniMax-M3`,
`anthropic/claude-sonnet-4-5`). A bare model resolves against the default
provider. An unknown provider or model → explicit error, never a silent
fallback.

### Provider catalogue

The embedded catalogue (`internal/provider/catalog.go`) names every provider
benett knows, with its wire format, default API root and key environment
variable:

| Provider | API type | Base URL | Key env |
|---|---|---|---|
| `anthropic` | anthropic | `https://api.anthropic.com` | `ANTHROPIC_API_KEY` |
| `minimax` | anthropic | `https://api.minimax.io/anthropic` | `MINIMAX_API_KEY` |
| `zai` | anthropic | `https://api.z.ai/api/anthropic` | `ZAI_API_KEY` |
| `moonshot` | anthropic | `https://api.moonshot.ai/anthropic` | `MOONSHOT_API_KEY` |
| `openai` | openai | `https://api.openai.com/v1` | `OPENAI_API_KEY` |
| `openrouter` | openai | `https://openrouter.ai/api/v1` | `OPENROUTER_API_KEY` |
| `gemini` | openai | `https://generativelanguage.googleapis.com/v1beta/openai` | `GEMINI_API_KEY` |
| `deepseek` | openai | `https://api.deepseek.com` | `DEEPSEEK_API_KEY` |
| `xai` | openai | `https://api.grok.com/v1` | `XAI_API_KEY` |
| `qwen` | openai | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1` | `DASHSCOPE_API_KEY` |
| `ollama` | openai | `http://localhost:11434/v1` | none (`auth: "none"`) |

`zai` uses the Anthropic endpoint because Z.ai officially verifies it for
Claude-Code-shaped agents; its OpenAI coding endpoint is the alternative.
`gemini` is the OpenAI-compatible endpoint only — there is no native Gemini
client, since the compatibility layer is officially beta and a native client
would be a third wire format. `xai`'s base URL is the current canonical
host; `https://api.x.ai/v1` is legacy-documented and remains a configuration
override. `ollama` has no catalogue models: local tags are the user's.

`config.Default()` ships `anthropic`, `minimax`, `openrouter` and the `ollama`
preset. The first three are the long-standing backends; `ollama` ships there
because a key-less local endpoint cannot be introduced by `/connect`. Every
other catalogue provider — `openai` included — is catalogue-only: it enters
the configuration when `/connect` (`SaveAPIKey`) writes it to the user
config. `SaveAPIKey` for `ollama` writes `auth: "none"` and stores no key.

The model catalogue is the committed models.dev snapshot
(`internal/provider/models_snapshot.json`), embedded in the binary and
regenerated with `go run ./scripts/generate-model-snapshot`. Each record
carries the context window, the separate input-token limit when the source
publishes one, the output-token limit, reference prices, the reasoning kind
(`none`, `toggle`, `effort` or `budget`), the effort levels the source
reports and the canonical models.dev id. The snapshot maps the models.dev
providers onto the routing names above; deprecated models are excluded, and
when a model is served both natively and through an OpenRouter mirror the
native record wins the deduplication (the mirror id stays resolvable as an
alias). Nothing is fetched at runtime: sessions work offline and the
snapshot is versioned with the binary. Live probing of a provider's model
list is listed as future work and is not implemented. A config-declared
provider and its models always appear in the picker.

Capabilities are resolved by `CapabilitiesFor(provider, model)` (snapshot
first, legacy family heuristic as a demoted fallback) and
`ResolveCapabilities(provider, model, override)`, which layers the
configuration override (`context_window`, `effort_levels`, `default_effort`)
over the resolved record.

### Context windows

The context window resolves strictly in this order: the session-only override
set with `/context`, the window declared in the configuration, the embedded
snapshot context window, then the provider's built-in table. The order is
strict because a wrong window feeds straight into compaction. The window
drives compaction, never the other way round.

When the snapshot publishes a separate input-token limit for a model (45
models, e.g. `openai/gpt-5.6`: context 1,050,000, input 922,000), the loop
derives a compaction window of `min(input, context)`, recomputed at
construction, on `SetModel` and on `SetContextWindow` — with a session
override active the compaction window is `min(input, override)`. The context
window is unchanged: `Loop.ContextWindow()` (and the status bar, `/usage`,
the `/models` picker and the `/context` presets) keeps context semantics;
the input limit only lowers the compaction threshold, and subagents inherit
the same input-limit lookup.

`/context [auto|<tokens>]` sets a session-only override; a positive integer
token count only (an invalid value is refused with the usage note), and
`auto` (or `off`) clears it back to the config > snapshot > provider
resolution. The picker presets are auto, 32k, 64k, 128k, 200k,
256k, 512k and 1M, plus the current override when it is not a preset. An
explicit override survives switching model (`SetModel` keeps it) until it is
cleared; it is recorded in the transcript as `model_switch.context_window`,
restored on resume, and inherited by subagents (a child gets its parent's
effective override). It shows as `(override)` in the `/models` picker's
current row, in `/usage` and in the status bar.

The catalogue (`CatalogProviders`, `CatalogModels`, `CatalogWindow`) is
embedded in the binary from the models.dev snapshot and is not fetched from a
network model database at runtime, so sessions work offline. The snapshot is
regenerated with `go run ./scripts/generate-model-snapshot`; it excludes
deprecated models and keeps the native record when a model exists natively
and as an OpenRouter mirror. It is not the whole model list of any provider;
a config-declared provider and its models always appear in the picker. A
model with neither a snapshot record nor a configuration declaration falls
back to the legacy family heuristic.

### Sign-in and the provider registry

Sign-in is an API key pasted into `/connect` (masked input) or an environment
variable. Browser OAuth subscription flows are **not implemented**: the
supported providers are key-based, so the user pastes a key or token from the
provider console. `SaveAPIKey` reads `~/.benett/config.json` as a generic JSON
object (preserving unrelated keys), creates `providers.<name>` with the
catalogue defaults (`api_type`, `base_url`, `api_key_env`, existing fields
preserved), sets `api_key`, and replaces the file atomically with mode 0600.
The key lives in the user config only — never in project config, a transcript,
a note or a log. `benett connect <provider>` does the same with one line from
stdin and never echoes it. The effective auth of a provider comes from the
catalog and the user configuration only: a catalog entry such as Ollama, or a
user entry with `auth: "none"`, accepts an empty key and stores no key (a
non-empty key for a user entry configured auth "none" is refused rather than
discarded). A project configuration's `auth`, `base_url` and `api_key_env`
are never consulted, trusted or not, so a repository cannot make `/connect`
discard a key or copy its endpoint into the user configuration.

At Build the composition root constructs the provider of the configured model
and a `provider.Registry` of every configured provider that has a usable
credential (a key in the environment or user config, or `auth: "none"`).
"Configured" in the picker means present in that running registry: a key saved
during a session needs a restart before the provider can be switched to.

### Mid-session switching and effort

`Loop.SetModel` switches the model mid-session; the conversation is untouched
and only the model and context budget of the following calls change. A
qualified id may move to another provider in the running registry (the loop's
provider client is replaced and the server-web-search decision resets); a
bare id stays within the current provider. Switching to an unconfigured
provider is an error that says to run `/connect` first.

`Loop.SetEffort` accepts the canonical vocabulary
`off|none|minimal|low|medium|high|xhigh|max`, validated by
`config.NormalizeEffort`: `off` and the empty string normalize to `""`, while
`none` is a distinct explicit level some providers accept, not an alias for
`off`. The loop stores the normalized requested level verbatim and never
clamps it; clamping happens at send time only, so a later model switch keeps
the setting. `SetEffort` reports whether the wire would send anything for the
current model and level (`EffortSendableFor`, inferring the wire format from
the embedded catalog), and the unsupported path is not an error: the setting
is kept and the wire layer sends nothing. The session layer owns the
override-aware and wire-format-aware answer: `app.Session.SetEffort` calls
`EffortSendableForFormat` with the configuration override
(`CapabilityOverrideFor`) and the provider's `api_type` (falling back to the
catalog by provider name, else unknown), so a declared `effort_levels` list
or a custom provider's format changes what the `/effort` picker and its notes
report; `Loop.SetEffort` answers standalone without a configuration override.

`provider.Request.Effort` is one additive field; subagents copy the parent's
model, provider and effort at spawn. The effort picker shows `off` plus the
levels resolved for the current model (the configuration override wins over
the snapshot), format-aware: an `effort` record, or a `budget` record with
levels, shows its levels, dropping `none` when the wire does not send it
(every format but OpenAI); a `budget` record without levels shows the legacy
`low,medium,high` choices only on the Anthropic wire (the OpenAI wire sends
nothing for it); a `toggle` or reasoning-less model offers `off` only. The
picker preselects the stored session effort when the model offers it, else
the clamped `default_effort` of the model when offered, else the clamped
stored level, else `off`. `default_effort` is a picker preselect hint and
informational only: selecting it still goes through `SetEffort`, and an
empty requested effort is never sent in its place.

The default effort is persisted: the `--effort` flag, then `BENNETT_EFFORT`,
then the last effort recorded by a resumed transcript, then the `"effort"`
config key. An unknown value fails the config load or the flag loudly; `off`
clears the effort set by a lower layer and `none` is a distinct level. A
recorded effort is normalized on resume, so the legacy `low`/`medium`/`high`
transcripts keep working.

Effort is applied only where the wire format supports it. A snapshot record,
and a heuristic record whose effort levels came from a configuration
override (`Configured`), are translated by the kind and levels of the
capability record; a model the snapshot and the configuration do not know
keeps the legacy family heuristic byte for byte. The legacy mappings live in
`provider.LegacyThinkingBudget`, `provider.LegacyMappedEffort` and
`provider.LegacyReasoningEffortValue`, which both clients and the
sendability check call, so the two cannot drift.

Snapshot and configured records, by `reasoning_kind`:

| Reasoning kind | Anthropic format | OpenAI format |
|---|---|---|
| `effort` (with levels) | clamped level verbatim in `output_config.effort`; on `zai` also `thinking: {type: "enabled"}`; `none` sends nothing | clamped level verbatim in `reasoning_effort` (including `none`) |
| `budget` (Claude, Qwen, ...) | `thinking: {type: "enabled", budget_tokens}`: with levels the clamped level selects the budget (clamped `none` sends no block), without levels the normalized requested level does | only when the record carries effort levels: clamped level verbatim in `reasoning_effort` (including `none`); a budget record without levels sends nothing |
| `toggle` (MiniMax M3, ...) | nothing; on `zai` any explicit non-none level turns `thinking: {type: "enabled"}` on | nothing |
| `none` | nothing | nothing |

MiniMax effort-kind records (for example `MiniMax-M3.1-Flash` and M4) send
`output_config.effort` on the Anthropic wire.

Claude thinking budgets are `minimal` 1024, `low` 2048, `medium` 8192,
`high` 32768, `xhigh` 49152 and `max` 65536; `none` sends no block. A
snapshot record's `output_tokens` caps the budget at `output_tokens - 1`.
The generic 32000 cap applies only to the extended levels (`minimal`,
`xhigh`, `max`); the legacy `low`/`medium`/`high` budgets are wire contract
and `high` stays 32768. `max_tokens` is raised to `budget + 4096` when it
would not sit above the budget (and clamped to `output_tokens` when the
record publishes one).

Legacy heuristic fallback for a model absent from the snapshot and not
configured:

| Model family | Wire mapping | Notes |
|---|---|---|
| `claude-*` (Anthropic format) | `thinking: {type: "enabled", budget_tokens}` | Budget `low` 2048, `medium` 8192, `high` 32768 (`none`, `minimal`, `xhigh`, `max` send nothing); `max_tokens` is raised to `budget + 4096` when it would not sit above the budget |
| `glm-*` (Anthropic format) | `thinking: {type: "enabled"}` (no budget) + `output_config.effort` | Effort mapped `low`→`low`, `medium`→`high`, `high`→`max`; other levels send nothing |
| `kimi-*` (Anthropic format) | `output_config.effort`, no thinking block | Same mapping as `glm-*` on the Anthropic wire |
| `o*`, `gpt-5*` (OpenAI format) | `reasoning_effort` level verbatim | Any canonical level (`none`, `minimal`, `xhigh`, `max` included) |
| `gemini-*` (OpenAI format) | `reasoning_effort` level verbatim | The server maps it to `thinking_level`/budget |
| `deepseek-*` | `reasoning_effort` level verbatim | Server accepts `none\|low\|high\|max` and aliases `medium`→`high` |
| `grok-*` | `reasoning_effort` level verbatim | Any canonical level |
| `qwen*` | `reasoning_effort` level verbatim | The server aliases values such as `medium` |
| `glm-*`, `kimi-*` (OpenAI format, custom gateways) | `reasoning_effort` mapped `low`→`low`, `medium`→`high`, `high`→`max` | GLM-5.3/5.4 and Kimi reject `medium`, hence the mapping; other levels verbatim |
| MiniMax, `gpt-4o`, Ollama (any local model), other families | nothing sent by the heuristic | The setting is kept; `/effort` reports "not supported by <model>" |

Ollama never receives an effort, whatever its record says: local models take
their own effort strings and the harness does not send one blindly. MiniMax
M3 is a `toggle` record: its thinking is server-side behaviour with no
request knob, so it receives neither a thinking block nor an effort field and
the picker offers `off` only. MiniMax effort-kind records are translated by
the capability path above and send `output_config.effort` on the Anthropic
wire.

The supported flag mirrors these wire rules exactly and is wire-format-aware
(`EffortSendable(record, found, provider, apiType, model, requested)`;
`EffortSendableFor` infers the format from the catalog, and
`EffortSendableForFormat` takes it from the configuration): `off` (empty) is
always supported because nothing is sent; Ollama is unsupported for any
non-off level; on the capability path an `effort` record, or a `budget`
record with levels, is supported when the clamp yields a level, except that
`none` is unsupported on every format but OpenAI; a `budget` record without
levels is supported only on the Anthropic wire for a canonical level other
than `none`; a `toggle` record only on the Anthropic wire of `zai` for a
non-none level; and the heuristic path mirrors the legacy wire (Claude
through `LegacyThinkingBudget`, GLM/Kimi through `LegacyMappedEffort` on the
Anthropic wire; `SupportsEffortFor` with the Claude exclusion and
`LegacyReasoningEffortValue` on the OpenAI wire; an unknown format sends
nothing). `SupportsEffortFor(provider, model)` remains the coarser
provider-aware family check.

---

