package session

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeCredential builds a credential-shaped string.
//
// The shape is assembled at runtime on purpose. The scanner of the
// repository refuses a credential-shaped string in a tracked file, and a
// fixture that looks like a credential in the source is one that has to
// be explained away. The string the test works with is the same shape
// the scanner looks for.
func fakeCredential(prefix string, length int) string {
	return prefix + strings.Repeat("a", length)
}

// fakeUpperCredential builds a credential-shaped string of upper case
// characters, the shape of an AWS access key id.
func fakeUpperCredential(prefix string, length int) string {
	return prefix + strings.Repeat("A", length)
}

// TestRecordDoesNotWriteASecret is the test that matters most for the
// redaction: a credential that reaches a tool argument must not reach the
// transcript.
func TestRecordDoesNotWriteASecret(t *testing.T) {
	secret := fakeCredential("sk-ant-api03-", 32)

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:   "call-1",
			Name: "shell",
			Input: map[string]any{
				"command": "export KEY=" + secret,
				"nested": map[string]any{
					"token": secret,
					"list":  []any{secret, "harmless"},
				},
			},
		}},
		{Type: EventToolResult, Tool: &ToolInfo{
			ID:     "call-1",
			Name:   "shell",
			Output: "the key is " + secret,
		}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"my key is " + secret}}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	data, err := os.ReadFile(store.Path("20261122-153000-a3f1"))
	if err != nil {
		t.Fatal(err)
	}

	body := string(data)
	if strings.Contains(body, secret) {
		t.Error("the transcript holds the secret")
	}
	if !strings.Contains(body, Redacted) {
		t.Error("the transcript does not say that something was removed")
	}

	// The rest of the argument survives: the redaction removes the
	// credential, not the call.
	if !strings.Contains(body, "export KEY=") {
		t.Error("the transcript lost the command that was run")
	}
}

func TestRedactRemovesTheCredentialShapes(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{name: "an anthropic key", in: fakeCredential("sk-ant-api03-", 26)},
		{name: "a minimax key", in: fakeCredential("sk-cp-", 24)},
		{name: "an openrouter key", in: fakeCredential("sk-or-v1-", 16)},
		{name: "an openai key", in: fakeCredential("sk-proj-", 20)},
		{name: "a github token", in: fakeCredential("ghp_", 36)},
		{name: "a github fine grained token", in: fakeCredential("github_pat_", 24)},
		{name: "a slack token", in: fakeCredential("xoxb-", 16)},
		{name: "an aws key", in: fakeUpperCredential("AKIA", 16)},
		{name: "a google key", in: fakeCredential("AIza", 35)},
		{name: "a private key", in: "-----BEGIN " + "RSA " + "PRIVATE KEY-----"},
		{name: "a bearer token", in: fakeCredential("Bearer ", 30)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Redact(tt.in)
			if strings.Contains(got, tt.in) {
				t.Errorf("Redact(%q) = %q, want the credential to be gone", tt.in, got)
			}
			if !strings.Contains(got, Redacted) {
				t.Errorf("Redact(%q) = %q, want it to carry the marker", tt.in, got)
			}
		})
	}
}

func TestRedactRemovesAssignmentsAndAuthHeaders(t *testing.T) {
	// The secret-shaped values are assembled at runtime so no literal
	// assignment of a password sits in this file.
	value := "hunter" + "2"
	shortValue := "abc" + "123"
	basic := "dXNlcjpw" + "YXNz"
	npmToken := "xyz" + "12345"

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "a password assignment is removed whole",
			in:   "DB_PASSWORD=" + value,
			want: Redacted,
		},
		{
			name: "a password key-value keeps neither the value nor the key",
			in:   "password: " + shortValue,
			want: Redacted,
		},
		{
			name: "a basic authorization header is removed",
			in:   "Authorization: Basic " + basic,
			want: Redacted,
		},
		{
			name: "an npm auth token is removed",
			in:   "_authToken=" + npmToken,
			want: Redacted,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Redact(tt.in); got != tt.want {
				t.Errorf("Redact(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestRedactRemovesConfiguredSecretValues checks that the exact value
// of a credential-named environment variable is redacted wherever it
// appears, even when its shape matches no credential pattern: the
// configured names are the source of the values, never the values
// themselves printed anywhere.
func TestRedactRemovesConfiguredSecretValues(t *testing.T) {
	// Assembled at runtime so no credential-shaped literal sits in the
	// tracked test source.
	value := "sk_l" + "ive_" + strings.Repeat("a", 24)
	t.Setenv("STRIPE_SECRET_KEY", value)

	got := Redact("the env shows STRIPE_SECRET_KEY=" + value + " and that is all")
	if strings.Contains(got, value) {
		t.Errorf("Redact kept the configured secret value: %q", got)
	}
	if !strings.Contains(got, Redacted) {
		t.Errorf("Redact = %q, want the redaction marker", got)
	}
	if !strings.Contains(got, "the env shows") || !strings.Contains(got, "and that is all") {
		t.Errorf("Redact = %q, want the text around the value to survive", got)
	}

	walked, ok := RedactValue(map[string]any{"k": "prefix " + value}).(map[string]any)
	if !ok {
		t.Fatal("RedactValue did not return a map")
	}
	if strings.Contains(walked["k"].(string), value) {
		t.Errorf("RedactValue kept the configured secret value: %v", walked["k"])
	}
}

func TestRedactLeavesShortAndOrdinaryEnvValuesAlone(t *testing.T) {
	t.Setenv("SHORT_SECRET", "abc123")
	if got := Redact("the code abc123 stays"); got != "the code abc123 stays" {
		t.Errorf("Redact of a short credential value = %q, want it left alone", got)
	}
	t.Setenv("GREETING", "hello-world-value")
	if got := Redact("say hello-world-value"); got != "say hello-world-value" {
		t.Errorf("Redact of an ordinary env value = %q, want it left alone", got)
	}
}

func TestRedactLeavesOrdinaryTextAlone(t *testing.T) {
	tests := []string{
		"the key of the map is the value",
		"sk-ant-api is the prefix of an anthropic key",
		"AKIA is an AWS access key id",
		"the file is named sk-ant-api03.txt",
		"the password policy is documented",
	}

	for _, in := range tests {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q, want the text to be left alone", in, got)
		}
	}
}

func TestRedactValueWalksTheWholeInput(t *testing.T) {
	secret := fakeUpperCredential("AKIA", 16)

	input := map[string]any{
		"plain":  "harmless",
		"secret": secret,
		"list":   []any{secret},
		"nested": map[string]any{"deeper": secret},
		"number": 42,
	}

	got, ok := RedactValue(input).(map[string]any)
	if !ok {
		t.Fatal("RedactValue did not return a map")
	}

	if got["plain"] != "harmless" {
		t.Errorf("the plain value = %v, want it to be left alone", got["plain"])
	}
	if got["number"] != 42 {
		t.Errorf("the number = %v, want it to be left alone", got["number"])
	}
	if strings.Contains(got["secret"].(string), secret) {
		t.Error("the secret survived in a value")
	}

	list := got["list"].([]any)
	if strings.Contains(list[0].(string), secret) {
		t.Error("the secret survived in a list")
	}

	nested := got["nested"].(map[string]any)
	if strings.Contains(nested["deeper"].(string), secret) {
		t.Error("the secret survived in a nested map")
	}

	// The original is untouched: the live conversation keeps the real
	// value.
	if !strings.Contains(input["secret"].(string), secret) {
		t.Error("the redaction changed the value the model gets to see")
	}
}

func TestRedactKeepsTheTranscriptReadable(t *testing.T) {
	// The marker has to say that something was removed, so a reader of
	// the transcript does not take the absence for a fact.
	got := Redact("the key is " + fakeUpperCredential("AKIA", 16) + " and it works")

	if !strings.Contains(got, "the key is ") {
		t.Errorf("Redact = %q, want the sentence around the credential to survive", got)
	}
	if !strings.Contains(got, "and it works") {
		t.Errorf("Redact = %q, want the sentence around the credential to survive", got)
	}
}

func TestTheTranscriptIsNotWorldReadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows does not carry POSIX permissions: the mode of a file
		// is 0666 whatever mode it was created with, so the check
		// would fail on a file that is not readable by anyone else.
		t.Skip("the permissions of a file are not POSIX on Windows")
	}

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	info, err := os.Stat(store.Path("20261122-153000-a3f1"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the transcript has the mode %v, want 0600", info.Mode().Perm())
	}
}

func TestStoreCreatesTheSessionsDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "sessions")
	store := NewStore(dir)

	writer, err := store.Create("20261122-153000-a3f1", SessionInfo{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, "20261122-153000-a3f1.jsonl")); err != nil {
		t.Errorf("the transcript was not written: %v", err)
	}
}
