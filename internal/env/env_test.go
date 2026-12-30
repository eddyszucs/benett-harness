package env

import (
	"strings"
	"testing"
)

func TestSafeKeepsTheAllowlistAndDropsCredentials(t *testing.T) {
	t.Setenv("PATH", "/bin")
	t.Setenv("BENETT_TEST_TOKEN", "the-secret")
	t.Setenv("BENETT_TEST_VISIBLE", "visible")

	got := Safe([]string{"BENETT_TEST_VISIBLE", "BENETT_TEST_TOKEN"}, nil)
	text := strings.Join(got, "\n")
	if !strings.Contains(text, "PATH=") {
		t.Error("PATH is not in the safe environment")
	}
	if !strings.Contains(text, "BENETT_TEST_VISIBLE=visible") {
		t.Error("the explicitly allowed variable is not in the safe environment")
	}
	if strings.Contains(text, "the-secret") {
		t.Error("a credential-shaped name was inherited")
	}
}

func TestExplicitValuesAreKept(t *testing.T) {
	got := Safe(nil, map[string]string{"BENETT_TEST_TOKEN": "explicit"})
	text := strings.Join(got, "\n")
	if !strings.Contains(text, "BENETT_TEST_TOKEN=explicit") {
		t.Error("an explicit user value was dropped")
	}
}

func TestIsCredentialName(t *testing.T) {
	for _, name := range []string{"MINIMAX_API_KEY", "AWS_SECRET_ACCESS_KEY", "GH_TOKEN", "DB_PASSWORD", "STRIPE_SECRET_KEY", "APP_PRIVATE_KEY", "MY_ENCRYPTION_KEY", "BENNETT_MCP_DOCS", "BENNETT_MCP_XYZ"} {
		if !IsCredentialName(name) {
			t.Errorf("IsCredentialName(%q) = false", name)
		}
	}
	for _, name := range []string{"PATH", "HOME", "GOPATH", "JAVA_HOME"} {
		if IsCredentialName(name) {
			t.Errorf("IsCredentialName(%q) = true", name)
		}
	}
}

// TestIsCredentialNameIgnoresCase pins the normalization contract of the
// one credential filter: the name is upper-cased inside the function, so
// a caller that passes the machine spelling or a lower-case spelling
// gets the same answer. The copies in the hooks and MCP packages made
// their callers upper-case first; this is the behavior they unify on.
func TestIsCredentialNameIgnoresCase(t *testing.T) {
	for _, name := range []string{"minimax_api_key", "Gh_Token", "db_password", "api_key", "token", "my_secret", "app_credentials", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "DB_PASSWD", "APP_CREDENTIAL", "AWS_SESSION_TOKEN", "GITHUB_TOKEN"} {
		if !IsCredentialName(name) {
			t.Errorf("IsCredentialName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"monkey", "tokenizer", "secretary", "passwordless", "API_KEYSTORE", "BENNETT_SESSION_ID", "CLAUDE_PROJECT_DIR"} {
		if IsCredentialName(name) {
			t.Errorf("IsCredentialName(%q) = true, want false", name)
		}
	}
}
