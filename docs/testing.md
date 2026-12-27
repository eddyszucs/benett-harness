# Testing strategy

[Architecture index](ARCHITECTURE.md)

## 14. Testing strategy

- **Unit tests** for every package with logic: frontmatter parsing, config
  merging, allowlist matching, patch application, permission decisions,
  compaction, provider request/response translation.
- **Golden tests** for provider payload translation (Anthropic and OpenAI
  request/response shapes) and for the prompt assembly.
- **Integration tests** against a fake provider that replays scripted
  responses, asserting the tool-call sequence and the resulting file state.
- **No live API calls in CI.** The Anthropic and OpenAI clients are tested
  against recorded fixtures.
- **TUI tests** drive the Bubble Tea model directly and assert on the view
  model, not on rendered pixels.
- **Factory fixtures** — a factory directory may carry `tests/*.jsonl`
  traces, and `benett --factory-check` replays them with the same engine as
  `/factory mine`. A trigger or a closing step is testable before it is
  merged.
