---
name: verify
description: Produce fresh evidence before claiming a task works, is fixed, or is complete.
user-invocable: true
---

# Verify before you claim

A status claim is a finding, not a summary of what you meant to do. Do not say a
change works, passes, builds, is fixed, or is complete until you have evidence
produced in this turn.

## Procedure

1. Name the claim you are about to make and the single command, test, or check
   that proves it.
2. Run that check now. Use its full output, not a remembered result from earlier
   in the conversation or from before the last edit.
3. Read the result: the exit status, the failing test name, the error message,
   any skipped check. A non-zero exit or a skipped test is not a pass. If the
   check cannot run here, say which check and why.
4. When the claim is about what the code now contains, read the changed files or
   the diff back; the diff is evidence, the intention is not.
5. Only then write the claim. State the command you ran and its outcome in one
   line.

## Rules

- Do not follow an unrun check with "should pass", "probably works", or "looks
  correct". Run it, or label the claim unverified.
- An earlier run proves nothing about code changed since that run. Re-run after
  every edit, even a small one.
- A subagent's success report is a claim, not evidence. Treat it as unverified
  until you inspect its diff and run the check yourself.
- Passing unit tests do not prove a command-line or interactive path. Verify the
  path you changed.
- When part of the task could not be verified, say so explicitly in the final
  answer and give the reason. Never let a clean paragraph imply coverage that
  did not happen.
- Report a failing check as failing. A report that hides a red build or a broken
  test is worse than no report.
