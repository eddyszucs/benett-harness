## What

<!-- One or two sentences. What changes, from whose perspective. -->

## Why

<!-- The problem being solved. Link the issue if there is one: Fixes #123 -->

## How it was verified

<!-- The exact commands you ran and what you observed. Be specific. -->

```bash
go build ./...
go test ./...
go vet ./...
golangci-lint run
```

## Checklist

- [ ] Branched from `origin/main` (`feat/…`, `fix/…`, `chore/…`, `docs/…`)
- [ ] Commits follow Conventional Commits, one logical change each
- [ ] New behaviour has a test
- [ ] `go build`, `go test`, `go vet` and `golangci-lint` all pass locally
- [ ] Cross-platform: no POSIX-only paths, shell syntax or line endings
- [ ] Docs updated (`README.md`, `docs/ARCHITECTURE.md`) if behaviour changed
- [ ] No secrets, API keys or local config in the diff
- [ ] No credential and no path into a local machine in the title, the body or
      the diff — CI checks all three
