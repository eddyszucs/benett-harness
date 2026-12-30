// Package hooks runs the shell commands that surround the lifecycle of the
// agent.
//
// A hook is a command attached to an event of the lifecycle. The commands
// live in a hooks.json:
//
//	{
//	  "hooks": {
//	    "PreToolUse": [
//	      { "matcher": "shell", "command": "$CLAUDE_PROJECT_DIR/scripts/check.sh" }
//	    ],
//	    "SessionStart": [],
//	    "PostToolUse": [],
//	    "PostToolUseFailure": [],
//	    "Stop": []
//	  }
//	}
//
// The events are SessionStart, PreToolUse, PostToolUse, PostToolUseFailure
// and Stop. Only PreToolUse may block a tool, by exiting with a non-zero
// status.
//
// The command runs in the platform shell, with the directory of the session
// in CLAUDE_PROJECT_DIR and the id of the session in BENNETT_SESSION_ID. The
// arguments of the tool reach the command on its standard input, as JSON.
//
// A hook of the user and a hook of the project are the configuration of the
// user, and they may refuse a tool. A hook of a plugin is a third party: it
// may not refuse a tool, it may only ask that the user decides.
package hooks

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// Event is a moment of the lifecycle of the agent.
type Event string

const (
	// EventSessionStart fires when the session starts, before the first
	// request.
	EventSessionStart Event = "SessionStart"
	// EventUserPromptSubmit fires when a user prompt is submitted, before
	// the model sees it. A hook of the user or of the project that exits
	// with a non-zero status refuses the prompt.
	EventUserPromptSubmit Event = "UserPromptSubmit"
	// EventPreToolUse fires before a tool runs. A hook that exits with a
	// non-zero status refuses the call.
	EventPreToolUse Event = "PreToolUse"
	// EventPostToolUse fires after a tool ran and succeeded.
	EventPostToolUse Event = "PostToolUse"
	// EventPostToolUseFailure fires after a tool ran and failed.
	EventPostToolUseFailure Event = "PostToolUseFailure"
	// EventStop fires when the agent has answered and waits.
	EventStop Event = "Stop"
	// EventSessionEnd fires when the session closes.
	EventSessionEnd Event = "SessionEnd"
	// EventNotification fires when the session raises a notification:
	// an approval is about to be asked, a plan is presented, or a
	// background tab's run finished.
	EventNotification Event = "Notification"
	// EventSubagentStart fires before a subagent runs. A hook of the
	// user or of the project that exits with a non-zero status aborts
	// the spawn.
	EventSubagentStart Event = "SubagentStart"
	// EventSubagentStop fires after a subagent returned or failed.
	EventSubagentStop Event = "SubagentStop"
	// EventPreCompact fires before a compaction summarizes the
	// conversation. A hook of the user or of the project that exits
	// with a non-zero status skips the compaction.
	EventPreCompact Event = "PreCompact"
	// EventPostCompact fires after a compaction succeeded.
	EventPostCompact Event = "PostCompact"
	// EventPermissionRequest fires when a call is about to ask the user.
	// A hook of the user or of the project may answer with a JSON
	// decision on its standard output.
	EventPermissionRequest Event = "PermissionRequest"
	// EventPermissionDenied fires after the permission layer denied a
	// call.
	EventPermissionDenied Event = "PermissionDenied"
	// EventTaskCreated fires when the todo tool added a task.
	EventTaskCreated Event = "TaskCreated"
	// EventTaskCompleted fires when the todo tool marked a task as done.
	EventTaskCompleted Event = "TaskCompleted"
)

// Events returns every event the harness knows, in a stable order.
func Events() []Event {
	return []Event{
		EventSessionStart,
		EventUserPromptSubmit,
		EventPreToolUse,
		EventPostToolUse,
		EventPostToolUseFailure,
		EventStop,
		EventSessionEnd,
		EventNotification,
		EventSubagentStart,
		EventSubagentStop,
		EventPreCompact,
		EventPostCompact,
		EventPermissionRequest,
		EventPermissionDenied,
		EventTaskCreated,
		EventTaskCompleted,
	}
}

// BlockingCapable reports whether a refusal on the event can stop or skip
// the moment it surrounds.
//
// On these events a hook of the user or of the project may refuse, and an
// async hook runs synchronously: a decision cannot be taken after the fact.
func BlockingCapable(event Event) bool {
	switch event {
	case EventPreToolUse, EventUserPromptSubmit, EventSubagentStart, EventPreCompact, EventPermissionRequest:
		return true
	default:
		return false
	}
}

// Source says who wrote a hook.
type Source string

const (
	// SourceUser is a hook of the user: the hooks.json of the user
	// directory. It is the configuration of the user, and it may refuse
	// a tool.
	SourceUser Source = "user"
	// SourceProject is a hook of the project: the hooks.json of the
	// working directory. It belongs to the project the user opened, and
	// it may refuse a tool.
	SourceProject Source = "project"
	// SourcePlugin is a hook of a plugin: a third party. It may not
	// refuse a tool.
	SourcePlugin Source = "plugin"
)

// Hook is one handler attached to an event.
type Hook struct {
	// Event is the moment the command runs at.
	Event Event
	// Matcher selects the calls the command runs for. An empty matcher
	// and "*" match every tool. For SubagentStart and SubagentStop it
	// matches the agent name.
	Matcher string
	// Command is the command line the command runs. It is empty when the
	// handler calls an MCP tool instead.
	Command string
	// MCP is the "server/tool" name of an MCP tool to call instead of a
	// command. It is empty for a shell handler.
	MCP string
	// Async runs a hook in the background on the events that cannot
	// block. It is ignored on a blocking-capable event, where the hook
	// runs synchronously so its decision is known before the moment.
	Async bool
	// Timeout is how long the command may run. A timeout of zero or less
	// means the default of the executor.
	Timeout time.Duration
	// Source says who wrote the hook.
	Source Source
	// Plugin is the name of the plugin the hook comes from. It is empty
	// for a hook of the user or of the project.
	Plugin string
	// Path is the file the hook was read from.
	Path string
}

// canonicalEntry is the shape a hook is hashed in.
//
// The hash covers what the hook does — its event, matcher, handler, timeout
// and async flag — and not where it was read from. Approving a hook of a
// project approves those bytes, and an edit to any of them changes the hash
// and needs approval again.
type canonicalEntry struct {
	Event   string         `json:"event"`
	Matcher string         `json:"matcher,omitempty"`
	Command string         `json:"command,omitempty"`
	MCP     string         `json:"mcp,omitempty"`
	Timeout int64          `json:"timeout,omitempty"`
	Async   bool           `json:"async,omitempty"`
	Scripts []scriptDigest `json:"scripts,omitempty"`
	// Unpinnable carries a fresh random value when the command
	// contains a cd or script path the pin cannot resolve: the hash
	// must never stabilize into an approval for a hook whose real
	// script bytes the pin cannot see (fail closed).
	Unpinnable string `json:"unpinnable,omitempty"`
}

// scriptDigest is the pinned state of one file a hook command
// references: its size and content hash, or that it was missing (or not
// a regular file) when the hash was taken.
type scriptDigest struct {
	Path    string `json:"path"`
	Size    int64  `json:"size,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Missing bool   `json:"missing,omitempty"`
	NotFile bool   `json:"notFile,omitempty"`
}

// Hash returns the SHA-256 hex digest of the canonical entry of the hook.
//
// A project hook is pinned by this hash: trust of the project decides
// whether its hooks are read at all, and the hash decides whether the entry
// that is there now is the one the user approved. Hash covers the command
// text only; HashForWorkDir additionally pins the bytes of the scripts
// the command runs, and is the hash the trust store uses.
func (h Hook) Hash() string {
	return h.hashWithScripts(nil, false)
}

// HashForWorkDir returns the trust hash of the hook in a working
// directory: the canonical entry plus the digest of every script file
// the command references ($CLAUDE_PROJECT_DIR/... expansions and
// relative or absolute script paths), so editing a referenced script
// behind an approved command changes the hash and the hook is skipped
// until approved again. A command that references no file hashes
// exactly as Hash does.
func (h Hook) HashForWorkDir(workDir string) string {
	if workDir == "" {
		return h.Hash()
	}
	scripts, unpinnable := scriptDigests(h.Command, workDir)
	return h.hashWithScripts(scripts, unpinnable)
}

func (h Hook) hashWithScripts(scripts []scriptDigest, unpinnable bool) string {
	entry := canonicalEntry{
		Event:   string(h.Event),
		Matcher: h.Matcher,
		Command: h.Command,
		MCP:     h.MCP,
		Timeout: int64(h.Timeout / time.Second),
		Async:   h.Async,
		Scripts: scripts,
	}
	if unpinnable {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err == nil {
			entry.Unpinnable = hex.EncodeToString(rnd[:])
		}
	}
	data, err := json.Marshal(entry)
	if err != nil {
		// The shape is plain strings, integers and a bool: marshal
		// cannot fail.
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// scriptExtensions are the file suffixes that make a bare command token
// a script reference even without a path separator.
var scriptExtensions = []string{".sh", ".bash", ".zsh", ".ps1", ".py", ".pl", ".rb", ".js", ".bat", ".cmd", ".exe"}

// scriptDigests digests the script files a hook command references,
// in order of first mention and without duplicates. A token counts as
// a reference when, after expanding the project-dir spellings
// ($CLAUDE_PROJECT_DIR, ${CLAUDE_PROJECT_DIR}, %CLAUDE_PROJECT_DIR%
// and $env:CLAUDE_PROJECT_DIR), other $VARs and a leading ~, it
// carries a path separator or a script suffix — or when it is the
// argument of an interpreter (`bash script`), the payload of an
// interpreter's -c flag, or matched by a glob. A `cd` in the command
// moves the base for the relative references after it. This is a
// trust pin, not a shell parse: an eager extra pin only asks for
// approval again sooner, but a missed pin would run edited code
// under the old approval, so the tokenizer is quote-aware.
func scriptDigests(command, workDir string) ([]scriptDigest, bool) {
	cmdStyle := runtime.GOOS == "windows"
	var digests []scriptDigest
	unpinnable := false
	seen := map[string]bool{}
	addResolved := func(path string) {
		if strings.Contains(path, "\x00") {
			unpinnable = true
		}
		path = filepath.Clean(path)
		if seen[path] {
			return
		}
		seen[path] = true
		digest := digestScript(path)
		digest.Path = digestPath(workDir, path)
		digests = append(digests, digest)
	}
	var collect func(tokens []scriptToken, cwd string, mode scriptShellMode, vars map[string]string)
	collect = func(tokens []scriptToken, cwd string, mode scriptShellMode, vars map[string]string) {
		vars["PWD"] = cwd
		if _, ok := vars["IFS"]; !ok {
			vars["IFS"] = " \t\n"
		}
		prevInterpreter := ""
		prevCwd := ""
		pendingAssign := map[string]string{}
		sawCommand := false
		expectPayload := false
		expectEncoded := false
		expectValue := false
		expectModule := false
		payloadMode := shellPosix
		merged := func() map[string]string { return mergeScriptVars(vars, pendingAssign) }
		type scriptScope struct {
			cwd     string
			prevCwd string
			vars    map[string]string
		}
		snapshot := func() scriptScope {
			return scriptScope{cwd: cwd, prevCwd: prevCwd, vars: cloneScriptVars(vars)}
		}
		restore := func(s scriptScope) {
			cwd = s.cwd
			prevCwd = s.prevCwd
			vars = cloneScriptVars(s.vars)
		}
		var scopes []scriptScope
		var pipelineSnap *scriptScope
		cmdStart := snapshot()
		resetPending := func() {
			pendingAssign = map[string]string{}
			prevInterpreter = ""
			expectPayload = false
			expectEncoded = false
			expectValue = false
			expectModule = false
		}
		endCommand := func() {
			// A simple command ended: its prefix assignments lapse
			// unless it named no command at all, in which case they
			// persist in this shell.
			if !sawCommand {
				for name, value := range pendingAssign {
					vars[name] = value
				}
			}
			resetPending()
			sawCommand = false
			cmdStart = snapshot()
		}
		for idx := 0; idx < len(tokens); idx++ {
			tok := tokens[idx]
			raw := tok.Text()
			if isSeparatorToken(tok) {
				switch raw {
				case "(":
					// A subshell: cwd and variable changes inside
					// do not leak out. cmd.exe has no subshell
					// grouping, so there it is a plain separator.
					if mode != shellCmd {
						scopes = append(scopes, snapshot())
					}
					resetPending()
					sawCommand = false
					cmdStart = snapshot()
				case ")":
					if mode != shellCmd && len(scopes) > 0 {
						s := scopes[len(scopes)-1]
						scopes = scopes[:len(scopes)-1]
						restore(s)
					}
					resetPending()
					sawCommand = true
					cmdStart = snapshot()
				case "|":
					if pipelineSnap == nil {
						// The pipeline base is the state the first
						// element started from (cmdStart), not the
						// state it left behind.
						s := scriptScope{cwd: cmdStart.cwd, prevCwd: cmdStart.prevCwd, vars: cloneScriptVars(cmdStart.vars)}
						pipelineSnap = &s
					}
					// Every element starts from the pipeline base,
					// including the second one.
					restore(*pipelineSnap)
					resetPending()
					sawCommand = false
					cmdStart = *pipelineSnap
				case "&":
					// A backgrounded command runs in a subshell:
					// its cwd and variable changes lapse.
					if pipelineSnap != nil {
						restore(*pipelineSnap)
						pipelineSnap = nil
					}
					if mode != shellCmd {
						restore(cmdStart)
					}
					endCommand()
				default: // ; && ||
					if pipelineSnap != nil {
						restore(*pipelineSnap)
						pipelineSnap = nil
					}
					endCommand()
				}
				continue
			}
			if expectEncoded {
				expectEncoded = false
				collectEncoded(raw, cwd, merged(), collect, addResolved)
				sawCommand = true
				continue
			}
			if expectPayload {
				expectPayload = false
				collect(scriptTokensFor(raw, payloadMode != shellCmd), cwd, payloadMode, payloadVars(tokens, idx, merged(), workDir, mode))
				continue
			}
			if expectValue {
				expectValue = false
				continue
			}
			if expectModule {
				expectModule = false
				expanded, resolved := expandScriptToken(tok, workDir, merged(), mode)
				if resolved && !strings.Contains(expanded, "\x00") {
					addScriptCandidate(raw, expanded, cwd, true, addResolved)
					addResolved(filepath.Join(cwd, expanded+".py"))
					addResolved(filepath.Join(cwd, expanded, "__main__.py"))
				} else {
					unpinnable = true
				}
				sawCommand = true
				prevInterpreter = ""
				continue
			}
			if raw == "" {
				continue // an empty quoted word names no command or path
			}
			expandedSegs, expandedResolved := expandTokenSegments(tok, workDir, merged(), mode)
			expanded := joinExpanded(expandedSegs)
			if mode == shellPosix && expanded != raw && expandedResolved {
				// Field splitting: IFS characters produced by an
				// expansion in an unquoted segment split this
				// token into the words the shell runs. Output of
				// quoted segments never splits.
				ifs, ifsSet := merged()["IFS"]
				if !ifsSet {
					ifs = " \t\n"
				}
				// An explicitly empty IFS disables field splitting.
				if ifs != "" {
					if pieces := splitExpandedSegments(expandedSegs, ifs); len(pieces) > 1 {
						var split []scriptToken
						for _, piece := range pieces {
							split = append(split, scriptToken{segments: []scriptSegment{{text: piece, kind: segLiteral}}})
						}
						tokens = append(append(tokens[:idx:idx], split...), tokens[idx+1:]...)
						idx--
						continue
					}
				}
			}
			collectTokenSubstitutions(tok, cwd, mode, merged(), collect)
			if raw == "cd" || (mode == shellCmd && strings.EqualFold(raw, "cd")) {
				sawCommand = true
				j := idx + 1
				for j < len(tokens) && isCdFlag(tokens[j].Text(), mode == shellCmd) {
					j++
				}
				if j < len(tokens) && !isSeparatorToken(tokens[j]) {
					operandSegs, resolved := expandTokenSegments(tokens[j], workDir, merged(), mode)
					if !resolved {
						// The shell may still cd there (through
						// a substitution this pin cannot evaluate):
						// the hook is unpinnable rather than
						// silently pinned at the wrong base.
						unpinnable = true
					} else {
						// The operand field-splits like any word:
						// zero fields go home, more than one fails
						// the cd and leaves cwd where it was.
						fields := []string{joinExpanded(operandSegs)}
						if mode == shellPosix {
							ifs, ifsSet := merged()["IFS"]
							if !ifsSet {
								ifs = " \t\n"
							}
							if ifs != "" {
								fields = splitExpandedSegments(operandSegs, ifs)
							}
						}
						if len(fields) == 0 {
							// An explicitly empty quoted operand
							// (cd "") is one empty field, not the
							// zero-field no-operand cd home.
							for _, segment := range tokens[j].segments {
								if segment.kind == segSingle || segment.kind == segDouble {
									fields = []string{""}
									break
								}
							}
						}
						switch {
						case len(fields) == 0:
							if home, err := os.UserHomeDir(); err == nil && home != "" {
								prevCwd, cwd = cwd, home
								vars["PWD"] = cwd
								vars["OLDPWD"] = prevCwd
							}
						case len(fields) == 1 && fields[0] != "":
							dir := fields[0]
							prevCwd, cwd = cwd, func() string {
								if dir == "-" {
									if prevCwd != "" {
										return prevCwd
									}
									return cwd
								}
								return resolveScriptDir(dir, cwd)
							}()
							vars["PWD"] = cwd
							vars["OLDPWD"] = prevCwd
						}
					}
					idx = j
				}
				prevInterpreter = ""
				continue
			}
			if prevInterpreter != "" {
				sawCommand = true
				low := strings.ToLower(raw)
				if prevInterpreter == "pwsh" || prevInterpreter == "powershell" {
					if low == "-encodedcommand" {
						expectEncoded = true
						prevInterpreter = ""
						continue
					}
				}
				if kind, isPayload := payloadFlagFor(prevInterpreter, raw, mode == shellCmd); isPayload {
					expectPayload = true
					switch kind {
					case payloadCmd:
						payloadMode = shellCmd
					case payloadPowershell:
						payloadMode = shellPowershell
					default:
						payloadMode = shellPosix
					}
					prevInterpreter = ""
					continue
				}
				if (prevInterpreter == "python" || prevInterpreter == "python3") && raw == "-m" {
					expectModule = true
					continue
				}
				if takesOptionValue(prevInterpreter, raw) {
					expectValue = true
					continue
				}
				if isFlagToken(raw, prevInterpreter, mode == shellCmd) {
					continue // an interpreter flag: still waiting for the script
				}
				if strings.Contains(raw, "=") && !isScriptReference(expanded) {
					continue // an env assignment: still waiting for the script
				}
				if name := scriptInterpreterName(expanded); name != "" {
					prevInterpreter = name // a chained interpreter (`env FOO=1 bash script`)
					continue
				}
				// An interpreter's argument is a script by position,
				// whatever its name looks like (`bash script`). An
				// evaluated substitution pins its resolved path; an
				// unresolved one makes the hook unpinnable.
				if expandedResolved && !strings.Contains(expanded, "\x00") {
					addScriptCandidate(raw, expanded, cwd, true, addResolved)
				} else if strings.Contains(expanded, "\x00") {
					unpinnable = true
				}
				prevInterpreter = ""
				continue
			}
			if name, value, ok := scriptAssignment(raw); ok {
				expandedValue, _ := expandScriptToken(scriptToken{segments: []scriptSegment{{text: value}}}, workDir, merged(), mode)
				pendingAssign[name] = expandedValue
				continue
			}
			if name := scriptInterpreterName(expanded); name != "" {
				prevInterpreter = name
				sawCommand = true
				continue
			}
			wasCommandPosition := !sawCommand
			sawCommand = true
			if wasCommandPosition && strings.Contains(expanded, "\x00") {
				// The command word itself is a substitution this
				// pin cannot evaluate: whatever it runs is
				// unpinnable, whatever its shape.
				unpinnable = true
			} else if expandedResolved && !strings.Contains(expanded, "\x00") {
				addScriptCandidate(raw, expanded, cwd, false, addResolved)
			} else if strings.Contains(expanded, "\x00") && isScriptReference(expanded) {
				unpinnable = true
			}
		}
	}
	collect(scriptTokensFor(command, !cmdStyle), workDir, topScriptShellMode(), map[string]string{})
	return digests, unpinnable
}

// payloadKind classifies an interpreter payload flag by the shell
// that runs the payload.
type payloadKind int

const (
	payloadNone payloadKind = iota
	payloadPosix
	payloadCmd
	payloadPowershell
)

// payloadFlagFor reports whether a token after an interpreter carries
// the command payload, and which shell runs it. PowerShell options
// are matched case-insensitively by exact name (a substring test
// would mistake -NonInteractive for -Command); POSIX combined short
// flags are recognized only for the sh family and python.
func payloadFlagFor(interpreter, token string, cmdStyle bool) (payloadKind, bool) {
	low := strings.ToLower(token)
	switch interpreter {
	case "pwsh", "powershell":
		if low == "-command" || low == "-c" {
			return payloadPowershell, true
		}
	case "cmd":
		if cmdStyle && low == "/c" {
			return payloadCmd, true
		}
	case "python", "python3":
		if token == "-c" {
			return payloadPosix, true
		}
	default:
		if strings.HasPrefix(token, "-") && !strings.HasPrefix(token, "--") && strings.Contains(token[1:], "c") {
			return payloadPosix, true
		}
	}
	return payloadNone, false
}

// takesOptionValue reports whether an interpreter option consumes the
// next token as its value (`bash -o pipefail`, PowerShell's
// -ExecutionPolicy).
func takesOptionValue(interpreter, token string) bool {
	switch interpreter {
	case "sh", "bash", "zsh", "dash":
		return token == "-o" || token == "-O" || token == "--rcfile" || token == "--init-file"
	case "python", "python3":
		return token == "-W" || token == "-X"
	case "pwsh", "powershell":
		switch strings.ToLower(token) {
		case "-executionpolicy", "-workingdirectory", "-windowstyle", "-outputformat", "-inputformat", "-configurationname":
			return true
		}
	}
	return false
}

// isFlagToken reports whether a token after an interpreter is one of
// its flags rather than its script: a dash option anywhere, or a
// slash option of cmd/PowerShell.
func isFlagToken(token, interpreter string, cmdStyle bool) bool {
	if strings.HasPrefix(token, "-") {
		return true
	}
	if !cmdStyle || (interpreter != "cmd" && interpreter != "pwsh" && interpreter != "powershell") {
		return false
	}
	return len(token) >= 2 && token[0] == '/' && ((token[1] >= 'a' && token[1] <= 'z') || (token[1] >= 'A' && token[1] <= 'Z'))
}

// collectEncoded handles a PowerShell -EncodedCommand value: decode
// the base64 UTF-16LE payload and collect it as PowerShell tokens;
// when it does not decode, pin the encoded text itself so editing
// the script behind it still changes the hash.
func collectEncoded(encoded, cwd string, vars map[string]string, collect func([]scriptToken, string, scriptShellMode, map[string]string), addResolved func(string)) {
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err == nil {
		if text, ok := decodeUTF16LE(decoded); ok {
			collect(scriptTokensFor(text, true), cwd, shellPowershell, cloneScriptVars(vars))
			return
		}
	}
	addResolved(encoded)
}

// decodeUTF16LE decodes a UTF-16LE payload, rejecting NULs and lone
// surrogates the way a mangled base64 blob would present.
func decodeUTF16LE(data []byte) (string, bool) {
	if len(data)%2 != 0 {
		return "", false
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = uint16(data[2*i]) | uint16(data[2*i+1])<<8
	}
	if len(units) > 0 && units[0] == 0xFEFF {
		units = units[1:]
	}
	text := string(utf16.Decode(units))
	if strings.ContainsRune(text, '\x00') {
		return "", false
	}
	return text, true
}

// mergeScriptVars overlays pending assignments on the tracked ones.
func mergeScriptVars(vars, pending map[string]string) map[string]string {
	out := cloneScriptVars(vars)
	for name, value := range pending {
		out[name] = value
	}
	return out
}

// payloadVars builds the variable map a payload runs with: the
// tracked assignments plus the interpreter's positional parameters
// (the tokens after the payload: argv0 skipped, then $1, $2, ...).
func payloadVars(tokens []scriptToken, payloadIdx int, base map[string]string, workDir string, mode scriptShellMode) map[string]string {
	out := cloneScriptVars(base)
	j := payloadIdx + 1
	if j >= len(tokens) || isSeparatorToken(tokens[j]) {
		return out
	}
	j++
	for n := 1; j < len(tokens) && !isSeparatorToken(tokens[j]); n++ {
		value, _ := expandScriptToken(tokens[j], workDir, base, mode)
		out[strconv.Itoa(n)] = value
		j++
	}
	return out
}

// collectTokenSubstitutions collects the scripts inside the command
// and backtick substitutions of one token (never inside single
// quotes, where they are literal), each in a subshell: same cwd and
// mode, cloned variables. It reports whether any was present, so the
// caller does not also pin the containing token as a path.
func collectTokenSubstitutions(tok scriptToken, cwd string, mode scriptShellMode, vars map[string]string, collect func([]scriptToken, string, scriptShellMode, map[string]string)) bool {
	found := false
	for _, segment := range tok.segments {
		if segment.kind == segSingle || segment.kind == segLiteral {
			continue
		}
		_, inners := substitutionSpans(segment.text)
		for _, inner := range inners {
			found = true
			collect(scriptTokensFor(inner, mode != shellCmd), cwd, mode, cloneScriptVars(vars))
		}
	}
	return found
}

// cloneScriptVars copies the tracked assignments for a payload, whose
// own assignments must not leak back into the outer command.
func cloneScriptVars(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for name, value := range vars {
		out[name] = value
	}
	return out
}

// isCdFlag reports whether a token after cd is an option to skip
// (`cd -L dir`, `cd /d scripts`) rather than the directory.
func isCdFlag(token string, cmdStyle bool) bool {
	if token == "-" {
		return false // cd - returns to the previous directory: an operand
	}
	if strings.HasPrefix(token, "-") {
		return true
	}
	return cmdStyle && strings.HasPrefix(token, "/") && len(token) <= 3
}

// scriptAssignment splits a NAME=value token.
func scriptAssignment(token string) (string, string, bool) {
	cut := strings.IndexByte(token, '=')
	if cut <= 0 {
		return "", "", false
	}
	name := token[:cut]
	for i, r := range name {
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (i == 0 || r < '0' || r > '9') {
			return "", "", false
		}
	}
	return name, token[cut+1:], true
}

// addScriptCandidate pins one token if it references a file: a glob
// expands to its matches (or one missing entry for the pattern), a
// plain reference resolves against cwd. force pins the token
// whatever its shape — an interpreter's argument is a script by
// position.
func addScriptCandidate(raw, expanded, cwd string, force bool, addResolved func(string)) {
	if strings.ContainsAny(raw, "*?[") {
		pattern := expanded
		if !filepath.IsAbs(pattern) {
			pattern = filepath.Join(cwd, pattern)
		}
		matches, err := filepath.Glob(pattern)
		if err == nil && len(matches) > 0 {
			if len(matches) > maxGlobPins {
				matches = matches[:maxGlobPins]
			}
			for _, match := range matches {
				addResolved(match)
			}
			return
		}
		addResolved(pattern)
		return
	}
	if !force && !isScriptReference(expanded) {
		return
	}
	path := expanded
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	addResolved(path)
}

// maxGlobPins bounds how many glob matches one hook pin hashes, so a
// broad pattern cannot make every hook fire re-read a large tree.
const maxGlobPins = 128

// scriptShellMode is the shell whose expansion rules apply to a
// token stream: the top-level hook shell, or a payload's shell.
type scriptShellMode int

const (
	shellPosix scriptShellMode = iota
	shellCmd
	shellPowershell
)

// topScriptShellMode is the mode of the shell hook commands run under:
// cmd.exe on Windows, a POSIX shell elsewhere.
func topScriptShellMode() scriptShellMode {
	if runtime.GOOS == "windows" {
		return shellCmd
	}
	return shellPosix
}

// expandScriptToken expands a token segment by segment the way the
// shell that runs it would: single-quoted segments stay literal,
// unquoted and double-quoted segments expand variables, a leading
// tilde expands only in an unquoted first segment, and the
// project-dir spelling is replaced only in the form this shell
// understands ($VAR on POSIX, %VAR% under cmd.exe, $env:VAR under
// PowerShell; the cmd and PowerShell names match case-insensitively).
// Variables resolve from tracked assignments and the variables the
// hook environment actually carries — never from the harness
// environment the hook cannot see; an unknown $VAR expands empty,
// as it does in the hook shell, and marks the result unresolved so
// cd handling can decline to chase it. Substitution spans are
// replaced by a placeholder (their contents are collected
// separately) and also mark the result unresolved.
func expandScriptToken(token scriptToken, workDir string, vars map[string]string, mode scriptShellMode) (string, bool) {
	segments, resolved := expandTokenSegments(token, workDir, vars, mode)
	var b strings.Builder
	for _, segment := range segments {
		b.WriteString(segment.text)
	}
	return b.String(), resolved
}

// expandedSegment is one expanded token segment with its splitting
// provenance: only output of an unquoted segment may field-split.
type expandedSegment struct {
	text       string
	splittable bool
}

// expandTokenSegments expands a token segment by segment.
func expandTokenSegments(token scriptToken, workDir string, vars map[string]string, mode scriptShellMode) ([]expandedSegment, bool) {
	var out []expandedSegment
	resolved := true
	for i, segment := range token.segments {
		if segment.kind == segSingle || segment.kind == segLiteral {
			out = append(out, expandedSegment{text: segment.text})
			continue
		}
		pieces, segResolved := expandScriptSegment(segment.text, segment.kind, mode, workDir, vars, i == 0 && segment.kind == segUnquoted)
		resolved = resolved && segResolved
		out = append(out, pieces...)
	}
	return out, resolved
}

// joinExpanded concatenates expanded segments back into one word.
func joinExpanded(segments []expandedSegment) string {
	var b strings.Builder
	for _, segment := range segments {
		b.WriteString(segment.text)
	}
	return b.String()
}

// splitExpandedSegments field-splits expanded segments on the IFS
// characters: splittable (unquoted) output splits, quoted and
// literal output joins without splitting.
func splitExpandedSegments(segments []expandedSegment, ifs string) []string {
	var fields []string
	var cur strings.Builder
	has := false
	flush := func() {
		if has {
			fields = append(fields, cur.String())
			cur.Reset()
			has = false
		}
	}
	for _, segment := range segments {
		if !segment.splittable {
			cur.WriteString(segment.text)
			if segment.text != "" {
				has = true
			}
			continue
		}
		for _, r := range segment.text {
			if strings.ContainsRune(ifs, r) {
				flush()
			} else {
				cur.WriteRune(r)
				has = true
			}
		}
	}
	flush()
	return fields
}

// expandScriptSegment expands one unquoted or double-quoted segment
// into pieces that remember which output a shell would field-split:
// only expansion output in an unquoted segment splits; literal text
// and double-quoted output never does. Substitution spans that do
// not evaluate (literal echo/printf) become a NUL placeholder piece
// and mark the segment unresolved.
func expandScriptSegment(s string, kind segKind, mode scriptShellMode, workDir string, vars map[string]string, allowTilde bool) ([]expandedSegment, bool) {
	splittable := kind == segUnquoted
	var pieces []expandedSegment
	resolved := true
	spans, inners := substitutionSpans(s)
	last := 0
	emitPlain := func(text string, first bool) {
		sub, res := expandPlainText(text, mode, workDir, vars, allowTilde && first, splittable)
		resolved = resolved && res
		pieces = append(pieces, sub...)
	}
	for idx, span := range spans {
		if span[0] > last {
			emitPlain(s[last:span[0]], last == 0)
		}
		if value, ok := evalEchoCommand(inners[idx], workDir, vars, mode); ok {
			pieces = append(pieces, expandedSegment{text: strings.TrimRight(value, "\n"), splittable: splittable})
		} else {
			pieces = append(pieces, expandedSegment{text: "\x00"})
			resolved = false
		}
		last = span[1]
	}
	if last < len(s) {
		emitPlain(s[last:], last == 0)
	}
	if len(pieces) == 0 {
		pieces = append(pieces, expandedSegment{})
	}
	return pieces, resolved
}

// expandPlainText expands the variable forms of one substitution-free
// run, splitting literal text from expansion output.
func expandPlainText(s string, mode scriptShellMode, workDir string, vars map[string]string, allowTilde bool, splittable bool) ([]expandedSegment, bool) {
	var pieces []expandedSegment
	resolved := true
	litStart := 0
	flushLit := func(end int) {
		if end > litStart {
			pieces = append(pieces, expandedSegment{text: s[litStart:end]})
		}
	}
	i := 0
	if allowTilde && (s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			pieces = append(pieces, expandedSegment{text: home})
			i = 1
			litStart = 1
		}
	}
	for i < len(s) {
		if mode == shellCmd {
			if s[i] != '%' {
				i++
				continue
			}
			if strings.EqualFold(s[i:min(len(s), i+len("%CLAUDE_PROJECT_DIR%"))], "%CLAUDE_PROJECT_DIR%") {
				flushLit(i)
				pieces = append(pieces, expandedSegment{text: workDir, splittable: splittable})
				i += len("%CLAUDE_PROJECT_DIR%")
				litStart = i
				continue
			}
			end := strings.IndexByte(s[i+1:], '%')
			if end < 0 {
				break
			}
			name := s[i+1 : i+1+end]
			if name == "" || strings.ContainsAny(name, " \t") {
				i++
				continue
			}
			flushLit(i)
			value, res := lookupScriptVar(name, vars)
			resolved = resolved && res
			pieces = append(pieces, expandedSegment{text: value, splittable: splittable})
			i += 2 + end
			litStart = i
			continue
		}
		if s[i] != '$' {
			i++
			continue
		}
		rest := s[i:]
		if mode == shellPowershell && hasFoldPrefix(rest, "$env:CLAUDE_PROJECT_DIR") {
			flushLit(i)
			pieces = append(pieces, expandedSegment{text: workDir, splittable: splittable})
			i += len("$env:CLAUDE_PROJECT_DIR")
			litStart = i
			continue
		}
		if mode == shellPosix {
			if strings.HasPrefix(rest, "${CLAUDE_PROJECT_DIR}") {
				flushLit(i)
				pieces = append(pieces, expandedSegment{text: workDir, splittable: splittable})
				i += len("${CLAUDE_PROJECT_DIR}")
				litStart = i
				continue
			}
			if strings.HasPrefix(rest, "$CLAUDE_PROJECT_DIR") {
				flushLit(i)
				pieces = append(pieces, expandedSegment{text: workDir, splittable: splittable})
				i += len("$CLAUDE_PROJECT_DIR")
				litStart = i
				continue
			}
		}
		name, width := shellVarName(rest)
		if width == 0 {
			i++
			continue
		}
		flushLit(i)
		value, res := lookupScriptVar(name, vars)
		resolved = resolved && res
		pieces = append(pieces, expandedSegment{text: value, splittable: splittable})
		i += width
		litStart = i
	}
	flushLit(len(s))
	return pieces, resolved
}

// hasFoldPrefix reports whether s starts with prefix, case-folded.
func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// shellVarName parses a $NAME or ${NAME} expansion at the start of s
// (s[0] is '$'), returning the name and its byte width, or 0 width
// when no valid variable follows.
func shellVarName(s string) (string, int) {
	if len(s) < 2 {
		return "", 0
	}
	if s[1] == '{' {
		end := strings.IndexByte(s, '}')
		if end < 0 {
			return "", 0
		}
		name := s[2:end]
		if name == "" {
			return "", 0
		}
		if isPlainVarName(name) || isAllDigits(name) || (len(name) == 1 && strings.IndexByte("?#*@-$!", name[0]) >= 0) {
			return name, end + 1
		}
		// A compound expansion (${VAR:-default}, ${#VAR}, ...):
		// name it with the placeholder marker so the lookup fails
		// closed instead of expanding empty.
		return "\x00compound", end + 1
	}
	c := s[1]
	if strings.IndexByte("?#*@-$!0", c) >= 0 {
		return s[1:2], 2
	}
	if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
		j := 1
		for j < len(s) && (s[j] == '_' || (s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= '0' && s[j] <= '9')) {
			j++
		}
		return s[1:j], j
	}
	if c >= '0' && c <= '9' {
		return s[1:2], 2
	}
	return "", 0
}

// isSpecialParam reports whether name is a POSIX special parameter
// (single-character shell state) rather than an ordinary variable.
func isSpecialParam(name string) bool {
	return len(name) == 1 && strings.IndexByte("?#*@-$!0", name[0]) >= 0
}

// isPlainVarName reports whether name is a plain shell identifier.
func isPlainVarName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// isAllDigits reports whether name is a positional parameter number.
func isAllDigits(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

// lookupScriptVar resolves a variable from tracked assignments or
// the hook environment. An unset variable expands empty, as it does
// in the hook shell, and counts resolved; a tracked value carrying
// the substitution placeholder taints the result unresolved.
func lookupScriptVar(name string, vars map[string]string) (string, bool) {
	if strings.Contains(name, "\x00") {
		return "\x00", false
	}
	if value, ok := vars[name]; ok {
		return value, !strings.Contains(value, "\x00")
	}
	if isSpecialParam(name) {
		// $?, $#, $*, $@, $-, $$, $!, $0: their values depend on
		// shell execution state this pin does not model, so the
		// expansion stays unresolved (fail closed) instead of
		// being treated as literal path text.
		return "\x00", false
	}
	for _, allowed := range hookEnvNames {
		if strings.EqualFold(allowed, name) {
			return os.Getenv(name), true
		}
	}
	return "", true
}

// substitutionSpans returns the spans [start,end) and inner commands
// of the $(...) and backtick substitutions in one segment text.
func substitutionSpans(text string) ([][2]int, []string) {
	var spans [][2]int
	var inners []string
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '`':
			end := i + 1
			for end < len(text) && text[end] != '`' {
				if text[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(text) {
				return spans, inners
			}
			spans = append(spans, [2]int{i, end + 1})
			inners = append(inners, text[i+1:end])
			i = end
		case text[i] == '$' && i+1 < len(text) && text[i+1] == '(':
			end := matchingParenEnd(text, i+1)
			spans = append(spans, [2]int{i, end})
			innerEnd := end - 1
			if innerEnd < i+2 || text[end-1] != ')' {
				innerEnd = end
			}
			inners = append(inners, text[i+2:innerEnd])
			i = end - 1
		}
	}
	return spans, inners
}

// matchingParenEnd returns the index just past the paren matching the
// '(' at open, honoring quotes and nested substitutions.
func matchingParenEnd(text string, open int) int {
	depth := 0
	var quote byte
	for j := open; j < len(text); j++ {
		c := text[j]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if quote == '"' {
			if c == '\\' {
				j++
				continue
			}
			if c == '$' && j+1 < len(text) && text[j+1] == '(' {
				j = matchingParenEnd(text, j+1) - 1
				continue
			}
			if c == '"' {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'':
			quote = '\''
		case '"':
			quote = '"'
		case '\\':
			j++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return len(text)
}

// isSubstitutionStart reports whether a command substitution,
// backtick span or process substitution starts at i in the given
// quote state (process substitutions are active only unquoted).
func isSubstitutionStart(text string, i int, quote byte) bool {
	if i >= len(text) {
		return false
	}
	switch text[i] {
	case '`':
		return true
	case '$':
		return i+1 < len(text) && text[i+1] == '('
	case '<', '>':
		return quote == 0 && i+1 < len(text) && text[i+1] == '('
	}
	return false
}

// substitutionSpanEnd returns the index just past the substitution
// span starting at i.
func substitutionSpanEnd(text string, i int) int {
	if text[i] == '`' {
		for j := i + 1; j < len(text); j++ {
			if text[j] == '\\' {
				j++
				continue
			}
			if text[j] == '`' {
				return j + 1
			}
		}
		return len(text)
	}
	return matchingParenEnd(text, i+1)
}

// evalEchoCommand evaluates an inner command that is exactly an
// echo or printf of resolvable words.
func evalEchoCommand(inner, workDir string, vars map[string]string, mode scriptShellMode) (string, bool) {
	tokens := scriptTokensFor(inner, mode != shellCmd)
	if len(tokens) == 0 {
		return "", false
	}
	verb := tokens[0].Text()
	if verb != "echo" && verb != "printf" {
		return "", false
	}
	var args []string
	for _, tok := range tokens[1:] {
		if isSeparatorToken(tok) {
			return "", false
		}
		if verb == "echo" && strings.HasPrefix(tok.Text(), "-") && strings.Trim(tok.Text(), "-neE") == "" {
			continue
		}
		value, resolved := expandScriptToken(tok, workDir, vars, mode)
		if !resolved {
			return "", false
		}
		args = append(args, value)
	}
	if verb == "printf" {
		if len(args) == 0 {
			return "", false
		}
		format := args[0]
		rest := args[1:]
		var b strings.Builder
		next := 0
		// The format is reused until every argument is consumed;
		// backslash escapes in it are processed on every pass,
		// whether or not it contains a % conversion.
		for {
			startNext := next
			for i := 0; i < len(format); i++ {
				if format[i] == '\\' && i+1 < len(format) {
					esc := format[i+1]
					switch {
					case esc == 'n':
						b.WriteByte('\n')
					case esc == 't':
						b.WriteByte('\t')
					case esc == 'r':
						b.WriteByte('\r')
					case esc == 'a':
						b.WriteByte('\a')
					case esc == 'b':
						b.WriteByte('\b')
					case esc == 'f':
						b.WriteByte('\f')
					case esc == 'v':
						b.WriteByte('\v')
					case esc == '\\':
						b.WriteByte('\\')
					case esc == '%':
						b.WriteByte('%')
					case esc == 'c':
						// \c stops all output, format reuse included.
						return b.String(), true
					case esc >= '0' && esc <= '7':
						// Octal: up to three digits, or a leading
						// zero plus up to three more.
						j := i + 1
						limit := 3
						if format[j] == '0' {
							limit = 4
						}
						value := 0
						for j < len(format) && format[j] >= '0' && format[j] <= '7' && j-(i+1) < limit {
							value = value*8 + int(format[j]-'0')
							j++
						}
						if value == 0 || value > 255 {
							return "", false
						}
						b.WriteByte(byte(value))
						// The common i++ below and the loop
						// post-increment both advance, so land
						// two before the first unconsumed byte.
						i = j - 2
					default:
						// An escape this evaluator does not model:
						// fail closed instead of fabricating output.
						return "", false
					}
					i++
					continue
				}
				if format[i] != '%' {
					b.WriteByte(format[i])
					continue
				}
				if i+1 >= len(format) {
					return "", false
				}
				switch format[i+1] {
				case '%':
					b.WriteByte('%')
				case 's':
					if next >= len(rest) {
						b.WriteString("")
					} else {
						b.WriteString(rest[next])
						next++
					}
				default:
					return "", false
				}
				i++
			}
			if next >= len(rest) {
				break
			}
			if next == startNext {
				next++
			}
		}
		return b.String(), true
	}
	return strings.Join(args, " "), true
}

// resolveScriptDir resolves a cd target against the current base.
func resolveScriptDir(target, cwd string) string {
	if target == "" || target == "-" {
		return cwd
	}
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	return filepath.Clean(filepath.Join(cwd, target))
}

// scriptInterpreterName returns the interpreter name of a token (its
// lowercased base without a .exe suffix), or "" when it names none.
func scriptInterpreterName(token string) string {
	base := strings.ToLower(filepath.Base(token))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "sh", "bash", "zsh", "dash", "env", "python", "python3", "pwsh", "powershell", "cmd", "node", "ruby", "perl", "php", "source", ".":
		return base
	}
	return ""
}

// digestPath is the path stored in a digest: relative to the workdir
// when the file is under it, so identical bytes in a session checkout
// and a worktree child pin the same hash; absolute otherwise.
func digestPath(workDir, path string) string {
	if !workspace.Within(workDir, path) || len(path) < len(workDir) || !strings.EqualFold(path[:len(workDir)], workDir) {
		return path
	}
	rel := strings.TrimPrefix(path[len(workDir):], string(filepath.Separator))
	if rel == "" {
		return "."
	}
	return rel
}

// segKind is the quoting of one token segment: only text physically
// inside single quotes is literal; unquoted and double-quoted text
// expands (the tilde only in an unquoted first segment).
type segKind int

const (
	segUnquoted segKind = iota
	segSingle
	segDouble
	// segLiteral is text an escape made literal (`\$`, `\"`): it
	// expands nothing and starts no substitution.
	segLiteral
)

// scriptSegment is one run of a token under one quoting.
type scriptSegment struct {
	text string
	kind segKind
}

// scriptToken is one token of a hook command as its segments, with
// quote provenance preserved per segment.
type scriptToken struct {
	segments []scriptSegment
}

// Text returns the token's literal text with all quoting removed.
func (t scriptToken) Text() string {
	var b strings.Builder
	for _, segment := range t.segments {
		b.WriteString(segment.text)
	}
	return b.String()
}

// scriptSeparator is the token text emitted for a plain command
// separator (`;` and newlines): it ends one simple command, so the
// collector can tell a missing cd operand from the next command's
// first token. The grouping and list operators carry their own
// texts ("(", ")", "|", "&", "&&", "||").
const scriptSeparator = ";"

// isSeparatorToken reports whether a token is an emitted command
// separator (one unquoted segment), as opposed to a quoted literal
// ";" that happens to share the text.
func isSeparatorToken(tok scriptToken) bool {
	if len(tok.segments) != 1 || tok.segments[0].kind != segUnquoted {
		return false
	}
	switch tok.segments[0].text {
	case scriptSeparator, "&&", "||", "|", "&", "(", ")":
		return true
	}
	return false
}

// scriptTokensFor splits a hook command into tokens the way the
// shell that runs it groups them for the paths that matter here:
// quoted spans stay one token with the quotes removed — double
// quotes everywhere, single quotes only where groupSingle says the
// shell groups them (POSIX, and inside a PowerShell payload;
// cmd.exe has no single quoting, so an apostrophe there must not
// swallow the rest of the line) — an escaped separator joins its
// token, a line continuation joins the lines it splits, whitespace
// separates tokens within a command, and command separators are
// emitted as scriptSeparator tokens. A backslash is an ordinary
// byte under cmd.exe, a caret escape there.
func scriptTokensFor(command string, groupSingle bool) []scriptToken {
	cmdStyle := runtime.GOOS == "windows"
	continuationLen := func(at int) int {
		if at+1 >= len(command) {
			return 0
		}
		if command[at+1] == '\n' {
			return 2
		}
		if command[at+1] == '\r' && at+2 < len(command) && command[at+2] == '\n' {
			return 3
		}
		return 0
	}
	var tokens []scriptToken
	var segments []scriptSegment
	var cur strings.Builder
	var curKind segKind
	segOpen := false
	endSegment := func() {
		if segOpen {
			segments = append(segments, scriptSegment{text: cur.String(), kind: curKind})
			cur.Reset()
			segOpen = false
		}
	}
	atWordStart := true
	startSegment := func(kind segKind) {
		atWordStart = false
		if segOpen && curKind != kind {
			endSegment()
		}
		curKind = kind
		segOpen = true
	}
	write := func(c byte) {
		atWordStart = false
		startSegment(curKind)
		cur.WriteByte(c)
	}
	writeLiteral := func(c byte) {
		atWordStart = false
		endSegment()
		segments = append(segments, scriptSegment{text: string(c), kind: segLiteral})
	}
	flush := func() {
		endSegment()
		if len(segments) > 0 {
			tokens = append(tokens, scriptToken{segments: segments})
			segments = nil
		}
	}
	var quote byte
	for i := 0; i < len(command); i++ {
		c := command[i]
		if !cmdStyle && quote == 0 && c == '#' && atWordStart {
			// A POSIX comment runs to the newline: nothing in it
			// is command text (the newline itself separates).
			for i < len(command) && command[i] != '\n' {
				i++
			}
			i--
			continue
		}
		if !cmdStyle && quote != '\'' && isSubstitutionStart(command, i, quote) {
			// A substitution span belongs to this token whole:
			// consume it raw so its inner separators and quotes
			// cannot leak into the parent token stream.
			end := substitutionSpanEnd(command, i)
			for ; i < end; i++ {
				write(command[i])
			}
			i--
			continue
		}
		if quote != 0 {
			if quote == '"' && !cmdStyle && c == '\\' {
				if n := continuationLen(i); n > 0 {
					i += n - 1
					continue
				}
				if i+1 < len(command) && strings.IndexByte("$`\"\\", command[i+1]) >= 0 {
					i++
					writeLiteral(command[i])
					continue
				}
			}
			if c == quote {
				quote = 0
				endSegment()
				curKind = segUnquoted
			} else {
				write(c)
			}
			continue
		}
		if !cmdStyle && c == '\\' && i+1 < len(command) {
			if n := continuationLen(i); n > 0 {
				i += n - 1
				continue
			}
			i++
			writeLiteral(command[i])
			continue
		}
		if cmdStyle && c == '^' && i+1 < len(command) {
			if n := continuationLen(i); n > 0 {
				i += n - 1
				continue
			}
			i++
			writeLiteral(command[i])
			continue
		}
		switch {
		case c == '"':
			quote = c
			startSegment(segDouble)
		case groupSingle && c == '\'':
			quote = c
			startSegment(segSingle)
		case c == '(' && segOpen && curKind == segUnquoted && strings.HasSuffix(cur.String(), "$"):
			// A substitution opener belongs to the word it
			// follows: keep the span in one segment so the
			// collector can recurse into it as a subshell.
			write(c)
		case isScriptTokenSeparator(c):
			flush()
			atWordStart = true
			switch c {
			case ' ', '\t', '\r':
				// plain whitespace: no token
			case '(':
				tokens = append(tokens, scriptToken{segments: []scriptSegment{{text: "("}}})
			case ')':
				tokens = append(tokens, scriptToken{segments: []scriptSegment{{text: ")"}}})
			case '|':
				if i+1 < len(command) && command[i+1] == '|' {
					i++
					tokens = append(tokens, scriptToken{segments: []scriptSegment{{text: "||"}}})
				} else {
					tokens = append(tokens, scriptToken{segments: []scriptSegment{{text: "|"}}})
				}
			case '&':
				if i+1 < len(command) && command[i+1] == '&' {
					i++
					tokens = append(tokens, scriptToken{segments: []scriptSegment{{text: "&&"}}})
				} else {
					tokens = append(tokens, scriptToken{segments: []scriptSegment{{text: "&"}}})
				}
			default:
				tokens = append(tokens, scriptToken{segments: []scriptSegment{{text: scriptSeparator}}})
			}
		default:
			write(c)
		}
	}
	flush()
	return tokens
}

// isScriptTokenSeparator reports whether c separates command tokens
// for the script scan outside quotes: shell whitespace and grouping
// characters.
func isScriptTokenSeparator(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', ';', '|', '&', '(', ')', '<', '>', '`':
		return true
	default:
		return false
	}
}

// isScriptReference reports whether a token names a file worth
// pinning: it carries a path separator or a script suffix.
func isScriptReference(token string) bool {
	if strings.ContainsAny(token, `/\`) {
		return true
	}
	lower := strings.ToLower(token)
	for _, ext := range scriptExtensions {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// digestScript hashes one referenced file. A missing or unreadable
// file is pinned as missing, so its later appearance changes the hash.
func digestScript(path string) scriptDigest {
	info, err := os.Stat(path)
	if err != nil {
		return scriptDigest{Path: path, Missing: true}
	}
	if !info.Mode().IsRegular() {
		return scriptDigest{Path: path, NotFile: true, Size: info.Size()}
	}
	file, err := os.Open(path)
	if err != nil {
		return scriptDigest{Path: path, Missing: true}
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	// The whole file, streamed: a prefix cap would miss a same-size
	// edit past the cap, which is exactly the change a pin exists for.
	if _, err := io.Copy(hash, file); err != nil {
		return scriptDigest{Path: path, Missing: true}
	}
	return scriptDigest{Path: path, Size: info.Size(), SHA256: hex.EncodeToString(hash.Sum(nil))}
}

// Describe names the origin of the hook in a sentence a model reads.
func (h Hook) Describe() string {
	switch h.Source {
	case SourcePlugin:
		return fmt.Sprintf("the plugin %q", h.Plugin)
	case SourceProject:
		return "the project"
	default:
		return "the user"
	}
}

// Matches reports whether the hook runs for a tool.
//
// The matcher is a regular expression matched against the whole name of the
// tool: "shell" matches the tool "shell" and not "my_shell", and "read_.*"
// matches "read_file". An empty matcher and "*" match every tool.
func (h Hook) Matches(tool string) bool {
	pattern, err := compileMatcher(h.Matcher)
	if err != nil {
		return false
	}
	return matchTool(pattern, tool)
}

// Request is what a hook is told about the call it runs for.
type Request struct {
	// Event is the moment the hook runs at.
	Event Event
	// ToolName is the name of the tool the call is for. It is empty for
	// the events that are not about a call.
	ToolName string
	// ToolInput are the arguments of the call.
	ToolInput map[string]any
	// ToolOutput is what the tool returned. It is empty for the events
	// that run before the call.
	ToolOutput string
	// SessionID is the id of the session.
	SessionID string
	// WorkDir is the directory the session runs in.
	WorkDir string

	// Prompt is the text of the user prompt (UserPromptSubmit).
	Prompt string
	// AgentName is the name of the subagent (SubagentStart/Stop).
	AgentName string
	// Brief is the brief of the subagent (SubagentStart/Stop).
	Brief string
	// Category is the permission category of the call
	// (PermissionRequest/PermissionDenied).
	Category string
	// Reason is the permission reason that prompted or denied the call.
	Reason string
	// Trigger says what started a compaction ("auto").
	Trigger string
	// Kind is the kind of notification (approval, plan,
	// background-finished).
	Kind string
	// Result is what a subagent returned or the error it failed with
	// (SubagentStop).
	Result string
}

// Decision is what a PermissionRequest hook answers on its standard output.
type Decision struct {
	// Decision is "approve" or "deny".
	Decision string `json:"decision"`
	// Reason is an optional explanation.
	Reason string `json:"reason"`
}

// Decision values a PermissionRequest hook may answer.
const (
	DecisionApprove = "approve"
	DecisionDeny    = "deny"
)

// ParseDecision reads the JSON decision of a PermissionRequest hook.
//
// An output that is not a JSON object with a known decision is not a
// decision: the hook said nothing the harness understands, and the human
// decides.
func ParseDecision(output string) (Decision, bool) {
	text := strings.TrimSpace(output)
	if text == "" {
		return Decision{}, false
	}
	var decision Decision
	if err := json.Unmarshal([]byte(text), &decision); err != nil {
		return Decision{}, false
	}
	if decision.Decision != DecisionApprove && decision.Decision != DecisionDeny {
		return Decision{}, false
	}
	return decision, true
}

// Outcome is what one hook produced.
type Outcome struct {
	// Hook is the hook that ran.
	Hook Hook
	// ExitCode is the status the command exited with. A command that
	// could not run at all has the status -1.
	ExitCode int
	// Output is what the command wrote on its standard output and its
	// standard error.
	Output string
	// TimedOut reports whether the command was killed because it took
	// too long.
	TimedOut bool
	// Err is the failure of the command itself, when it could not run.
	Err error
}

// Refused reports whether the hook refused the call.
//
// A command that could not run refused it too: a check that did not happen
// is not a check that passed.
func (o Outcome) Refused() bool {
	return o.Err != nil || o.TimedOut || o.ExitCode != 0
}

// Blocking reports whether the refusal stops the call.
//
// The refusal of a hook of the user or of the project is a decision of the
// user, and it stops the call. The refusal of a hook of a plugin is a
// request of a third party, and it does not stop the call: the call is
// turned into a call the user has to approve.
func (o Outcome) Blocking() bool {
	return o.Hook.Source != SourcePlugin
}

// compileMatcher turns the matcher of a hook into a pattern.
//
// A nil pattern matches every tool.
func compileMatcher(matcher string) (*regexp.Regexp, error) {
	m := strings.TrimSpace(matcher)
	if m == "" || m == "*" {
		return nil, nil
	}
	return regexp.Compile("^(?:" + m + ")$")
}

// matchTool reports whether the pattern matches the tool.
func matchTool(pattern *regexp.Regexp, tool string) bool {
	if pattern == nil {
		return true
	}
	return pattern.MatchString(tool)
}
