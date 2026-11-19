# Contributing

Thanks for considering a contribution.

**Read [`AGENTS.md`](AGENTS.md) before you write any code.** It is the binding
contract for this repository: the architecture principles, the git workflow,
the permission model, the extension file formats and the code conventions. The
short version:

- Branch per task: `feat/…`, `fix/…`, `chore/…`, `docs/…`, branched from
  `origin/main`.
- One logical change per commit, Conventional Commits format.
- Every change reaches `main` through a pull request with green CI.
- Squash merge. A maintainer merges; contributors do not merge their own PRs.

## Setting up your clone

```bash
git clone <repo> && cd <repo>
sh scripts/install-hooks.sh
```

The hooks are written into `.git/hooks/`, so they are local to your clone and
are never committed. They block a commit that contains a credential-shaped
string, and they call [gitleaks](https://github.com/gitleaks/gitleaks) too when
it is installed.

## Before you open a PR

```bash
go build ./...
go test ./...
go vet ./...
golangci-lint run
```

All four must pass. CI runs the same checks plus a build on every supported
platform.

## Secret hygiene

Credentials never belong in this repository.

- Keys live in the environment, or in `~/.harness/config.json`, which is
  outside the checkout entirely.
- `.env` is git-ignored. `.env.example` holds variable **names** only.
- `scripts/secret-scan.sh` scans the working tree; `--staged` scans the git
  index. The pre-commit hook runs the staged scan on every commit.
- CI runs gitleaks over the full history on every push and pull request.
- Never paste a key into an issue, a PR description, a log line or a test
  fixture.

If a credential was ever committed, it is burned — **rotate it first**, then
remove it from the working tree. Deleting a line does not unpublish it from
the git history.

## Adding a feature

1. Open an issue describing the problem, not the solution.
2. Discuss the approach if it touches the provider interface, the tool
   contract, the config schema, or the on-disk file formats. Those are
   compatibility surface.
3. Keep the change focused. Unrelated refactors belong in their own PR.
4. Write the code, the tests, and the documentation in the same PR.

## Adding a tool

- Implement `tools.Tool`: name, description, JSON Schema, `Run`.
- Register it in `internal/tools/registry.go`.
- Decide its permission behaviour. A tool that writes must declare which
  paths it touches so the filesystem boundary can be enforced.
- Add tests for the happy path and for the failure path.
- Update the tool list in `docs/ARCHITECTURE.md`.

## Code style

Follow the conventions in [`AGENTS.md`](AGENTS.md) § *Code conventions*. In
short: Go 1.25, standard library first, no new dependencies without
discussion, table-driven tests, cross-platform code, errors wrapped with
context.

## Reporting bugs

Open an issue with the harness version, your OS, the model in use, and the
smallest reproduction you can find. A failing test case is the best possible
bug report.

## License

By contributing you agree that your contributions are licensed under the
[MIT License](LICENSE).
