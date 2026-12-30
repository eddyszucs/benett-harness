---
name: debug
description: Reproduce a failure to its root cause before editing, then fix it once and pin it with a regression test.
user-invocable: true
---

# Debug from reproduction to root cause

Do not edit code until you can make the failure happen on demand and can name
the cause.

## Procedure

1. Capture the full error: the complete message, stack trace or output, and the
   command that produced it. Do not work from a summary or a truncated tail.
2. Reproduce it consistently with the smallest command or test that fails. If
   the report is intermittent, find what varies (timing, input, ordering,
   environment) and say so.
3. Check what changed recently: `git status`, `git diff`, and the recent history
   of the failing area. A fresh regression often sits in the last edit.
4. Trace the failing value back to where it becomes wrong. State the root cause
   in one sentence and point to the file and line. A symptom fix that leaves the
   cause in place is not a fix.
5. Write a regression test that fails for the reproduced failure before the fix.
   Run it and watch it fail.
6. Make one minimal root-cause fix.
7. Re-run the regression test and the surrounding suite. The regression test
   must now pass and nothing else may break.

## Limits

- At most three fix attempts. If the third attempt still fails, stop editing and
  re-investigate from step 1: re-read the full error, re-check the assumption
  that pointed at the fix, and say what you learned.
- Keep each attempt attributable: one hypothesis and one change per attempt, so
  the result tells you something.
- If you cannot reproduce the failure, say so and report what was tried instead
  of shipping a speculative change.
