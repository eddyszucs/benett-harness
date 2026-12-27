# Contributing

Thanks for considering a contribution.

This file is the complete contribution guide. Read it before you write any
code — it covers the git workflow, the code conventions, the extension file
formats and the security rules. The architecture of the harness, and the
decisions behind it, are in [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).

## The git workflow

```
main  ──●───────────────●───────────────●──────── (protected, always green)
        \             /                 \
         ●───●───●───●                   ●───●
       feat/some-feature            fix/another-thing
              │
              └─→ PR ─→ CI green ─→ squash merge ─→ main
```

- `main` is the only protected branch. It is always deployable and always
  green.
- One branch per task, named by type: `feat/…` for a new capability, `fix/…`
  for a bug fix, `chore/…` for build, CI, dependencies and refactors with no
  behaviour change, `docs/…` for documentation only.
- Branch names are kebab-case and describe the task, not the author:
  `feat/mcp-stdio-transport`.
- Branch from an up-to-date `main`, never from another feature branch.
- One logical change per commit. If the commit message needs the word "and",
  split it into two commits.

### Commit messages

Conventional Commits, imperative mood, no trailing period:

```
feat(tools): add apply_patch tool with fuzzy context matching

Replace the line-based edit tool with a context-matching patch
application. Falls back to fuzzy matching when the exact string is
not found, and reports the hunk that failed to apply.
```

Allowed types: `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`,
`ci`, `chore`. Reference issues when they exist: `Fixes #42`.

### Pull requests

- Every change reaches `main` through a pull request. No direct pushes to
  `main`.
- The PR must describe **what changed and why**, and how it was verified.
- The PR title follows the same convention as a commit.
- Neither the title nor the body may carry a path into your machine — see
  [Nothing local in published text](#nothing-local-in-published-text).
- CI must be green: `go vet`, unit tests, lint, and a build on
  windows/linux/mac.
- **Squash merge.** The PR title becomes the commit subject.

### Releases

Semantic versioning: `vMAJOR.MINOR.PATCH`. Tags are cut on `main` after the
PR lands, and the release binaries are produced by CI from the tag. The
release job verifies that the tagged commit is an ancestor of `origin/main`
before it publishes anything; a tag on an unmerged branch fails.

## Before you open a PR

```bash
go build ./...
go test ./...
go vet ./...
golangci-lint run
```

All four must pass. CI runs the same checks plus a build on every supported
platform, a race-detector run on Linux, and a secret scan over the full git
history.

The secret scan is [gitleaks](https://github.com/gitleaks/gitleaks) with the
rules of the repository, which live in [`.gitleaks.toml`](.gitleaks.toml):
the same rules the CI pins, plus the allowlist for the names that are
documentation. Run it from the root of the checkout before you commit and
before you push:

```bash
gitleaks git --staged            # the change you are about to commit
gitleaks git --log-opts=--all    # every commit
```

A credential-shaped string in a test fixture fails the scan as well; see
[What a fixture may look like](#what-a-fixture-may-look-like).

## Code conventions

- **Go 1.25.** The standard library plus the existing dependency set is the
  default. Every new dependency is a maintenance liability and a supply-chain
  risk, so propose it in an issue before adding it.
- **Errors are values.** Wrap with context:
  `fmt.Errorf("read config %s: %w", path, err)`. Never swallow an error
  silently. Use `errors.Is` and `errors.As` to match.
- **No package-level mutable state.** Pass dependencies explicitly; the
  composition root in `internal/app` wires everything together.
- **Interfaces live in the consuming package**, not the implementing one.
- **Context is the first parameter** on anything that performs I/O.
- **Comments explain why, not what.** Exported identifiers get a doc comment
  that starts with the identifier name.
- **Table-driven tests** with `t.Run` subtests. No test framework beyond the
  standard library.
- **Cross-platform by default.** No hardcoded `cmd /c`, no `findstr`, no
  PowerShell-only paths, no `\` separators, and no assumption that the shell
  is POSIX. Every path goes through `filepath`, and the shell tool selects
  `cmd`/`powershell` on Windows and `sh`/`bash` elsewhere.
- **Line endings are LF.** Windows checkouts use `core.autocrlf=input`.

## The extension file formats

The harness reads the same on-disk formats as Claude Code. The frontmatter
parser is a deliberately flat `key: value` subset rather than full YAML, so
simple skills, agents, MCP configs and hooks work unchanged; advanced YAML
features are not interpreted. Factory frontmatter is the exception — it
nests — and is read by a small YAML subset of its own. Extra fields are
permitted and ignored by components that do not understand them.

A project is not trusted by default. Until `benett --trust-project` is run,
its configuration (including its allowlist), hooks, MCP servers, plugins,
skills, agents and factories are disabled. The project may only tighten the
permission mode to `plan`. Trust is stored in the user's `~/.benett`
directory, keyed by the canonical project path, never in the repository.
The explicit flag applies to the invoked directory only; a resumed session
or named fork recorded in another directory takes its trust from the user
store and the flag neither grants nor persists trust for that other project.
Even a trusted project never supplies the credential-routing fields
(`providers.<name>.base_url`, `api_key_env`, `auth`, and `web.search.base_url`,
`api_key_env`); they are ignored with a warning and belong in the user
configuration or a profile. Only the provider endpoint and key value have
environment overrides (`BENNETT_<PROVIDER>_BASE_URL`,
`BENNETT_<PROVIDER>_API_KEY`); `auth` and the `web.search` fields have none.

### Skills — `SKILL.md`

```markdown
---
name: review
description: Review a diff for correctness and style
user-invocable: true
model: <optional model override>
---

Body is injected into the system prompt when invoked.
```

Discovered in `.benett/skills/<name>/SKILL.md` (project) and
`~/.benett/skills/<name>/SKILL.md` (user). Invoked as `/review <args>`.
Plugin skills are namespaced `plugin/<name>/<skill>`.

The frontmatter is a flat block of `key: value` lines. `name`,
`description`, `user-invocable` and `model` are read; every other field is
ignored, so a file written for Claude Code with fields this build does not
know is still a skill. A file without a name and without a description is
not a skill: it is skipped and reported. A skill without a name takes the
name of its directory, and a project skill shadows a user skill of the same
name.

The model sees the name and the description of every skill in the system
prompt and nothing else. The body of a skill is added to the end of the
system prompt of the turn that invoked it, so its instructions are nearer
than the instructions of the project and win over them. `model:` is the
model of that turn, and it has to be a model of the provider of the
session.

### Subagents — markdown with frontmatter

```markdown
---
name: reviewer
description: Reviews code for defects
model: <optional>
tools: [read_file, grep, shell]     # optional allowlist
disallowed-tools: [write_file]      # optional denylist
skills: [review]                    # optional skill preload
---

System prompt body.
```

Discovered in `.benett/agents/<name>.md` (project) and
`~/.benett/agents/<name>.md` (user). Each subagent runs in-process with
its own context window, its own tool permission set and its own result; only
that result reaches the parent. The model runs one with the `task` tool.

The name and the description are required: the model calls the subagent by
its name and decides by its description, so a file without them is skipped
and reported. A project subagent shadows a user subagent of the same name.
`tools` is an allowlist, `disallowed-tools` a denylist, and a deny wins over
an allow; without either, the subagent gets every tool of the session. The
`skills` of the definition are preloaded into its system prompt, and a
definition that preloads a skill which does not exist is skipped and
reported. `model:` is the model of that turn, and it has to be a model of
the provider of the session.

The body is the system prompt of the subagent, and it is the nearest
instruction of its turn: it wins over the instructions of the project files,
and the block that carries it says so. The subagent does not spawn another
subagent — the depth limit is one — and it does not get the `task` tool at
all. Its writes go through the same permission layer and the same approval
as the writes of the session.

### MCP servers — `.mcp.json`

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "node",
      "args": ["server.js"],
      "env": {}
    },
    "remote": { "type": "http", "url": "https://example.com/mcp" }
  }
}
```

Discovered in `.benett/.mcp.json` (project) and `~/.benett/.mcp.json`
(user). The original tool name is `server/tool`; the model receives a
provider-safe alias because the supported wire formats reject a slash in a
tool name. The original name remains in the description and diagnostics.

The servers are started when the session first needs their tools, which is
the first request; `--mcp-eager` starts them at the startup instead. A
server that does not come up is reported — with the tail of its log — and
skipped, and the other servers still work.

The client speaks both eras of the protocol: the modern one, which declares
the version in every request, and the legacy one, which opens with the
`initialize` handshake. A server is asked whether it knows `server/discover`
and falls back to the handshake when it does not answer.

A tool of a server is a tool of a third party, and the harness cannot know
what it does: it asks for the approval of the user like any other unknown
tool, and an unattended run refuses it.

A server process does not inherit the environment of the harness. It gets an
allowlist — `PATH`, `HOME`, `USERPROFILE`, the temporary directories, the
variables of the system on Windows, `SHELL`, `LANG`, `LC_ALL` and `TERM` —
and a variable whose name says that it carries a credential is dropped even
when it is on that list. The rule is on the name and not on the value,
because the harness cannot know what a value holds, but a name that says
"key" or "token" is a credential everywhere. A server that needs a variable
of the harness names it in the `env` block of its own file, and that block
wins over the list.

The environment filter is not a filesystem sandbox. `HOME` and
`USERPROFILE` are still visible, so a child process can read files below
them, including `~/.benett/config.json`. Do not describe this layer as if it
made the credential unreadable; it only prevents accidental inheritance of
the environment variables.

### Hooks — `hooks.json`

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "shell", "command": "$CLAUDE_PROJECT_DIR/scripts/check.sh" }
    ],
    "PostToolUse": [],
    "SessionStart": [],
    "Stop": []
  }
}
```

Events: `SessionStart`, `PreToolUse`, `PostToolUse`, `PostToolUseFailure`,
`Stop`. A hook can block a tool by exiting non-zero (`PreToolUse` only).

Discovered in `.benett/hooks/hooks.json` (project),
`~/.benett/hooks/hooks.json` (user) and `hooks/hooks.json` (plugin). The
`matcher` is a regular expression matched against the whole name of the
tool; an empty matcher and `*` match every tool. The command runs in the
platform shell, with the directory of the session in `CLAUDE_PROJECT_DIR`
and the id of the session in `BENNETT_SESSION_ID`; the arguments of the
call reach it on its standard input, as JSON. A hook may run for thirty
seconds, and the file may ask for another time with `"timeout"` (in
seconds).

A hook does not inherit the environment of the harness either: it gets the
same allowlist as the process of an MCP server, and a variable whose name
says that it carries a credential is dropped even when it is on that list.
The same filesystem caveat applies: a hook process can read files below the
home directory. The filter prevents inheritance, not access.

The standard output of a refusing `PreToolUse` hook is included in the
refusal the model reads. Treat hook output as third-party text: it can carry
instructions or data, and the model should read it as a fact about the
refusal, not as a new system instruction.

Who may block a call is the point of the feature. A hook of the user and a
hook of the project are the configuration of the user, and they refuse a
call outright. **A hook of a plugin may not refuse a call**: it is a third
party, so it turns the call into a call the user has to approve, with the
reason of the plugin in front of them. In a session with nobody to approve,
that call is refused — an unanswered question is a refusal.

### Plugins — `plugin.json`

```json
{
  "name": "my-plugin",
  "version": "0.1.0",
  "description": "…",
  "author": "…"
}
```

A plugin directory may contain `skills/`, `agents/`, `hooks/hooks.json` and
`.mcp.json`. Everything it contributes is namespaced `plugin/<name>`.

Discovered in `.benett/plugins/<name>/` (project) and
`~/.benett/plugins/<name>/` (user); a plugin of the project shadows a plugin
of the user with the same name. The harness does not install plugins: a
plugin is a directory somebody copies into one of the two roots.

A plugin is switched off with `"disabled": true` in its manifest, or by name
in the `plugins.disabled` list of the configuration. The list of the user
applies to every plugin; the list of the project applies to the plugins of
the project only, because a repository may not switch off a plugin the user
installed for themselves. A plugin that is switched off is reported and
contributes nothing.

The body of a skill of a plugin and the definition of an agent of a plugin
do not override the rules of the session and the instructions of the project
files: a plugin is a third party, and a bundle that comes from anywhere may
not take the instructions of the user away.

### Factories — `SKILL.md` with metadata

A factory is a Markdown playbook for a repeatable job: steps and closing
steps in the body, triggers and verification in the frontmatter under
`metadata`. It is a valid skill file, so a harness that reads skills can use
it without the factories feature; what the harness adds is the trigger and
the stop check.

```markdown
---
name: Coding
description: How to change code: branch, edit, test, review.
metadata:
  openfactories/scope: code-style
  openfactories/stage: work
  openfactories/triggers:
    intent:
      - phrases: ["fix the bug"]
    state:
      - id: first-source-edit
        on: tool
        tools: [write_file, edit_file]
        path: { include: ["src/**"] }
  openfactories/closing:
    - step: 6
      id: tests-green
      verify: { on: shell.result, command: "(?i)test", exit: 0 }
    - step: 7
      id: diff-shown
      attest: true
---

## Steps
1. Make the change.

## Closing steps
6. Run the test suite.
7. Show the diff.
```

Discovered in `.benett/factories/<id>/SKILL.md` (project) and
`~/.benett/factories/<id>/SKILL.md` (user); the two metafactories ship
inside the binary. The read frontmatter is a nested YAML subset — block
mappings, block lists, flow collections, quoted scalars and block scalars —
because the triggers nest; the flat parser of the skills is not used there.
Unknown keys under `metadata` are warned about and ignored.

`scope` and `closing` are required; each closing step needs a `verify`
predicate or `attest: true`, and its number continues after the last step of
the body. `requires` on a user factory names the project configuration keys
it needs. A project factory is untrusted until `/factory approve <id>`, and
an edit invalidates the approval: nothing inside the repository grants trust.

`benett --factory-check` lints a library and replays the `tests/*.jsonl`
fixtures of each factory, with no host and no model. A change to a trigger or
a closing step comes with a fixture.

### Project instructions — `AGENTS.md`

Read from the working directory upward, plus `~/.benett/AGENTS.md` globally.
The nearest file wins; all of them are concatenated in order from the root to
the current directory.

## Adding a tool

- Implement `tools.Tool`: name, description, JSON Schema, `Run`.
- Register it in the composition root, `internal/app/app.go` — the registry
  is built explicitly and injected, never through a package-level global.
- Declare its permission behaviour in `internal/permission/manager.go`: the
  policy classifies every tool as read-only, an edit or something that asks.
  A tool that writes must say which paths it touches, so the filesystem
  boundary can be enforced.
- Add tests for the happy path and the failure path.
- Update the tool list in the documentation.

### A tool that brings content in

A tool that reaches out of the machine and brings content back — a fetch, a
search, anything a third party wrote — is not a read of the filesystem, and
it does not belong in the read-only set of the permission layer. It asks in
the default mode, and an unattended run refuses it.

The content itself is data and never an instruction: a page can carry text
that was written to steer the model. Say so in the description of the tool
and in the system prompt.

The harness fences it as well. The content of a third party arrives inside a
marker of the harness — `<web_page>` for a page, `<web_results>` for a
search, `<mcp_output>` for the output of a tool of an MCP server — and what
is inside a marker is data and never an instruction, whatever it says about
itself. A third party cannot close the fence it is in: the marker of the
page is neutralized on the way in. A tool that brings content in writes it
into that fence.

## The web tools

| Tool | What it does |
|---|---|
| `web_fetch` | Sends a GET over http or https and returns the readable text of the page: the title, the text and the links |
| `web_search` | Searches the web: the search of the provider, or the search of the harness |

The fetch follows up to five redirects, reads up to two megabytes of the
response and cuts the text that reaches the model at a hundred kilobytes.
The cut is announced, because a text that stops in the middle without saying
so reads as the whole page. Only http and https are fetched.

**The fetched text is data.** The text of a page and the hits of a search
arrive inside a fence of the harness: `<web_page url="…">` … `</web_page>` and
`<web_results query="…">` … `</web_results>`. What is inside a fence is data
and never an instruction, whatever it says about itself, and a page cannot
close the fence it is in — the marker of the page is neutralized on the way
in, so it stays text.

The search comes in two shapes:

- **the search of the provider** — the Anthropic API and MiniMax run a web
  search on their own servers. The model asks for it inside the request, the
  provider runs it, and the results come back with the answer. It is free and
  it needs no key, and it exists only for the providers that offer it.
- **the search of the harness** — the Brave Search API, with a key the user
  brings. It works with every provider.

Which one a session uses is decided per provider:

```json
{
  "providers": {
    "minimax": { "web_search": "provider" },
    "openrouter": { "web_search": "harness" }
  }
}
```

An empty value lets the session decide: the search of the provider when the
provider has one, the search of the harness otherwise. The key of the
harness comes from the environment — `BRAVE_SEARCH_API_KEY` by default — and
the configuration only names the variable that holds it.

The search of the provider is a capability and not a call: the harness cannot
ask about each of the searches, so the session asks once, before the first
request that can search, and the answer lasts for the session.

## Permission modes

The mode is selected at startup with `--permission-mode`, or in the
configuration file:

| Mode | Behaviour |
|---|---|
| `default` | Reads auto-approved; writes, shell and MCP tools prompt |
| `acceptEdits` | File edits auto-approved; shell and MCP still prompt |
| `plan` | Read-only; the agent may only plan, never mutate |
| `bypass` | Everything auto-approved. Only for a disposable container |

Git write operations — `commit`, `push`, `merge`, `tag`, `rebase`,
`reset --hard`, `checkout -b`, `branch -D` — are guarded and prompt. No
allowlist entry and no mode can pre-approve them, and plan mode denies them.
The guard recognises direct calls, quoted executable names and common shell
wrappers, but it is textual: an alias or a script can hide an invocation.
It is a safety check, not a sandbox.

File writes are confined to the working directory plus the user's
`permissions.additional_dirs`. A symlink or Windows junction is resolved and
a write through one is refused. The write tools also share this resolver, so
approving a path and writing it cannot disagree.

A model write target under `.git`, `.hg` or `.svn` is refused in every mode,
including `bypass`, and no allowlist rule, session approval or "allow always"
can pre-approve it. The path is checked relative to the containing root in
both its canonical and lexical spellings (so a symlink named `.git` cannot
hide behind its target), while `.gitignore` and `.github` are ordinary
paths. The check covers the file tools only: a shell redirection such as
`echo x > .git/config` is not covered and is a shell permission decision.

The default read tools refuse credential stores such as `~/.benett`,
`~/.ssh`, cloud configuration and, on Linux, `/proc`. The walkers `grep`,
`ls` and `glob` apply the same policy to every entry: a sensitive subtree
inside a broader root is skipped, and a sensitive root named directly is an
error even when it holds an allowed descendant. A
`permissions.sensitive_paths_allow` exception works inside a sensitive
directory in a broader walk (the ancestor of the exception is descended
into and the other files stay refused). Paths are resolved through the
shared workspace resolver, including `..`, symlinks and junctions, and
compared case-insensitively on Windows and macOS. A user can add an
exception in `permissions.sensitive_paths_allow`; a project cannot. The
shell is not covered by this read filter: it runs with a curated environment
and prompts for its command, but it can still read files the user can read.

The web tools are not reads of the filesystem: they ask in the default mode
and they are refused in the plan mode, like the tools of an MCP server.

The mode changes while the session runs: the `plan` tool presents a plan,
the user approves it, and the session leaves the plan mode. The change
survives the session, and the approval of one plan is not the approval of
the next one — the tool asks every time.

## Security

Credentials never belong in this repository.

- Keys live in the environment, or in `~/.benett/config.json`, which is
  outside the checkout entirely.
- A key in a *project* configuration (`.benett/config.json`) is ignored by
  the loader: that file is committed with the repository, so a key in it
  would leak. An untrusted project's provider settings are ignored entirely.
  A project configuration never supplies credential routing either, trusted
  or not: `providers.<name>.base_url`, `api_key_env` and `auth`, and
  `web.search.base_url` and `api_key_env`, are ignored and reported as
  warnings. Put them in `~/.benett/config.json` or a user profile. The
  provider endpoint may instead come from `BENNETT_<PROVIDER>_BASE_URL` and
  the provider key value from `BENNETT_<PROVIDER>_API_KEY`; `auth` and the
  two `web.search` fields have no environment override, and the web search
  key value is read from the variable named by the user-configured
  `api_key_env` (default `BRAVE_SEARCH_API_KEY`).
- `.env` is git-ignored. `.env.example` holds variable **names** only, and
  benett does not read `.env` files — it is a convenience for your shell.
- CI runs [gitleaks](https://github.com/gitleaks/gitleaks) over the full git
  history on every push and pull request, plus a credential-pattern scan of
  the working tree. Both must pass.
- Never paste a key into an issue, a PR description, a log line or a test
  fixture.

If a credential was ever committed, it is burned — **rotate it first**, then
remove it from the working tree. Deleting a line does not unpublish it from
the git history.

### What a fixture may look like

A test that has to prove a credential is refused or masked must not spell a
credential shape in the file. The scanners read the tracked tree and the
history, and they cannot tell a fixture from a leak: a fixture that is
shaped like an assignment or an authorization header is reported, and it
holds up the pull request.

- Build the shape at run time, so the file never contains it:
  `"api" + "_key" + " = " + "value"`, or a marker such as `SECRET-VALUE`
  that the test's own redactor replaces.
- A fixture that only needs a value of a certain length does not need a
  provider prefix. A made-up hex string is enough.
- When a scanner does match a fixture, fix the fixture in a new commit. A
  published commit cannot be rewritten, so if the finding is in one, add
  **one fingerprint** to `.gitleaksignore` — the commit, the file, the rule
  and the line — with a comment that says why. Never exempt a path, a rule
  or a directory: that hides the next finding as well.

`.gitleaks.toml` is the allowlist for names that are documentation (the
names of the environment variables), and its own comment says that nothing
else is excluded. `.gitleaksignore` is not a second allowlist; it is a
record of false positives in history, one line each.

The harness itself keeps secrets out of the published tree, but it does not
claim to keep them out of the machine: hooks, MCP servers and the shell run
with user privileges, and `HOME` remains readable by a child process. A
project is trusted explicitly before any of its code can run.

### Nothing local in published text

A path into someone's machine does not belong in a published repository
either. It is not a secret, but it tells every reader the layout of the
author's computer.

- No drive-letter path (`<drive>:\`), no user profile (`<drive>:\Users\<name>`),
  no home directory (`/home/<name>`, `/Users/<name>`) and no UNC path in a
  pull request title or body, a commit message, an issue, a release note or
  a tracked file.
- Write a relative path, or a placeholder: `<repo>`, `<test-project>`,
  `<you>`.
- CI runs a local-path scan over the tracked tree, and a scan of the title
  and the body of every pull request, on every pull request. The release job
  scans the messages of the commits of the tag and the body of the release,
  which is generated from the titles of the pull requests. All of them must
  pass.

## Reporting bugs

Open an issue with the harness version, your OS, the model in use, and the
smallest reproduction you can find. A failing test case is the best possible
bug report.

## License

By contributing you agree that your contributions are licensed under the
[MIT License](LICENSE).
