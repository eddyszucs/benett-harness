# TUI, cost, stats and the doctor

[Architecture index](ARCHITECTURE.md)

## 11. TUI

Bubble Tea, lipgloss for layout, bubbles for widgets.

Views:
- **Conversation** — the message stream: user messages, assistant text with
  live streaming, tool calls with a live status line, tool results collapsible.
- **Input** — multi-line editor with history and slash-command completion.
  `@file` completion lists from a per-session cached file list that
  refreshes in the background: the first `@` token of a session lists
  synchronously once, after that asking never spawns git on the typing
  path. Sending a prompt while a run is in flight queues it as a steer
  for the loop's next call (shown in the conversation at once) instead
  of refusing it; without a steer seam the prompt stays in the input
  with a note, as before.
- **Approval** — a modal over the conversation: tool, arguments, the diff if
  the tool writes, and the four choices.
- **Plan** — a modal over the conversation: the plan, wrapped and scrollable,
  and the two answers. Long plans are shortened only with an explicit marker;
  the user decides about the text that is on the screen.
- **Side question** — a modal over the conversation for `/btw <question>`:
  the answer comes from the context and the model of the session, is not
  kept in the conversation or the transcript, and can be copied or dismissed.
- **Session picker** — a modal over the conversation for `/sessions
  [query]`: recent sessions across projects newest first, live filter over
  names, titles and prompts, rename, archive, pin, delete, and enter opens
  the session as a tab or switches to its tab when it is already open.
- **Diff viewer** — a full-height modal for `/diff`: scope cycle
  (uncommitted, committed, base, all, last-turn), file navigation with
  hunk jump, split or unified view, mark-reviewed with a counter, and
  explicit markers for every cut-off; read-only, so it is allowed while a
  request is running.
- **Tab bar** — a row above the status bar with the numbered titles of the
  live sessions: the active one in the accent color, `●` for unread, `!`
  for a background run waiting for an answer. `alt+right`/`alt+left` (and
  `ctrl+tab`/`ctrl+shift+tab`) cycle, `alt+1`..`alt+9` select, `ctrl+w`
  closes; tabs are runtime-only.
- **Tasks** — the panel of the task list of the model, above the prompt: the
  steps and the state they are in.
- **Status bar** — model, context usage (`42% ctx`), branch, total tokens
  (`12.4k tok`), cache hit share (`cache 40%`, only when the session spent
  cache tokens), cost, bare mode name, working directory, session id and the
  right-aligned key hints (`Ctrl+O tools · Ctrl+P plan · /factory · /help`).

Key bindings are defined in one place (`internal/tui/keymap.go`) and rendered
in a help overlay: a binding that is not in the table does not exist, and a
binding in the table is documented. `?` or the built-in `/help` command opens
the help overlay, which lists the effective bindings, the built-in commands
and the plugins of the session. The conversation view must remain readable
when the terminal is 80 columns wide.

The mode is in the status bar, because the mode decides what the model may
do and it can change while the session runs: an approved plan leaves the plan
mode. `ctrl+p` (the rebindable `plan` action) toggles between the plan mode
and the mode that was active before; inside the sessions modal `ctrl+p` still
pins a session.

**Paste.** The prompt runs with bracketed paste enabled. Pasted text is
inserted literally into the composer: control runes are dropped, CRLF and a
lone CR become newlines, tabs are expanded to spaces, and a newline inside
the paste never submits — a leading or trailing newline stays in the prompt
and only Enter sends. The paste bypasses the key bindings, the `@`-file
completion (the list refreshes, it does not accept a candidate), the vim
motions and the `jj`
escape; in vim normal or visual mode it is dropped like any other
non-command key, and while a run is in flight it still fills the prompt.
Pastes are not capped by the eight-row composer height: the viewport follows
the cursor to the end. Single-line modal fields (`/connect` key, `/sessions`
filter and rename, `/export` path, agent steer) drop the newlines of a paste,
and the `/connect` key also drops whitespace, so a pasted newline never
triggers Enter. On Windows the session puts the console input into raw ANSI
byte mode and reads the console stream itself into Bubble Tea's ANSI reader
instead of coninput (which loses the bracketed paste markers and turns every
pasted newline into Enter); the original console mode is restored on exit,
and the external editor gets the console handed back for the length of its
run. On Windows, input reaches the composer through Bubble Tea v1's ANSI
reader, which preserves only (a) Latin-1 characters on single-byte locales
(including the UTF-8 code page, 65001) and (b) characters representable as an
exact double-byte character of the system code page on DBCS locales (932, 936,
949, 950) — on those locales a Latin-1 character outside the double-byte
repertoire becomes `?` too. Everything else — CJK on a single-byte locale,
emoji, smart quotes on a single-byte locale — becomes `?`. Redirected stdin
on Windows does not take this path and keeps a pre-existing mojibake for
non-ASCII input; every other platform is unaffected. Windows terminals
without bracketed paste still deliver a
pasted line break as a plain carriage return, which the editor reads as
Enter.

---

## 11a. Cost, usage stats and the doctor

**Per-model usage accounting.** The loop keeps `usageByModel
map[string]provider.Usage` beside the total `usage`, guarded by the same
`usageMu` mutex. Every call that spends tokens is attributed to its qualified
model: the main call in `call()`/`Run`, the compaction summarization call,
`SideQuestion`, and the auto-review reviewer call. A subagent's spend is
attributed to the child model: the runner's usage callback carries the child's
qualified model, while the total still grows by the child's aggregate. The
records in the transcript (`assistant_message` and `compaction` usages) carry
`Usage.Model`; a resumed session seeds the map from the live transcript
(`Transcript.UsageByModel`), falling back to the model in effect (the last
`model_switch` or the `session_start` model) for history that predates the
field, and "unknown" when nothing names a model. The transcript stores the
total input and the cached shares, so the seed reconstructs the uncached input
so `TotalInputTokens()` equals the recorded total.

**Pricing.** `CatalogModel` carries reference list prices per million tokens
(0 means unknown or free; the snapshot fills the prices of most models of the
catalog providers — Anthropic, OpenAI, Gemini, DeepSeek, xAI, Z.ai, Moonshot,
Qwen, MiniMax and the OpenRouter mirrors — and leaves at 0 only models whose
source publishes no USD price or that are free). `config.ModelConfig`
carries `price_input_per_mtok` / `price_output_per_mtok`, merged per field
when positive, plus the optional `price_cache_read_per_mtok` /
`price_cache_write_per_mtok` (the catalogue carries no cache rates; zero or
negative means unset, and a higher layer that omits them inherits the lower
one). `app.PriceFor` resolves a model's base price: a positive
config-declared input price (the pair) wins, then the catalogue, then
unpriced. `app.CachePriceFor` resolves the optional cache rates from the
config declarations, trying the qualified then the bare model key per field.
Cost is split: uncached input × input price + output × output price +
cache-read tokens × cache-read price + cache-write tokens × cache-write
price. An unset cache rate falls back to the input rate, so a model without
cache prices keeps the historical
`totalInputTokens × inPrice + outputTokens × outPrice` estimate. Runtime
`provider.Usage` keeps `InputTokens` uncached and the cache counters apart;
a stored transcript `Usage.Input` is the total, so its uncached share is
`max(0, input - cacheRead - cacheCreation)`. The same split convention holds
for the aggregates: `Loop.Usage` (seeded from `Transcript.Usage`) and the
per-model map sum the uncached input and the cache counters separately, so
`TotalInputTokens()` is the whole input and no consumer double-counts it.
A subagent's per-model split is merged into the parent map and its aggregate
into the session totals. The cache-write rate is a
single TTL-agnostic approximation: the five-minute and one-hour writes are
not priced apart. `Session.Cost` reports a complete dollar figure only when
every model with tokens has a price; `Session.SessionUsage` returns the
`tui.ModelUsageView` rows for the modal and `Session.Doctor` runs the checks.
The status bar and the `/usage` (aliases `/cost`, `/stats`) modal read those
per-tab functions; the modal row shows the cache read/write counts and the
hit ratio (`hit 40%`), and the status bar shows `cache 40%` once cache
tokens were spent. `RunStats` applies the same split pricing over
`ModelTotals`, where the stored input is likewise the total.

**Stats aggregation.** `session.Store.UsageTotals(since, workDir)` aggregates
the store without pricing: `[]ModelTotals` (model, input, output, cache
read/creation), `[]DayTotals` (local date, input, output) and the grand total.
Each transcript is streamed line by line (only compact usage entries are kept)
and folded like `LiveEvents`: a conversation rewind hides the usage after its
target, a redo restores it, and a conversation event after the rewind makes
the redo stale. A `workDir` filter compares the recorded working directory
canonically (links resolved, case-insensitive on Windows) and excludes a
session that recorded none. `app.RunStats` loads the configuration for the
prices, formats the text report (project base name only, last seven day
buckets, unpriced note) or the JSON report (nullable `cost_usd`, no project
name), and treats an unreadable configuration as no declared prices rather
than losing the usage.

**Doctor prober seam.** `app.RunDoctorChecks(ctx, paths, DoctorOptions)` runs
the setup checks: config load through the trust-aware loader, per-provider
credential presence (environment override, `api_key_env`, user-config
`api_key`; never the value), reachability through `ProbeFunc` (default: HTTP
GET, five second timeout, any HTTP status is reachable), MCP servers through
`MCPChecker` (default: load user and trusted-project `.mcp.json`, start with a
ten second budget and close again; disabled servers skipped; each server
reports its tool count with the deferred/eager split and the estimated schema
tokens, §8), the sessions
directory write probe, and the runtime info line. Tests inject `Probe` and
`MCP`; `runDoctor` is the writer seam that maps checks to `✓`/`!`/`✗` text or
JSON and to the exit code (`doctorExitCode`: 1 on any fail, else 0). The TUI
`/doctor` modal calls the same checks asynchronously through
`Options.Doctor`.

---

