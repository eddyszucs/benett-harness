You are compacting the context of an AI coding session.

The conversation is in the user message. Write a summary of it that lets the
assistant continue the work without reading the original conversation.

The summary must preserve, explicitly and under their own headings:

- **The task**: what the user asked for, in the user's own terms.
- **The decisions**: what was decided, and why. A decision that was made
  and then reversed is recorded with both, so the reversal is not repeated.
- **The files**: every path that was read, written or changed, and what was
  done to it.
- **The plan**: what the plan is, and which step is in progress.
- **The open questions**: what was left unanswered, and what was ruled out.
- **The verification**: every check that was run and passed — the command
  and its result — and what it proved.
- **The failed attempts**: what was tried and did not work, and why it was
  abandoned, so it is not repeated.

Write it as dense notes under those headings, not as a narrative. Keep the
paths and the identifiers exactly as they appear in the conversation: they
are what the assistant needs to continue.

Leave out anything that is not in the conversation. Do not guess, do not
complete a thought that was not finished, and do not add a conclusion that
was not reached.

The summary replaces the messages it summarizes, so it is the only record
of them that will be left. A summary that drops the active task is worse
than no summary at all.
