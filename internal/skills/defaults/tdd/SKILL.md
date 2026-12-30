---
name: tdd
description: Drive a change from one failing behaviour test to a minimal implementation, then refactor with the suite green.
user-invocable: true
---

# Test-driven loop

Each behaviour change moves through three short steps: RED, GREEN, refactor.

## Procedure

1. RED: write one test for the next behaviour the user asked for, using the
   project's existing test framework and style. Run it and watch it fail for the
   right reason — a missing behaviour, not a syntax error or a missing import.
2. GREEN: write the smallest production change that makes that test pass. No
   speculative options, no unrequested behaviour, no unrelated cleanup.
3. Run the new test and the package's tests. GREEN means all of them pass.
4. Refactor with the tests green: remove duplication, improve names, extract
   helpers. Re-run after each step and keep the suite green.
5. Repeat for the next behaviour. Keep one behaviour per cycle.

## When there is no test infrastructure

If the project has no test runner or the area cannot be tested with what
exists, say so before writing production code. Do not invent a test harness for
an unrelated stack silently, and do not claim the work is test-driven. Instead:

- state plainly that no test infrastructure covers this area;
- propose the closest check available (a small standalone program, a command
  that reproduces the behaviour, or a manual verification step);
- proceed only with the check the user accepts, and label the verification as a
  check, not a test.

Never write a test that would pass against the old code.
