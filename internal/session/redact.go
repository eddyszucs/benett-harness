package session

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/env"
)

// Redacted is what a credential is replaced with.
//
// The marker says that something was there, so a reader of the transcript
// knows the value was removed on purpose and does not read the absence as
// a fact about the world.
const Redacted = "[REDACTED]"

// credentialPatterns are the credential shapes the transcript never stores.
//
// They mirror the patterns of scripts/secret-scan.sh: the same shapes the
// repository refuses to publish are the shapes a transcript refuses to keep.
// The list is deliberately high-signal, so an ordinary sentence that talks
// about keys is not mangled.
var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-ant-api[0-9]{2}-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`sk-cp-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`sk-or-v1-[A-Za-z0-9]{16,}`),
	regexp.MustCompile(`sk-proj-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`ghp_[A-Za-z0-9]{30,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`AIza[0-9A-Za-z_-]{30,}`),
	regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`),
	// A truncated PEM block still must not keep its header in a transcript.
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)(aws_secret_access_key\s*[=:]\s*)[A-Za-z0-9/+=]{30,}`),
	regexp.MustCompile(`Bearer [A-Za-z0-9._~+/=-]{24,}`),

	// A password or token assigned to a name. The whole assignment is
	// replaced, including the name, so neither the key nor the value is
	// kept. The value needs a sign of being a secret (at least four
	// non-space characters after = or :) and prose such as "the password
	// policy" has no assignment and is left alone.
	regexp.MustCompile(`(?i)[A-Za-z0-9_.-]*(?:password|passwd|client_secret|access_token|refresh_token|auth_token|api_secret)\s*[=:]\s*[^\s"']{4,}`),

	// An HTTP Basic credential and the npm registry auth token, the two
	// shapes a shell command or a config file leaks most often.
	regexp.MustCompile(`(?i)authorization:\s*basic\s+[A-Za-z0-9+/=]{8,}`),
	regexp.MustCompile(`(?i)_authtoken\s*=\s*[^\s"']{8,}`),

	// The key of the harness itself. The configuration of a provider may
	// hold the key in the file, and a tool that reads the configuration
	// hands it to the model.
	regexp.MustCompile(`(?i)("api_key"\s*:\s*")[^"]+(")`),
	regexp.MustCompile(`(?i)(api[_-]?key\s*[=:]\s*)[^\s"']{12,}`),

	// A token of a session: three parts, separated by dots, each of them
	// a run of base64url characters.
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
}

// Redact replaces the credential-shaped strings of a text.
//
// The function is applied to everything the transcript stores: the
// arguments of a tool call, the output of a tool, the text of a message and
// the summary of a compaction. A secret that reaches the transcript through
// the output of a tool is as much a secret as one that reaches it through
// an argument.
func Redact(text string) string {
	if text == "" {
		return text
	}

	// The exact configured values first: a shape no pattern knows (a
	// sk_live_ key, a token of a provider this build has never seen)
	// is still removed when the harness itself holds it under a
	// credential name.
	for _, value := range configuredSecretValues() {
		text = strings.ReplaceAll(text, value, Redacted)
	}
	for _, pattern := range credentialPatterns {
		if !pattern.MatchString(text) {
			continue
		}
		text = pattern.ReplaceAllString(text, Redacted)
	}
	return text
}

// minConfiguredSecretLen is the shortest configured value worth
// replacing everywhere it appears: below it the replacement would
// mangle ordinary text that merely contains the same short string.
const minConfiguredSecretLen = 8

// configuredSecretValues returns the values of the environment
// variables whose names say they carry a credential — the provider
// keys named by the configuration, the search key, the MCP client
// secrets, and any other *_KEY / *_SECRET / *_TOKEN the user exported
// for this session. The names come from env.IsCredentialName, the one
// credential-name rule of the harness; the values are used only for
// the replacement above and are never logged. Longest first, so a
// value that contains another is removed whole.
func configuredSecretValues() []string {
	var values []string
	seen := map[string]bool{}
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || len(value) < minConfiguredSecretLen {
			continue
		}
		if !env.IsCredentialName(name) || seen[value] {
			continue
		}
		seen[value] = true
		values = append(values, value)
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	return values
}

// RedactValue returns a copy of a value with every string in it redacted.
//
// The copy matters: the transcript may not change the value the model gets
// to see, and the live conversation keeps the real text. Hooks payloads for
// third-party plugins, the headless JSON events and the auto-reviewer walk
// their values through this one walker, so what counts as a credential is
// decided in exactly one place.
func RedactValue(value any) any {
	switch v := value.(type) {
	case string:
		return Redact(v)

	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = RedactValue(item)
		}
		return out

	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = RedactValue(item)
		}
		return out

	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = Redact(item)
		}
		return out

	default:
		// json.Number reaches here from the decoder of ExtraContent and is
		// returned unchanged, so a large integer does not round-trip through
		// float64 and lose precision.
		return value
	}
}

// redactEvent removes the credentials of an event.
//
// The event is about to be written to the transcript, and the transcript is
// the thing that may be shared. The caller keeps its own copy of the text:
// the live conversation shows what the tool said, because the user is
// looking at his own session, and a marker in the middle of a line of
// output is a lie about what happened.
func redactEvent(ev *Event) {
	if ev.Session != nil {
		session := *ev.Session
		session.Model = Redact(session.Model)
		session.WorkDir = Redact(session.WorkDir)
		session.Version = Redact(session.Version)
		session.Reason = Redact(session.Reason)
		ev.Session = &session
	}

	if ev.Message != nil {
		message := *ev.Message
		blocks := make([]string, len(message.Blocks))
		for i, block := range message.Blocks {
			blocks[i] = Redact(block)
		}
		message.Blocks = blocks
		message.ReasoningContent = Redact(message.ReasoningContent)
		ev.Message = &message
	}

	if ev.Tool != nil {
		tool := *ev.Tool
		tool.Name = Redact(tool.Name)
		tool.Output = Redact(tool.Output)
		if tool.Input != nil {
			tool.Input, _ = RedactValue(tool.Input).(map[string]any)
		}
		// ExtraContent is an opaque provider object, so walk it structurally
		// rather than as text. Re-marshaling sorts its keys, which is
		// acceptable: key order is not semantic for the providers that
		// consume it, and a thought_signature value survives unless it
		// matches a credential pattern, in which case redaction wins over
		// replay. An object that does not parse, or that does not re-encode,
		// is dropped rather than stored verbatim, because an extension the
		// redactor cannot walk could hide a credential in a form the string
		// patterns cannot see. Numbers are decoded as json.Number so a large
		// integer in the extension survives the round trip exactly.
		if len(tool.ExtraContent) > 0 {
			decoder := json.NewDecoder(bytes.NewReader(tool.ExtraContent))
			decoder.UseNumber()
			var v any
			if err := decoder.Decode(&v); err != nil {
				tool.ExtraContent = nil
			} else if _, err := decoder.Token(); err != io.EOF {
				// Trailing content after the first JSON value: refuse it
				// rather than silently discarding the extra tokens.
				tool.ExtraContent = nil
			} else if encoded, err := json.Marshal(RedactValue(v)); err != nil {
				tool.ExtraContent = nil
			} else {
				tool.ExtraContent = encoded
			}
		}
		ev.Tool = &tool
	}

	if ev.Compaction != nil {
		compaction := *ev.Compaction
		compaction.Summary = Redact(compaction.Summary)
		ev.Compaction = &compaction
	}

	if ev.Skill != nil {
		skill := *ev.Skill
		skill.Name = Redact(skill.Name)
		ev.Skill = &skill
	}

	if ev.Command != nil {
		command := *ev.Command
		command.Name = Redact(command.Name)
		ev.Command = &command
	}

	if ev.Metadata != nil {
		metadata := *ev.Metadata
		if metadata.Name != nil {
			name := Redact(*metadata.Name)
			metadata.Name = &name
		}
		ev.Metadata = &metadata
	}

	if ev.PermissionReview != nil {
		review := *ev.PermissionReview
		review.Tool = Redact(review.Tool)
		review.Category = Redact(review.Category)
		review.Outcome = Redact(review.Outcome)
		review.Reason = Redact(review.Reason)
		ev.PermissionReview = &review
	}

	if ev.ModelSwitch != nil {
		switched := *ev.ModelSwitch
		switched.Model = Redact(switched.Model)
		switched.Effort = Redact(switched.Effort)
		ev.ModelSwitch = &switched
	}
}
