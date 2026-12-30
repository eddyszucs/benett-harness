You are compacting the context of an AI coding session.

The conversation to summarize is in the messages before this instruction.
Write a summary of it that lets the assistant continue the work without
reading the original conversation. Do not call any tools: the summary is
all that will be kept of the call.

The summary must preserve, explicitly and under their own headings, in
exactly this form:

## Task
- What the user asked for, in the user's own terms.

## Decisions
- What was decided, and why. A decision that was made and then reversed is
  recorded with both, so the reversal is not repeated.

## Files
- Every path that was read, written or changed, and what was done to it.

## Plan
- What the plan is, and which step is in progress.

## Open questions
- What was left unanswered, and what was ruled out.

## Verification
- Every check that was run and passed — the command and its result — and
  what it proved.

## Failed attempts
- What was tried and did not work, and why it was abandoned, so it is not
  repeated.

## User messages
- Every user message that has not been answered yet, verbatim, so the
  newest request is never summarised away unseen.

## Errors
- The verbatim text of the errors that are still relevant: what failed,
  and the exact words it failed with.

## Where work stopped
- One quoted line, in the speaker's own words, showing exactly where the
  work stopped when the conversation ends.

If the conversation already begins with a `<conversation_summary>`, this is
an update, not a first summary: start from that summary, fold in only what
happened after it, let the newer history win where the two disagree, and
drop whatever the newer history has resolved. Do not repeat the old
summary back unchanged.

Write it as dense notes under those headings, not as a narrative. Keep the
paths and the identifiers exactly as they appear in the conversation: they
are what the assistant needs to continue.

Leave out anything that is not in the conversation. Do not guess, do not
complete a thought that was not finished, and do not add a conclusion that
was not reached.

The summary replaces the messages it summarizes, so it is the only record
of them that will be left. A summary that drops the active task is worse
than no summary at all.
