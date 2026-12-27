// Stuck-loop detection: an identical call that has failed twice is refused,
// and the model is told once why so it can change its approach instead of
// repeating the same failure.

package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// stuckDetailLimit bounds the first line of a failure quoted in the recovery
// message and the duplicate refusal.
const stuckDetailLimit = 200

// stuckState is the failure streak of one run.
//
// lastSig is the full failure fingerprint (tool, canonical args and
// normalized output) and count is how many consecutive failures carried it.
// lastCallSig is the tool and canonical args alone, which is all the gate
// can compute before a call runs; it is what the duplicate gate compares.
// pendingRecoveries is a queue: every recovery message queued in one report
// phase is injected, joined by a blank line, not overwritten.
type stuckState struct {
	lastSig           string
	lastCallSig       string
	count             int
	lastDetail        string
	pendingRecoveries []string
}

// reset clears the streak and any recovery waiting to be injected.
func (s *stuckState) reset() {
	*s = stuckState{}
}

// stuckExempt reports whether a tool is a polling tool whose repeated calls
// are expected and neither count toward nor reset the failure streak.
func stuckExempt(toolName string) bool {
	return toolName == "shell_output" || toolName == "agent_wait"
}

// stuckCanonicalArgs renders the arguments of a call as canonical JSON.
// encoding/json sorts map keys, so two calls with the same arguments produce
// the same text; an argument that cannot be marshaled falls back to its Go
// representation.
func stuckCanonicalArgs(input map[string]any) string {
	data, err := json.Marshal(input)
	if err != nil {
		return fmt.Sprintf("%#v", input)
	}
	return string(data)
}

// stuckNormalizeOutput normalizes line endings and drops trailing whitespace
// so a cosmetic difference does not split one failure into two.
func stuckNormalizeOutput(output string) string {
	out := strings.ReplaceAll(output, "\r\n", "\n")
	return strings.TrimRightFunc(out, unicode.IsSpace)
}

// stuckHash returns the sha256 hex of the parts separated by NUL bytes.
func stuckHash(parts ...string) string {
	h := sha256.New()
	for i, part := range parts {
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// stuckCallSignature is the signature of a call without its result: the tool
// name and the canonical arguments.
func stuckCallSignature(toolName string, input map[string]any) string {
	return stuckHash(toolName, stuckCanonicalArgs(input))
}

// stuckFailureSignature is the full fingerprint of a failed call.
func stuckFailureSignature(toolName string, argsJSON, output string) string {
	return stuckHash(toolName, argsJSON, stuckNormalizeOutput(output))
}

// stuckShellExit returns the shell exit status read from the raw output of a
// shell call, or -1 when the call is not a shell call or the raw output
// carries no exit-status line. The raw output is needed because the built
// result may be bounded at a tiny cap that cuts the exit-status line off.
func stuckShellExit(toolName, rawText string) int {
	if toolName != "shell" {
		return -1
	}
	return shellExitStatus(rawText)
}

// observe updates the failure streak with one tool result. text is the built
// (redacted and bounded) result used for the fingerprint and the detail;
// shellExit is the exit status read from the raw output of a shell call (-1
// when not a shell call or unknown). A success resets the streak; a failure
// either extends it or starts a new one. When the same failure reaches two in
// a row, a recovery message is queued for the loop to inject as a user
// message.
func (s *stuckState) observe(toolName string, input map[string]any, text string, isError bool, shellExit int) {
	if stuckExempt(toolName) {
		return
	}

	failed := isError
	if !failed && toolName == "shell" && shellExit > 0 {
		failed = true
	}

	if !failed {
		s.count = 0
		s.lastSig = ""
		s.lastCallSig = ""
		s.lastDetail = ""
		// Already-queued recoveries are deliberately left in place: a
		// recovery triggered by an earlier failure still reaches the model
		// even if a later call in the same report phase succeeded.
		return
	}

	argsJSON := stuckCanonicalArgs(input)
	sig := stuckFailureSignature(toolName, argsJSON, text)
	if sig == s.lastSig {
		s.count++
	} else {
		s.lastSig = sig
		s.count = 1
	}
	s.lastCallSig = stuckHash(toolName, argsJSON)
	s.lastDetail = firstLineBounded(text, stuckDetailLimit)
	if s.count == 2 {
		s.pendingRecoveries = append(s.pendingRecoveries, fmt.Sprintf(
			"Recovery: the call %s with the same arguments has now failed twice with: %s. "+
				"Do not repeat the identical call. Diagnose the error, change the arguments or your approach, or use a different tool.",
			toolName, s.lastDetail))
	}
}

// duplicateRefusal reports whether the call repeats the call that has already
// failed twice with the same arguments, and the refusal text when it does.
func (s *stuckState) duplicateRefusal(toolName string, input map[string]any) (string, bool) {
	if s.count < 2 || s.lastCallSig == "" {
		return "", false
	}
	if stuckCallSignature(toolName, input) != s.lastCallSig {
		return "", false
	}
	return fmt.Sprintf(
		"%s: duplicate call refused: the identical call has already failed twice (%s); "+
			"change the arguments or the approach instead of repeating it",
		toolName, s.lastDetail), true
}

// takeRecovery returns every queued recovery message joined by a blank line
// and clears the queue.
func (s *stuckState) takeRecovery() string {
	if len(s.pendingRecoveries) == 0 {
		return ""
	}
	recovery := strings.Join(s.pendingRecoveries, "\n\n")
	s.pendingRecoveries = nil
	return recovery
}

// firstLineBounded returns the first line of text, trimmed, capped at limit
// bytes on a rune boundary, and sanitized so the result is valid UTF-8.
func firstLineBounded(text string, limit int) string {
	line := strings.TrimSpace(text)
	if index := strings.IndexByte(line, '\n'); index >= 0 {
		line = strings.TrimSpace(line[:index])
	}
	if limit > 0 && len(line) > limit {
		line = line[:limit]
		// If the cut split a valid rune, walk back at most three bytes to
		// drop the incomplete trailing sequence.
		for i := 0; i < 3 && len(line) > 0; i++ {
			r, size := utf8.DecodeLastRuneInString(line)
			if r != utf8.RuneError || size != 1 {
				break
			}
			line = line[:len(line)-1]
		}
	}
	// Bytes invalid inside the line (not only at the cut) are dropped, so
	// the quoted detail is always valid UTF-8 without losing the rest of
	// the line the way a strip-from-the-end loop would.
	return strings.ToValidUTF8(line, "")
}
