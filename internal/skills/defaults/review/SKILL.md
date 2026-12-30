---
name: review
description: Read-only multi-angle review of the current diff, with ranked findings and a fix for each.
user-invocable: true
---

# Review the diff

A review finds defects; it does not edit the repository unless the user asks
for edits in the same request.

## Scope

Start from the diff the user named; if none is named, review the working tree
diff and the last commit. Read the surrounding code, callers, and tests the diff
touches. Keep the review read-only.

## Angles

Run each pass separately so one does not hide the others:

1. Line-by-line: read every added and changed line for logic errors, off-by-one
   mistakes, wrong operators, missing error handling, unchecked results,
   resource leaks, nil dereferences, and broken concurrency.
2. Removed behaviour: list what the diff deleted or narrowed and check whether
   any caller or requirement still depended on it.
3. Cross-file trace: follow each changed signature, type, or contract to its
   callers and implementations; look for missed call sites and stale
   assumptions.
4. Pitfalls: platform and path handling, encoding, line endings, ordering,
   assumptions about the environment, and error paths that are untested.
5. Project rules: check the change against the repository's own instructions,
   architectural boundaries, naming, and test expectations.

## Findings

- Give every finding a verdict: CONFIRMED (you traced an input or call that
  triggers it), PLAUSIBLE (the pattern is suspicious but you could not build a
  trigger), or REFUTED (you checked a suspicion and the code is safe). Keep
  REFUTED items out of the headline; a brief note is enough.
- Rank the findings by severity, highest first, and cap the list at ten.
- Each finding names `file:line`, states the consequence in a sentence, and
  gives a concrete fix. A vague style preference is not a finding unless a
  project rule requires it.
- Quote the evidence for a CONFIRMED finding: the input, call path, or test that
  shows the defect.
- State which parts of the diff you did not review.
