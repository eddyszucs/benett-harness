---
name: security-review
description: Enumerate trust boundaries in the change and report only vulnerabilities with a concrete exploit path.
user-invocable: true
---

# Security review

A vulnerability is a concrete path from untrusted input to a consequence. A
pattern that merely resembles a weakness is not a finding.

## Procedure

1. Enumerate every trust boundary the change touches and what crosses it:
   - prompts, model output, and tool arguments;
   - files and paths read from the repository or from a subagent;
   - web pages, fetched URLs, and redirects;
   - MCP server names, tool definitions, and tool results;
   - hook commands, environment variables, and their input;
   - plugin, skill, and agent definitions from outside the trust boundary.
2. Mark each source as untrusted and follow its data through the changed code:
   parsing, validation, path joins, shell construction, template rendering,
   network calls, logging, and storage.
3. Look for the consequences that matter in this project: secret disclosure,
   path escape, command injection, permission or allowlist bypass, prompt
   injection that changes authority, data loss, and unbounded resource use.
4. Write one finding per issue with:
   - a severity and `file:line`;
   - the attacker-controlled input and the exact steps that deliver it;
   - a concrete exploit scenario: what the attacker does and what they gain;
   - the narrowest fix that closes the path.
5. For a suspicion without a concrete exploit scenario, either prove the
   scenario or report it as a hardening note, not as a vulnerability. Do not pad
   the report with linter-style theoreticals.

## Rules

- Report findings only; do not edit code unless the user asked for a fix.
- If the code already defends a path, say which check closes it instead of
  reporting it.
- State the boundaries you inspected and any you could not assess.
