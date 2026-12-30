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
	return h.hashWithScripts(nil)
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
	return h.hashWithScripts(scriptDigests(h.Command, workDir))
}

func (h Hook) hashWithScripts(scripts []scriptDigest) string {
	entry := canonicalEntry{
		Event:   string(h.Event),
		Matcher: h.Matcher,
		Command: h.Command,
		MCP:     h.MCP,
		Timeout: int64(h.Timeout / time.Second),
		Async:   h.Async,
		Scripts: scripts,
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
func scriptDigests(command, workDir string) []scriptDigest {
	cmdStyle := runtime.GOOS == "windows"
	var digests []scriptDigest
	seen := map[string]bool{}
	addResolved := func(path string) {
		path = filepath.Clean(path)
		if seen[path] {
			return
		}
		seen[path] = true
		digest := digestScript(path)
		digest.Path = digestPath(workDir, path)
		digests = append(digests, digest)
	}
	var collect func(tokens []scriptToken, cwd string, allowPercent bool, vars map[string]string)
	collect = func(tokens []scriptToken, cwd string, allowPercent bool, vars map[string]string) {
		prevInterpreter := ""
		pendingAssign := map[string]string{}
		sawCommand := false
		expectPayload := false
		expectEncoded := false
		expectValue := false
		payloadGroupSingle := false
		payloadAllowPercent := false
		merged := func() map[string]string { return mergeScriptVars(vars, pendingAssign) }
		for idx := 0; idx < len(tokens); idx++ {
			tok := tokens[idx]
			raw := tok.text
			if expectEncoded {
				expectEncoded = false
				collectEncoded(raw, cwd, vars, collect, addResolved)
				sawCommand = true
				continue
			}
			if expectPayload {
				expectPayload = false
				collect(scriptTokensFor(raw, payloadGroupSingle), cwd, payloadAllowPercent, cloneScriptVars(merged()))
				continue
			}
			if expectValue {
				expectValue = false
				continue
			}
			if raw == scriptSeparator {
				// A simple command ended: its prefix assignments
				// lapse unless it named no command at all, in
				// which case they persist in this shell.
				if !sawCommand {
					for name, value := range pendingAssign {
						vars[name] = value
					}
				}
				pendingAssign = map[string]string{}
				sawCommand = false
				prevInterpreter = ""
				continue
			}
			expanded, _ := expandScriptToken(tok, workDir, merged(), allowPercent)
			if raw == "cd" || (cmdStyle && strings.EqualFold(raw, "cd")) {
				sawCommand = true
				j := idx + 1
				for j < len(tokens) && isCdFlag(tokens[j].text, cmdStyle) {
					j++
				}
				if j < len(tokens) && tokens[j].text != scriptSeparator {
					if dir, resolved := expandScriptToken(tokens[j], workDir, merged(), allowPercent); resolved {
						cwd = resolveScriptDir(dir, cwd)
					}
					// An unresolvable cd target leaves the base
					// where the hook shell would stay: it cannot
					// cd to a variable the hook env does not carry.
					// The separator after it is not consumed, so
					// the next command is still processed.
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
				if kind, isPayload := payloadFlagFor(prevInterpreter, raw, cmdStyle); isPayload {
					expectPayload = true
					payloadGroupSingle = kind != payloadCmd
					payloadAllowPercent = kind == payloadCmd
					prevInterpreter = ""
					continue
				}
				if takesOptionValue(prevInterpreter, raw) {
					expectValue = true
					continue
				}
				if isFlagToken(raw, prevInterpreter, cmdStyle) {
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
				// whatever its name looks like (`bash script`).
				addScriptCandidate(raw, expanded, cwd, true, addResolved)
				prevInterpreter = ""
				continue
			}
			if name, value, ok := scriptAssignment(raw); ok {
				expandedValue, _ := expandScriptToken(scriptToken{text: value}, workDir, merged(), allowPercent)
				pendingAssign[name] = expandedValue
				continue
			}
			if name := scriptInterpreterName(expanded); name != "" {
				prevInterpreter = name
				sawCommand = true
				continue
			}
			sawCommand = true
			addScriptCandidate(raw, expanded, cwd, false, addResolved)
		}
	}
	collect(scriptTokensFor(command, !cmdStyle), workDir, cmdStyle, map[string]string{})
	return digests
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
		if low == "-command" {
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
		return token == "-o"
	case "python", "python3":
		return token == "-W" || token == "-X" || token == "-m"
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
func collectEncoded(encoded, cwd string, vars map[string]string, collect func([]scriptToken, string, bool, map[string]string), addResolved func(string)) {
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err == nil {
		if text, ok := decodeUTF16LE(decoded); ok {
			collect(scriptTokensFor(text, true), cwd, false, cloneScriptVars(vars))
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

// expandScriptToken expands a token the way the shell that runs it
// would: the project-dir spellings, a leading tilde (unquoted only),
// tracked assignments, and the variables the hook environment
// actually carries (hookEnvNames plus the hook contract) — never
// from the harness environment the hook cannot see. A single-quoted
// token expands nothing. The bool reports whether every variable in
// the token resolved; an unresolved one stays spelled out and marks
// the result unresolvable, so callers (cd handling) can decline to
// chase it. Percent vars expand only where allowPercent says the
// shell is cmd.exe.
func expandScriptToken(token scriptToken, workDir string, vars map[string]string, allowPercent bool) (string, bool) {
	if token.singleQuoted {
		return token.text, true
	}
	s := strings.ReplaceAll(token.text, "${CLAUDE_PROJECT_DIR}", workDir)
	s = strings.ReplaceAll(s, "$env:CLAUDE_PROJECT_DIR", workDir)
	s = strings.ReplaceAll(s, "$CLAUDE_PROJECT_DIR", workDir)
	s = strings.ReplaceAll(s, "%CLAUDE_PROJECT_DIR%", workDir)
	if !token.doubleQuoted && (s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			s = filepath.Join(home, s[1:])
		}
	}
	resolved := true
	s = os.Expand(s, func(name string) string {
		if value, ok := vars[name]; ok {
			return value
		}
		for _, allowed := range hookEnvNames {
			if strings.EqualFold(allowed, name) {
				return os.Getenv(name)
			}
		}
		resolved = false
		return "${" + name + "}"
	})
	if allowPercent {
		s, resolved = expandPercentVars(s, vars, resolved)
	}
	return s, resolved
}

// expandPercentVars expands cmd-style %NAME% pairs from the tracked
// assignments and the hook environment, reporting whether every pair
// resolved.
func expandPercentVars(s string, vars map[string]string, resolved bool) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		end := strings.IndexByte(s[i+1:], '%')
		if end < 0 {
			b.WriteString(s[i:])
			break
		}
		name := s[i+1 : i+1+end]
		if name == "" || strings.ContainsAny(name, " \t") {
			b.WriteByte('%')
			i++
			continue
		}
		if value, ok := vars[name]; ok {
			b.WriteString(value)
		} else if hookCarries(name) {
			b.WriteString(os.Getenv(name))
		} else {
			resolved = false
			b.WriteString(s[i : i+2+end])
		}
		i += 2 + end
	}
	return b.String(), resolved
}

// hookCarries reports whether the hook environment passes the named
// variable on to hook processes.
func hookCarries(name string) bool {
	for _, allowed := range hookEnvNames {
		if strings.EqualFold(allowed, name) {
			return true
		}
	}
	return false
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
	case "sh", "bash", "zsh", "dash", "env", "python", "python3", "pwsh", "powershell", "cmd", "source", ".":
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

// scriptToken is one token of a hook command with its quote
// provenance: a token carrying any single-quoted segment expands
// nothing (the shell treats it literally), and a double-quoted one
// expands variables but not a leading tilde.
type scriptToken struct {
	text         string
	singleQuoted bool
	doubleQuoted bool
}

// scriptSeparator is the token text emitted for a command separator
// (`;`, `|`, `&`, a newline, a grouping byte): it ends one simple
// command, so the collector can tell a missing cd operand from the
// next command's first token.
const scriptSeparator = ";"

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
	var cur strings.Builder
	curSingle := false
	curDouble := false
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, scriptToken{text: cur.String(), singleQuoted: curSingle, doubleQuoted: curDouble})
			cur.Reset()
			curSingle = false
			curDouble = false
		}
	}
	var quote byte
	for i := 0; i < len(command); i++ {
		c := command[i]
		if quote != 0 {
			if quote == '"' && !cmdStyle && c == '\\' && continuationLen(i) > 0 {
				i += continuationLen(i) - 1
				continue
			}
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if !cmdStyle && c == '\\' && i+1 < len(command) {
			if n := continuationLen(i); n > 0 {
				i += n - 1
				continue
			}
			i++
			cur.WriteByte(command[i])
			continue
		}
		if cmdStyle && c == '^' && i+1 < len(command) {
			if n := continuationLen(i); n > 0 {
				i += n - 1
				continue
			}
			i++
			cur.WriteByte(command[i])
			continue
		}
		switch {
		case c == '"':
			quote = c
			curDouble = true
		case groupSingle && c == '\'':
			quote = c
			curSingle = true
		case isScriptTokenSeparator(c):
			flush()
			if c != ' ' && c != '\t' && c != '\r' {
				tokens = append(tokens, scriptToken{text: scriptSeparator})
			}
		default:
			cur.WriteByte(c)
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
