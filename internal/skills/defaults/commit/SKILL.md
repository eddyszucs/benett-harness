---
name: commit
description: Prepare and make a commit only when explicitly asked, after scanning the staged diff and writing a Conventional Commit message.
user-invocable: true
---

HARD GATE: never commit, push, tag, merge, or open a pull request unless the user explicitly asked for that action in this conversation. An instruction to implement or fix something is not permission to commit or push.

`/commit` authorises a commit only. It never authorises a push, tag, merge, or
pull request; those need their own explicit request.

## Procedure

1. Check that the user asked for a commit in this conversation. If not, stop and
   report the pending changes without staging or committing anything.
2. Review the working tree: `git status --short` and `git diff` (staged and
   unstaged). Stage only the files that belong to this change; never stage
   ignored files, local config, environment files, or binaries.
3. Scan the staged content before writing the message. If the project ships
   secret or local-path scanners, run them against the staged content (with
   whatever shell the project uses). Otherwise scan the staged diff yourself:
   no credential, key, or token may be staged, and no machine-local path (drive
   letter, user profile, home directory) may appear in it.
   If a scan fails, stop. Never bypass or work around a scanner; report the
   finding.
4. Read the staged diff (`git diff --cached`) and write the message from what is
   actually staged, not from memory.
5. Write a Conventional Commit message: `type(scope): imperative summary` in the
   imperative mood, no trailing period; the body explains what changed and why
   and how it was verified. Allowed types: feat, fix, refactor, perf, test, docs,
   build, ci, chore. Reference an issue with `Fixes #N` when one exists.
6. Commit only the staged change. Do not amend, force-push, tag, merge, or open a
   pull request unless explicitly asked. After a commit that changes Go code,
   run the repository's binary reinstall step when its instructions require it.
