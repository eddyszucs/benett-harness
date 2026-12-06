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
	for _, name := range []string{"MINIMAX_API_KEY", "AWS_SECRET_ACCESS_KEY", "GH_TOKEN", "DB_PASSWORD"} {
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
