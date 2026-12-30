# MCP

[Architecture index](ARCHITECTURE.md)

## 8. MCP

- Transports: **stdio** (subprocess, JSON-RPC over stdin/stdout) and
  **streamable HTTP**.
- Servers are started lazily on first use, or eagerly at startup if
  `--mcp-eager` is passed.
- Tools are named `server/tool` in the configuration and in diagnostics; on
  the provider wire they use a provider-safe alias, because a slash is not a
  valid Anthropic or OpenAI-compatible tool name.
- The tools of a server are deferred by default: registered, but their
  schemas stay out of the provider's tool definitions until the model loads
  them with `search_tools`, and a call made before loading fails with an
  error that points at `search_tools`. `"always_load": true` on the server
  opts out.
- Server stdout that is not valid JSON-RPC is captured as the server's log
  channel and shown in the TUI, not parsed.
- A server that fails to start is reported and skipped; it never blocks
  startup.
- The HTTP transport follows only same-origin redirects, keeps custom headers
  on that hop, and refuses a cross-origin or over-long chain (see the
  redirect policy in the retry section of §4). The credential-carrying OAuth
  calls of the server use the same policy; the discovery GET does not carry
  a credential and keeps the default client.
- Connection errors surface as tool errors naming the server.

### The decisions of the MCP layer

**Where the servers are.** `.benett/.mcp.json` for the project and
`~/.benett/.mcp.json` for the user, in the format of Claude Code:
`{"mcpServers": {"name": {"command": ..., "args": [...], "env": {...}}}}`
for a stdio server and `{"type": "http", "url": ...}` for an HTTP one. A
project server shadows a user server of the same name. A file that does not
parse is reported and the other servers are still loaded: one broken file
must not stop a session.

**The two eras of the protocol.** The protocol has two shapes, and a client
that speaks only one of them fails against half the servers in the wild:

- The **modern** era (revision 2026-07-28) has no handshake. Every request
  carries the protocol version in its `_meta`, the version is negotiated per
  request, and the server answers a request it cannot serve with the error
  `-32022`, which names the versions it does support.
- The **legacy** era (revision 2025-11-25 and earlier) opens with an
  `initialize` handshake and the `notifications/initialized` notification.

The client probes with `server/discover` and falls back to the handshake
when the server does not answer it, which is the pattern the specification
describes for a client that speaks both. A server that answers the probe
with a version error is modern and does not support the version this build
asks for; the versions it names are tried.

**What "lazily" means.** The servers are started when the session first
needs their tools — the first request — not when the session starts. A
terminal session that sits idle for an hour does not hold three subprocesses
open for an hour. `--mcp-eager` starts them at the startup instead, so
their tools are known before the first request and the help overlay lists
them from the first frame.

**What a tool of a server is worth to the permission layer.** Nothing: the
harness cannot know what a tool of a third party does, so it asks. An MCP
tool is not in the read-only set and not in the edit set, so it prompts in
the default mode and is refused in an unattended run. Approving a spawn of
a subagent is a different thing — see §9.

**What a broken server does.** It is reported and skipped. The report names
the server and carries the tail of its log, because a server that wrote why
it stopped is the difference between a report the user can act on and one
they cannot. The other servers come up, and the session is a session.

**The name of a tool.** The original name is `server/tool`, because two
servers may have a tool of the same name and the model has to know which
server a tool belongs to. A provider-safe alias is what the model actually
calls: unsupported characters become underscores, the name is limited to the
shortest provider maximum, and a truncated or rewritten name carries a short
hash of the original so two tools cannot collide. The original spelling stays
in the description and diagnostics. A model that forgets the server and calls
the bare name receives an error naming the alias that does exist.

**The tools of a server are deferred by default.** Every tool an MCP server
exposes is registered as deferred: named in the catalog block of the system
prompt, but its schema is withheld from the provider's tool definitions
until the model loads it with `search_tools`, and a call made before loading
fails with an error that points at `search_tools` (see §3, "Deferred tools
and `search_tools`"). A server whose `.mcp.json` entry sets
`"always_load": true` (the `always_load` field) opts out, and its tools are
offered eagerly; the built-in tools are never deferred. The loaded state is
sticky for the session and is not rebuilt from the transcript on resume.
`annotations.readOnlyHint` is a scheduling hint for parallel batches only —
it never bypasses permission, and loading a schema changes no permission
decision: the prompt of an MCP tool is the same before and after it is
loaded.

**A server that changes its tools.** A server may send
`notifications/tools/list_changed`. On a **stdio** server the notification
is seen end to end: the harness re-lists that server's tools and replaces
them in the registry in place — the tools that remain keep their slot and
their loaded-by-name state, the tools that disappeared leave the registry
(and the loaded set on the next request), and the order of the registry
stays stable. On an **HTTP** server the limitation is plain: the client
never opens the standalone GET event stream of the protocol, so it sees
only a notification that rides the event-stream response of a request; a
`list_changed` pushed on the standalone stream is not received. Refreshes are
single-flight per server: a notification that arrives while a refresh of that
server is in flight is dropped, which also breaks self-trigger loops where a
refresh's own `tools/list` response carries the notification.

**What doctor reports.** For each MCP server, `benett doctor` prints the
tool count and the estimated schema tokens, split into deferred and eager
definitions (`provider.EstimateTokens`: the JSON bytes divided by four, an
estimate and not a tokenizer). It warns when the eager definitions of an
`always_load` server exceed about 20k estimated tokens: those are the
schemas that deferral would withhold, and `always_load` sends them on every
request.

**A batch file is not a program.** On Windows a `.cmd` or a `.bat` is run
by the command interpreter, and the interpreter does not unquote its
arguments the way the C runtime does. The command line of such a server is
therefore built by hand and handed to the interpreter as it is, because the
quoting of `os/exec` is wrong for it. This is the difference between
`npx`-style servers working on Windows and not working at all.

**A server does not inherit the environment of the harness.** A stdio server
gets an allowlist and not the whole environment of the process: `PATH`,
`HOME`, `USERPROFILE`, the temporary directories, the variables of the
system on Windows, `SHELL`, `LANG`, `LC_ALL` and `TERM`. A variable whose
name says that it carries a credential is dropped even when it is on that
list — the rule is on the name and not on the value, because the harness
cannot know what a value holds, but a name that says "key" or "token" is a
credential everywhere. A server that needs a variable of the harness names
it in the `env` block of its own file, and that block wins over the list.

The filter prevents accidental inheritance; it is not a filesystem sandbox.
`HOME` and `USERPROFILE` remain visible, so a child process can read files
below them, including `~/.benett/config.json`. A project server is not
started at all until the project is trusted.

**The instructions of a server.** A server may return guidance in its
handshake. The harness keeps it for the user and shows it in the help
overlay as third-party text; it is not injected into the system prompt. A
server cannot write the rules of the session. This is a deliberate decision,
so the value is not silently discarded.

**The output of a tool of a server is data.** The description of the tool
and the output it returns were written by the server, and the server is a
third party: they may carry text that tries to steer the model. The
description of the tool says so before the description of the server, and
the output arrives inside the `<mcp_output>` fence of the harness — see §5.
A failure is fenced the same way: an error result and a JSON-RPC error
carry the words of the server, so they reach the model inside the same
fence, with the same notice, returned as the error of the call.

**Remote servers sign in with OAuth.** An HTTP server that requires
sign-in uses the authorization code flow with PKCE (S256), managed from the
command line (`benett mcp add`, `auth`, `logout`, `list`) and from `/mcp`
in the interface:

- **Discovery and registration.** The protected-resource metadata of the
  MCP server (`/.well-known/oauth-protected-resource`) names its
  authorization servers; the first is used, or the MCP server origin when
  there is none, and `oauth.auth_server_url` overrides the issuer. For an
  issuer the harness tries `/.well-known/oauth-authorization-server` and
  then `/.well-known/openid-configuration`; the error of a failed discovery
  names every URL tried. Discovery runs through the redirect policy of
  `internal/httpguard`: a redirect to another origin is refused, never
  followed. With `oauth.client_id` the client is
  pre-registered and its secret comes from the environment variable named
  by `client_secret_env`, which must be a dedicated `BENNETT_MCP_*`
  variable — never a provider key or another credential of the harness —
  and a project server may not name one at all: the field is stripped at
  load with a warning. Otherwise the `registration_endpoint` is used for
  dynamic registration, and a server with neither fails asking for
  `oauth.client_id`.
- **The flow.** `Authorize` listens on a loopback port
  (`127.0.0.1:<ephemeral>/callback`), generates the verifier and state,
  opens the authorization URL in the browser and waits for the callback. A
  wrong state or an `error` parameter aborts without a token exchange. When
  the browser cannot be opened or the callback times out (120 s), the paste
  fallback prints the URL and accepts the full redirect URL or the bare
  code (no state check; PKCE still binds the code to the verifier). The
  token exchange reports only the OAuth error code and description of a
  refusal, never the raw body of the answer.
- **Storage.** Tokens live in `~/.benett/mcp-auth/<server>.json`
  (directory 0755, file 0600, atomic temp-and-rename, one file per server,
  the name validated as a single file-name segment). The file holds the
  access token, the refresh token, the expiry, the client credentials and
  the token endpoint. Tokens never go to project configuration, logs,
  `mcp list` or errors.
- **Refresh and precedence.** A token within 60 s of expiry is refreshed
  before the request; a 401 triggers one refresh and one replay of the same
  request, and a second 401 is the error. A refresh answer without a
  refresh token keeps the stored one. A static `Authorization` header keeps
  working; when both exist, a stored OAuth token wins.
- **Trust.** The untrusted project `.mcp.json` is not read at all, so a
  project server or its `oauth` block cannot start a sign-in; only the user
  servers and a trusted project's servers are listed or authenticated.

---

