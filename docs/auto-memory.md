# Auto-memory

[Architecture index](ARCHITECTURE.md)

## 9b. Auto-memory - the notes the agent keeps between sessions

The agent's long-term memory is a small Markdown notebook per project. The
package `internal/memory` owns the store: files live in
`~/.benett/memory/`, never in the repository, named
`<project>-<hash>.md` for the main session and
`<project>-<hash>--<agent>.md` for a subagent that opted in. The key is the
sanitized base name of the working directory plus the first six bytes of
the SHA-256 of its canonical path (absolute, symlinks resolved, cleaned —
the same canonicalization as the session store's per-directory marker), so
two projects with the same base name never share a notebook. An optional
human-written layer lives at `<workdir>/.benett/memory.md`; it belongs to
the repository, is read-only for the agent, and is never written or wiped
by the tools.

A file is a list of `## heading` sections. `WriteSection` redacts the
heading and the text with `session.Redact`, refuses control characters
other than newline and tab (the text is shown in a terminal and injected
into a prompt), caps the heading at 80 characters, appends the note as a
new paragraph under the section or replaces its body, caps the whole file at
256 KiB without a partial write, and writes through a temporary file in the
same directory plus a rename. `Index` returns the bounded injection text:
the first 200 lines and 25 KiB, whichever is reached first, with
`… (memory truncated)` appended when it cut anything.

**Injection and precedence.** `agent.Options.MemoryBlock` is a function the
composition root supplies; the agent package does not import the memory
package. `Loop.requestBlocks` appends its result after the static system
blocks (the rules of the session and the project instructions) and before
the invoked skill block and the active factory playbook. Memory is
recollection, not instruction authority: a note saved in an earlier session
(possibly because of a page the model read) must never be the nearest or
freshest word in front of the model. The block itself carries the sentence
that the notes are recollection and that the project instructions and the
user's request win over a note, plus the guidance to save durable
preferences, corrections and decisions with `memory_write` and never store
secrets. The block is rebuilt before every call, so a write in the turn or a
wipe with `/memory` reaches the next request. When memory is off, or when
there is no project layer and no agent file, the block is empty.

**Permission class.** `memory_write` is in `memoryWriteTools` in
`permission`: it has no path argument, so it is not in `toolScopes`; it
prompts in the default mode, is approved in `acceptEdits` and `bypass`, is
denied in `plan`. It is not in `editTools`, because those are confined to
the working directory and the store deliberately lives in the user
directory. An allow rule never approves it (`Policy.allowed` refuses), and
"allow always" degrades to a session approval instead of persisting an
unscoped rule that would approve every future note unseen. `memory_read` is
in `readOnlyTools`. `memory_write` implements `tools.Previewer`: the
approval modal shows the redacted heading and text the call would remember.

**Subagents.** A subagent definition opts in with `memory: project`; any
other value is refused at parse time, like an unimplemented `isolation`. The
composition root hands `agent.Options.SubagentMemory` a pair of closures
over the store, the project key and the session's enabled check.
`SubagentRunner.childTools` filters the parent's `memory_write` and
`memory_read` out of every child's registry, and adds fresh tools bound to
the agent's own file only when the definition opted in, still subject to
its allowlist and denylist. The child's loop gets its own `MemoryBlock`
reading `<key>--<agent>.md`.

**The switch and `/memory`.** `config.MemoryConfig.Disabled` is inverted
like `Factories.Disabled`: merging only ORs it, so a layer may switch
memory off and no later layer can switch it back on; `safeProjectConfig`
passes `disabled: true` through because it only takes power away. The app
holds a per-session `memorySession` with an `atomic.Bool` starting from the
configuration; `/memory` toggles it, wipes the agent's file (not the project
layer), and shows the path, content and state. The tools check the same
switch at run time, and the boundary between the TUI and the store runs
through the per-tab functions `Memory`/`ToggleMemory`/`WipeMemory`.

---

