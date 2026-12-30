# Permissions

[Architecture index](ARCHITECTURE.md)

## 6. Permissions

```go
type Decision int
const (
    Allow Decision = iota
    Deny
    Prompt
)

type Manager interface {
    Decide(ctx context.Context, call ToolCall) (Decision, error)
    Remember(call ToolCall, allow bool, scope Scope) error
}
```

- `allowlist.json` is read at startup, written on "allow always".
- The allowlist is keyed by tool name and, for path-scoped tools, by path
  pattern.
- A project's allowlists — the committed `permissions.json` and the personal
  `permissions.local.json`, which lives in the project directory and can be
  shipped by a repository despite the git-ignore convention — are trusted
  only after the project is trusted; the user allowlist is always read.
- Git write operations are checked by a textual `gitGuard` that returns
  `Prompt`. Direct git calls, quoted executable names, common shell wrappers
  and command substitution are detected (the scanner descends into `$(...)`,
  backticks and process substitutions and walks the outer and inner
  segments), but an arbitrary shell can still hide a write behind an alias or
  a script. The guard is a strong safety check, not a sandbox; the
  documentation does not promise more than it can enforce.
- Shell commands are parsed by the shared scanner in `shellsplit.go` under the
  quoting rules of the platform shell: POSIX quotes and backslash escapes on
  POSIX, and on Windows the cmd.exe rules where single quotes do not protect a
  separator, backslash does not escape and a caret escapes the next byte
  outside double quotes. The scanner descends into `$(...)`, backticks and
  process substitutions (a single-quoted `$(...)` is literal in both modes).
  On POSIX a `#` at the start of a word begins a comment to the newline; the
  cmd.exe model has no comments, so `#` is ordinary there and a newline ends
  the segment and resets an open double quote or single-quoted span (cmd
  parses `/c` input line by line). On POSIX unquoted, unescaped redirection
  operators `&>`, `>&`, `>|`, `>>|`, `&>>` and `&>|` (so `2>&1` and `>|`) stay
  inside the segment they redirect; an escaped `>` does not attach the
  following `&` or `|`. In the cmd.exe model `&` and `|` are separators
  (except `&&`/`||`), so bare `&>` and `>|` are not combined operators, while
  handle duplication (`2>&1`, `>&2`) stays attached. cmd.exe has no
  `$((...))` arithmetic expansion, so `$((` in the cmd.exe model is
  unclassified (while the balanced span is still consumed); a leading `@` of
  a cmd.exe command line is stripped when normalizing the command word. A
  command the scanner
  cannot classify — an unterminated
  substitution, `$(<file)`, a here-document, a non-assignment word that
  concatenates an expansion with literal bytes, an opaque effective command
  word (a substitution, an unexpanded variable, `%NAME%` on Windows), an
  executor (`env`, `sh`, `cmd.exe`, `busybox`, ...) with a substitution or
  variable trigger in an argument's raw text even inside quotes, or a cmd.exe
  assignment with `%NAME%` — prompts through the shell substitution guard
  (`permission.ReasonShellSubstitution`) in the modes that ask, and is
  auto-approved in bypass mode; a git token in such a command prompts
  through the git guard first, bypass included. An arithmetic expansion
  carrying a command substitution (including one inside a nested `$((...))`,
  bounded by a recursion limit) stays unclassified but its inner commands are
  still extracted and scanned, so the git guard sees them. The git guard also
  treats a quoted redirection target attached to its operator and an
  unexpanded `$`/`%` in the subcommand slot as guarded; subcommands are
  matched case-insensitively and the conditional write flags cover
  `switch --create/--force-create` and `branch -f/--force/-M`.
- The textual guard is not a sandbox. Known limits: a shell `case` pattern can
  close a substitution early and defeat scoped rules for non-git commands;
  `%VAR%` in ordinary argument position and brace, glob and tilde expansions
  are not modeled; PowerShell or interpreter text beyond the raw executor
  triggers is not parsed; and an arithmetic expression nested past the
  scanner's recursion limit is unclassified and prompts.
- Plan mode is checked before the git guard: a plan-mode session denies every
  mutating call, including git.

### Scopes

One table knows, per tool, what a rule may be scoped to:

```go
var toolScopes = map[string]toolScope{
    "read_file":   {kind: scopePath, args: []string{"path"}},
    "write_file":  {kind: scopePath, args: []string{"path"}},
    "edit_file":   {kind: scopePath, args: []string{"path"}},
    "apply_patch": {kind: scopePath, patch: true},
    "read_files":  {kind: scopePath, args: []string{"paths"}},
    "ls":          {kind: scopePath, args: []string{"path"}, defaults: map[string]string{"path": "."}},
    "glob":        {kind: scopePath, args: []string{"path"}, defaults: map[string]string{"path": "."}},
    "grep":        {kind: scopePath, args: []string{"path"}, defaults: map[string]string{"path": "."}},
    "shell":       {kind: scopeCommand, args: []string{"command"}},
    "web_fetch":   {kind: scopeOrigin, args: []string{"url"}},
}
```

The table is the single source of truth for three things: which argument
carries the target of a call, whether a rule can be scoped to that target,
and what "allow always" is allowed to persist. A tool that is missing from
the table is a tool whose rules cannot be scoped, and that is a hole in the
safety model — not a detail.

`web_search` is not in the table: a search has no target to scope a rule
to, the way the tools of an MCP server have none. An approval of a search is
an approval of the search, and the rule names the tool.

`web_fetch` is scoped to the **origin** of the address — the scheme, the host
and the port — and not to the whole URL. An origin is matched as a string and
not as a path: a URL is not a file, and the rules of the filesystem do not
apply to it. The scope of a fetch is the one of the server it reaches, so a
rule about an origin covers every page of that server and no page of another
one. An address that cannot be parsed has no origin: the scope stays unknown,
and a deny rule against it fails closed.

`apply_patch` has no path argument: the patch names its targets. The
permission package scans the patch headers itself, because it must not
depend on the tools package.

An argument may carry one target or a list of them. `read_files` takes a
list of paths, and the scope holds one target per path: a deny rule fires
when one of them matches, and an allow rule covers the call only when all
of them match.

### Project trust

A project is untrusted until the user runs `benett --trust-project`. The
decision is stored under `~/.benett`, keyed by the canonical project path,
and is never read from the project. An untrusted project may tighten the
permission mode to `plan`, but contributes no providers, endpoints,
credentials, extra write roots, session retention, project allowlist, hooks,
MCP servers, plugins, skills or agents. The project's `AGENTS.md` files may
remain in the prompt as labeled repository context; they do not override the
critical rules.

`--trust-project` applies only to the directory the command line was invoked
in. A `--resume` of a session recorded in another directory, or a named
`--fork` of one, moves the session's working directory there; the flag then
neither grants trust nor persists an entry for that other project (the user
trust store still decides whether it is already trusted, and the explicit
decision belongs to the invoked project only). The comparison uses the same
canonicalization as the trust store, and any failure to canonicalize one of
the directories is treated as a mismatch, so the explicit decision never
falls through to another directory. A `--worktree` in the invoked project is
checked before the worktree substitution, so the flag still grants and
persists trust for the invoked project.

Trust does not extend to credential routing. Even after `--trust-project`, a
project configuration never supplies a provider's `base_url`, `api_key_env`
or `auth`, nor `web.search.base_url` or `web.search.api_key_env`. Those five
fields come only from the user configuration or a selected profile. Two
environment overrides exist, and only for the provider endpoint and key
value: `BENNETT_<PROVIDER>_BASE_URL` and `BENNETT_<PROVIDER>_API_KEY` (the
latter supplies the key value, not the `api_key_env` field). There is no
environment override for `providers.<name>.auth`, `web.search.base_url` or
`web.search.api_key_env`. The ignored project values are reported in
`ProjectWarnings`. A project may still set `model`,
`providers.<name>.api_type`, `providers.<name>.models`,
`providers.<name>.web_search`, and `web.search.provider`, `max_results` and
`timeout_ms`.

**Migration.** Move `providers.<name>.base_url`, `providers.<name>.api_key_env`
and `providers.<name>.auth`, and `web.search.base_url` and
`web.search.api_key_env`, out of `.benett/config.json` into
`~/.benett/config.json` or a user profile under `~/.benett/profiles/`. The
provider `base_url` can alternatively come from `BENNETT_<PROVIDER>_BASE_URL`,
and the provider key value (not the `api_key_env` field) from
`BENNETT_<PROVIDER>_API_KEY`; `auth` and the `web.search` fields have no
environment override. The web search key value is still read from the
environment variable named by the user-configured `web.search.api_key_env`
(default `BRAVE_SEARCH_API_KEY`).

### Path confinement

The permission layer and the file tools share `internal/workspace`. It
resolves the working directory and approved extra directories, resolves the
deepest existing ancestor of a write target, refuses a symlink or Windows
reparse point as the final component, and checks containment after
resolution. A write through a junction or symlink cannot escape the area.
`permissions.additional_dirs` is ignored from an untrusted project; a
trusted project may widen it.
On Windows, an existing path component carrying an 8.3 short-name suffix is
expanded to its long form where paths are compared for the same location
— sensitive-path canonicalization, protected-path checks and the project-trust
directory comparison — so a short spelling such as one coming from
`os.TempDir()` and the long spelling of the same directory compare equal; the
resolver's own output keeps the spelling it was given, because session,
snapshot, diff and allowlist matching rely on that spelling. During traversal
the resolver walks components literally: exact `.` is skipped and exact `..`
pops the current directory in every path form, extended/device included (an
accepted residual: the tools pre-resolve `..` through the same resolver, so
tool and permission agree). In the comparison layer a Windows intermediate
component drops exactly one trailing dot (two or more trailing dots, an
all-dot component such as `...`, and a trailing space stay literal; a
component before a trailing separator follows the same intermediate rule),
the final component drops trailing dots and spaces (a final `.. ` names the
directory itself and maps to `.`), and extended-length or root-local verbatim
paths keep their components verbatim apart from the final alternate data
stream cut (a root-only drive designator keeps its colon); device paths
follow the plain rules. Generic device or global-root namespaces
(`GLOBALROOT`, `Volume`, `PhysicalDrive`, pipes) are refused fail-closed
before canonicalization, including slash and mixed-separator spellings.

A model write target under a version-control directory (`.git`, `.hg` or
`.svn`) is refused in every mode, including `bypass`, and no allowlist rule,
session approval or "allow always" can pre-approve it. The check compares
path components relative to the containing root as whole names, case-folded
and with trailing dots and spaces trimmed (so `.git`, `.GIT` and `.git.`
match on every platform), while `.gitignore` and `.github` are ordinary
paths. On Windows an alternate data stream suffix is ignored in the
comparison too, so `.git::$DATA` is protected. Both the canonical target and the lexical absolute spelling of what
the model wrote are checked, so a symlink or junction named `.git` cannot
hide behind its target's name. The tools share the same predicate in
`workspace.ResolveForWrite`, so a direct call cannot bypass the policy.

This covers the file tools (`write_file`, `edit_file`, `apply_patch`) and,
for shell output redirections, the shell as well: `echo x > .git/config`
is denied like a file write into `.git`, and a redirection into a benett
configuration directory or a sensitive credential store is denied too. A
redirection to a target outside the allowed area (or one the policy cannot
resolve there: an expansion, a tilde, a glob) is a write of that target:
it prompts in the modes that ask and no allowlist prefix, ordered rule or
agent rule can pre-approve it; a session approval of the exact command and
bypass mode stand. A redirection inside the allowed area keeps the prefix
rule's decision. This is a textual guard like the git guard, not a
sandbox: paths a command merely names as arguments (`cp x /outside`,
`rm /outside/file`) are still the shell's own prompt and sandbox
decision, and the documentation does not claim more than it enforces.

### Sensitive reads

Model read tools are unrestricted inside the project but refuse a short list
of credential stores by default: `~/.benett`, SSH and cloud configuration,
keyrings, netrc and package-manager credentials, and on Linux the `/proc`
filesystem, which exposes process environments and memory (the resolver
follows `/proc/self` to `/proc/<pid>`). An explicit
`permissions.sensitive_paths_allow` names exceptions to the list; it is
ignored from an untrusted project and a trusted project may set it. This is a
defence against a prompt-injected read, not a claim that the shell or a child
process cannot read the same files. On Windows the comparison layer trims a
single trailing dot from intermediate components (two trailing dots or more
stay literal), trims trailing dots and spaces from the final component
(a final `.. ` maps to the directory itself), removes an alternate data
stream suffix from the final component, and expands 8.3 short names: `.ssh.`
(intermediate) and `.netrc::$DATA` or `.netrc.` (final) name the sensitive
paths, while an intermediate trailing space or `.. ` stays literal, verbatim
namespace paths keep their components verbatim, and device or global-root
namespace paths (including slash variants) are refused fail-closed. The
resolver's own output spelling is unchanged, and the tools pre-resolve any
alias form so the path opened and the path compared agree.

The directory walkers enforce the same policy entry by entry, not only on
the scope root: `grep`, recursive `ls` and `glob` skip a sensitive subtree
or file inside a broader root, and a non-recursive `ls` leaves a sensitive
entry out of the listing, while naming a sensitive root explicitly is
always refused with an error rather than an empty result, even when the
directory holds an allowed descendant. In a broader walk a directory that
is an ancestor of a `sensitive_paths_allow` entry is not skipped as a
whole: the walk descends into it, the allowed file passes, and the other
sensitive files stay refused; a regular file is never exempted just because
an allow entry is spelled below it. Each entry is canonicalized through the
shared `internal/workspace` resolver before the comparison, which resolves
`..`, symlinks and junctions in filesystem order, so a link followed by
`..` or a junction spelling cannot bypass the check; the per-entry
resolution has a cost on large walks, and a policy built without a resolver
falls back to lexical resolution. `workspace.within` folds case on macOS as
well as Windows, matching the case-insensitive filesystems, and on macOS
that fold must happen before the relative-path comparison so a
differently-cased parent component (`~/.SSH/id_rsa` for `~/.ssh`) still
matches. A policy whose working directory is inside `~/.benett/worktrees`
(an isolated worktree) allows that directory so its own checkout stays
readable; a policy rooted elsewhere gets no carve-out and treats the
worktree files as part of `~/.benett`.

### Decision order

1. A deny rule of the allowlists. A deny that cannot be evaluated refuses
   the call: a deny that is silently dropped is worse than a deny that is
   too eager.
2. A write through a symbolic link or reparse point, or an unresolved write
   target. `Deny`.
3. A write under a protected version-control directory (`.git`, `.hg` or
   `.svn`), and a shell output redirection into a protected tree (a
   version-control directory, a benett configuration directory or a
   sensitive credential store). `Deny` in every mode, including `bypass`;
   no rule, session approval or allowlist entry can pre-approve it. The
   path is checked in its canonical form and in the lexical absolute
   spelling the model wrote, so a symlink or junction named `.git` that
   points at a directory without that name is refused too. `apply_patch`
   resolves every operation before writing, so a patch that touches a
   protected path and an ordinary file is refused as a whole.
4. A sensitive read that the user has not allowed. `Deny`.
5. A write outside the allowed area. `Deny`.
6. Plan mode. Read-only, whatever the allowlist or an ordered rule says,
   including git.
7. The git write guard. `Prompt`, even in bypass mode, and no rule can
   pre-approve it.
8. A refusal of the session (a live human answer). `Deny`.
9. The shell redirection guard. A shell command whose output redirection
   targets outside the allowed area (or a target the policy cannot resolve
   there) `Prompt`s in the modes that ask, and no rule can pre-approve it;
   a session approval of the exact command stands, and bypass mode
   auto-approves the command.
10. The ordered rules of the active agent, last match wins. A matching rule
    decides: deny → `Deny`, ask → `Prompt`, allow → `Allow`. In bypass mode
    ask rules are skipped and only deny and allow rules decide.
11. An approval of the session.
12. The global ordered rules of the configuration, last match wins. In
    bypass mode ask rules are skipped here too.
13. An allow rule of the allowlists.
14. The shell substitution guard. `Prompt` in the modes that ask, and
    nothing a rule says can pre-approve it. Bypass mode auto-approves the
    command.
15. The mode default.

A per-agent rule is appended after the global rules, so it decides when it
matches and the global rules decide when the agent has no opinion. A
per-agent deny beats bypass mode, a session approval and an allowlist
allow; a per-agent ask still asks after a session approval in the modes
that ask. Bypass mode skips the ask rules of both lists: they neither
prompt nor decide, so the allow and deny rules around them decide and an
explicit deny still denies. A session approval or refusal is keyed by the
canonical target of the call, so the same file spelled with a different case,
a different drive-letter case or an 8.3 short name shares the decision. A
session refusal, plan mode, the git guard, a
sensitive read, a protected path and a write outside the allowed area all
stand above every ordered rule; the shell substitution guard stands above
every ordered rule in the modes that ask and does not prompt in bypass
mode.

An allow rule never approves a write outside the working directory, and no
allowlist entry can pre-approve one. A rule that cannot be scoped to a path
does not become an unscoped approval for an unknown tool: "allow always" on a
patch persists one rule per file the patch touches, while a tool of an MCP
server can be approved once or for the session. `web_search` is the documented
exception with no target; it can persist a rule that names the tool.

The `task` tool is in a class of its own: it needs no approval of its own,
because the call itself changes nothing and every tool the subagent calls
is decided on its own, with the same policy and the same approval as a tool
of the session. Approving the spawn would approve a write the user has not
seen yet. A deny rule still refuses it, and plan mode still refuses it —
plan mode is read-only, and a subagent may plan. The background agent tools
are in the same class: `agent_spawn` starts a child whose own calls each go
through the policy, and `agent_steer`, `agent_wait`, `agent_close` and
`agent_list` only reach the agents of the session. An approval prompt of a
background child goes to the same approver as the main thread.

The `todo` tool and the `plan` tool are in the same class: they change the
state of the session and nothing else. The plan asks the user in a modal of
its own, so a second question about the same plan would be noise. Plan mode
allows both of them: the task list is the list of the steps of a plan, and
the plan tool is the way out of the mode.

The mode is a field of the policy and it can change while the session runs:
an approved plan leaves the plan mode, and the writes that follow it are
allowed. The change survives the session — the harness cannot know when the
plan is done — and the approval of one plan is not the approval of the
next one, because the plan tool asks every time.

### Ordered permission rules

On top of the allowlists, every session carries an ordered list of
`allow` / `ask` / `deny` rules in the DSL
`<effect> <toolPattern> [(<scopePattern>)]`, last match wins:

- `toolPattern` is a segment-aware glob over tool names: `*` alone matches
  everything, `server/*` matches the tools of one MCP server.
- A non-empty `scopePattern` is matched against the target candidates of
  the call (the raw and resolved spellings of paths, the origin of a fetch,
  the segment of a shell command). Path globs split on `/`: `**` matches
  zero or more segments, `*`, `?` and character classes stay inside one
  segment. A command scope pattern is a plain wildcard.
- A path target outside the allowed area also has an `external:` candidate,
  so `external:**` matches it and `external:` names the boundary.
- A shell command is evaluated segment by segment after a quote-aware
  textual split on `&&`, `||`, `;`, `|`, `&` and newline, descending into
  command substitutions and flattening the outer and inner segments (outer
  before inner). Any deny refuses, any ask asks, every segment must be
  allowed for the call to be allowed (each segment by any matching rule, so
  `allow shell(a:*)` plus `allow shell(b:*)` approves `a && b`), and the
  deciding rule is the earliest segment with the winning effect. A shell
  segment is matched against both its text as written and its canonical word
  form (quotes, backslash escapes and cmd.exe carets resolved), so
  obfuscation such as `cu'rl' evil`, `c\url evil` or `c^url evil` still
  matches `curl:*` / `curl *`; allowlist shell rules use the same candidates,
  allow rules included. On Windows
  the split follows the cmd.exe quoting rules (single quotes do not protect a
  separator, backslash does not escape). When the scanner cannot classify the
  command, only unscoped rules may deny or ask (allow rules are filtered out
  before the last-match-wins choice, so a later allow cannot bury an earlier
  deny or ask), and an unscoped allow does not approve it: in the modes that
  ask the shell substitution guard prompts instead (bypass mode auto-approves
  it).
- An ordered allow obeys the same guard as an allowlist allow: it never
  approves a write outside the allowed area or a memory write.

The global list is `permissions.rules` of the configuration (validated when
the configuration is loaded; an entry may carry several `;`-separated
rules; an untrusted project's rules are ignored with a warning). A subagent
definition carries its own list in the `permissions` frontmatter field as a
`;`-separated string, parsed at spawn. The loop passes the rules of the
agent through the context (`permission.WithAgentRules`) so the `Manager`
interface is unchanged.

`Policy.DecideWithReason` returns the check that decided a call. Existing
checks keep their labels ("allowlist deny", "git guard", "shell substitution
guard", "plan mode", "session approval", "mode default", ...); an ordered
rule reports
`rule "<raw>"` or `agent rule "<raw>"`. The agent loop uses the reason in
the refusal message (`permission denied: write_file (agent rule "deny
write_file")`) and in `ToolCall.Rule` so the approval modal shows the
deciding rule. `/permissions` renders the mode, the global rules in order
and the allowlist counts in a read-only modal.

### Auto-review ("approve for me")

Auto-review is a layer in the agent loop, not a change to the decision
order of the policy. The loop hands a prompt to the reviewer only when it
is `Prompt` with reason `permission.ReasonModeDefault`, no plugin ask is
pending, and the loop has a resolved `agent.AutoReviewConfig` with
`Enabled`. A git guard prompt, a shell substitution guard prompt, an ordered
ask, a session refusal, plan mode and bypass mode are never the mode default
and never reach it — the git write guard always prompts a human (AGENTS.md
§9), and so does a shell command the scanner cannot classify in the modes
that ask (bypass mode auto-approves it).

`permission.CategoryOf` maps a call to `shell` (`shell`, `shell_output`,
`shell_stop`), `write` (edit tools and `memory_write` inside the working
directory), `external` (a write whose lexical target is outside it),
`mcp` (a name with `/`), `web` (`web_fetch`, `web_search`) or `other`.
The policy of a category is `allow`, `deny`, `ask` or `review`; every
category defaults to `review`. The configuration is
`permissions.auto_review` (`enabled` is a tri-state pointer so a layer can
switch the feature on or off; `categories` merge per key; an unknown
category or policy fails the load; an untrusted project's block is
stripped with a warning).

On `review` the loop makes one direct `Provider.Complete` call with no
sink, no tools and no conversation: the system prompt is the written
reviewer policy, the user message is JSON carrying the tool, category,
redacted and capped arguments and the working directory, and the answer
must be one JSON object `{"decision":"allow|deny|ask","reason":"..."}`.
The reviewer model is the session model unless `reviewer_model` names
another model of the same provider; an unresolvable model is an error.
The call has a 30 s timeout and its usage counts toward the session spend
without moving the measured context (like `/btw`). Any error, timeout,
`ask` verdict or unparsable answer escalates to the human approval modal.

Every auto-review decision appends a `permission_review` event with the
tool, category, outcome (`allowed`, `denied`, `escalated`) and reason.
The event is redacted, ignored by resume and the summary counts, kept by
the live fold and the export. If the audit append fails on an allow path
the allow is not taken and the prompt escalates to the human; a denial
stands without the audit because refusing is the safe direction. The last
denied call is remembered on the loop, and `Loop.ApproveLast` (the TUI
command `/approve-last`) records a session approval for it
(`permission.Remember` with `ScopeSession`) and clears it, so retrying the
call runs it without a second prompt. `/permissions` shows the enabled
state, the effective category policies and the reviewer model, and the
status bar shows `auto-review` while the feature is on.

### Allowlist format

The rules keep the Claude Code shape, so a permissions file written for
either tool works unchanged:

```json
{
  "allow": ["write_file(internal/app/app.go)", "shell(go test:*)"],
  "deny": ["grep(**/secrets)"]
}
```

A path pattern is matched against the target of the call in both spellings:
the way the model wrote it and its absolute form. A rule that names an
absolute path therefore holds however the model spells the path, and a rule
that names a relative path still holds for the relative call it was written
for. A `tool(prefix:*)` rule matches a shell command prefix, not a literal
colon, and a compound command must have every segment approved or denied as
appropriate. URL origins are lowercased, have a trailing dot removed and
normalize default ports before matching. A rule with an empty target
(`tool()`) is refused as malformed instead of becoming an unscoped approval.

---

