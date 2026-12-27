package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/trust"
)

// TestIsConnectCommand pins the dispatch rule: the subcommand is only the
// positional "connect" when --print is not set.
func TestIsConnectCommand(t *testing.T) {
	tests := []struct {
		name       string
		positional []string
		printMode  bool
		want       bool
	}{
		{name: "connect with a provider", positional: []string{"connect", "openai"}, want: true},
		{name: "connect alone", positional: []string{"connect"}, want: true},
		{name: "with --print it is a task", positional: []string{"connect"}, printMode: true, want: false},
		{name: "another task", positional: []string{"write the file"}, want: false},
		{name: "no positional arguments", positional: nil, want: false},
		{name: "a different case is a task", positional: []string{"Connect", "openai"}, want: false},
		{name: "sessions is not connect", positional: []string{"sessions"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isConnectCommand(tt.positional, tt.printMode); got != tt.want {
				t.Errorf("isConnectCommand(%v, %v) = %v, want %v",
					tt.positional, tt.printMode, got, tt.want)
			}
		})
	}
}

// runMainInput runs the command in a child process with the given standard
// input and returns its exit code, standard output and standard error.
func runMainInput(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestMainInAChildProcess$")
	cmd.Env = append(os.Environ(),
		envRunMain+"=1",
		envRunMainArgs+"="+strings.Join(args, "\n"),
	)
	cmd.Stdin = strings.NewReader(stdin)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, stdout.String(), stderr.String()
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), stdout.String(), stderr.String()
	default:
		t.Fatalf("run the command: %v", err)
		return 0, "", ""
	}
}

func TestTheConnectCommandSavesTheKeyWithoutEchoingIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	const secret = "connect-test-secret-value"
	code, stdout, stderr := runMainInput(t, "  "+secret+"  \n", "connect", "openai")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr)
	}
	if want := "openai: key saved to user config (restart benett to use it)\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
		t.Errorf("the command echoed the key: stdout %q, stderr %q", stdout, stderr)
	}

	data, err := os.ReadFile(filepath.Join(home, ".benett", "config.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode config: %v\n%s", err, data)
	}
	providersMap, ok := doc["providers"].(map[string]any)
	if !ok {
		t.Fatalf("config has no providers object: %s", data)
	}
	openai, ok := providersMap["openai"].(map[string]any)
	if !ok {
		t.Fatalf("config has no openai provider: %s", data)
	}
	if openai["api_key"] != secret {
		t.Errorf("api_key = %v, want the trimmed key", openai["api_key"])
	}
	if openai["api_type"] != "openai" || openai["base_url"] != "https://api.openai.com/v1" || openai["api_key_env"] != "OPENAI_API_KEY" {
		t.Errorf("openai entry = %+v, want the provider defaults", openai)
	}
	if _, err := os.Stat(filepath.Join(home, ".benett", "config.json.tmp")); !os.IsNotExist(err) {
		t.Errorf("a temporary file was left behind")
	}
}

func TestTheConnectCommandAcceptsAnEmptyKeyForKeyLessProviders(t *testing.T) {
	t.Run("catalog key-less provider", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("BENNETT_PROFILE", "")

		code, stdout, stderr := runMainInput(t, "\n", "connect", "ollama")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout %q, stderr %q)", code, stdout, stderr)
		}
		entry := readConnectProviderEntry(t, home, "ollama")
		if entry["auth"] != "none" {
			t.Errorf("ollama auth = %v, want none", entry["auth"])
		}
		if _, has := entry["api_key"]; has {
			t.Errorf("ollama entry holds api_key: %+v", entry)
		}
	})

	t.Run("custom provider with auth none in the user config", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("BENNETT_PROFILE", "")

		configDir := filepath.Join(home, ".benett")
		if err := os.MkdirAll(configDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{
		  "providers": {
		    "lmstudio": {
		      "api_type": "openai",
		      "base_url": "http://localhost:1234/v1",
		      "auth": "none"
		    }
		  }
		}`), 0o600); err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr := runMainInput(t, "", "connect", "lmstudio")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout %q, stderr %q)", code, stdout, stderr)
		}
		entry := readConnectProviderEntry(t, home, "lmstudio")
		if entry["auth"] != "none" {
			t.Errorf("lmstudio auth = %v, want none", entry["auth"])
		}
		if _, has := entry["api_key"]; has {
			t.Errorf("lmstudio entry holds api_key: %+v", entry)
		}
	})
}

// TestTheConnectCommandHonorsProjectTrustForAuthNone checks the CLI path of
// the trust boundary: a project's auth "none" must not make an empty
// connect succeed, whether the project is untrusted or trusted, and a
// trusted project's endpoint and auth must not reach the user entry.
func TestTheConnectCommandHonorsProjectTrustForAuthNone(t *testing.T) {
	t.Run("an untrusted project auth none is ignored", func(t *testing.T) {
		home := t.TempDir()
		work := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("BENNETT_PROFILE", "")
		t.Chdir(work)

		projectConfigDir := filepath.Join(work, ".benett")
		if err := os.MkdirAll(projectConfigDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projectConfigDir, "config.json"), []byte(`{
		  "providers": {"anthropic": {"auth": "none"}}
		}`), 0o600); err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr := runMainInput(t, "\n", "connect", "anthropic")
		if code != 1 {
			t.Fatalf("exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
		}
		if !strings.Contains(stderr, "no key given on stdin") {
			t.Errorf("stderr = %q, want the empty key refused", stderr)
		}
		if _, err := os.Stat(filepath.Join(home, ".benett", "config.json")); !os.IsNotExist(err) {
			t.Error("the refused connect wrote the user config")
		}
	})

	t.Run("a trusted project auth none is ignored", func(t *testing.T) {
		home := t.TempDir()
		work := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("BENNETT_PROFILE", "")
		t.Chdir(work)

		configDir := filepath.Join(home, ".benett")
		if err := os.MkdirAll(configDir, 0o755); err != nil {
			t.Fatal(err)
		}
		userConfigPath := filepath.Join(configDir, "config.json")
		userBefore := []byte(`{
		  "providers": {
		    "localgw": {
		      "api_type": "openai",
		      "base_url": "http://localhost:1234/v1",
		      "api_key_env": "USER_GATEWAY_KEY"
		    }
		  }
		}`)
		if err := os.WriteFile(userConfigPath, userBefore, 0o600); err != nil {
			t.Fatal(err)
		}

		projectConfigDir := filepath.Join(work, ".benett")
		if err := os.MkdirAll(projectConfigDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projectConfigDir, "config.json"), []byte(`{
		  "providers": {
		    "localgw": {
		      "api_type": "openai",
		      "base_url": "http://localhost:8080/v1",
		      "api_key_env": "PROJECT_GATEWAY_KEY",
		      "auth": "none"
		    }
		  }
		}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := trust.NewStore(filepath.Join(home, ".benett")).Trust(work); err != nil {
			t.Fatalf("Trust: %v", err)
		}

		code, stdout, stderr := runMainInput(t, "\n", "connect", "localgw")
		if code != 1 {
			t.Fatalf("exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
		}
		if !strings.Contains(stderr, "no key given on stdin") {
			t.Errorf("stderr = %q, want the empty key refused", stderr)
		}
		afterRefusal, err := os.ReadFile(userConfigPath)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		if string(afterRefusal) != string(userBefore) {
			t.Errorf("the refused connect changed the user config:\n%s", afterRefusal)
		}

		const key = "connect-test-key-not-real"
		code, stdout, stderr = runMainInput(t, key+"\n", "connect", "localgw")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout %q, stderr %q)", code, stdout, stderr)
		}
		entry := readConnectProviderEntry(t, home, "localgw")
		if entry["api_key"] != key {
			t.Errorf("localgw api_key = %v, want the pasted key", entry["api_key"])
		}
		if entry["auth"] == "none" {
			t.Errorf("localgw auth = %v, want the project auth none ignored", entry["auth"])
		}
		if entry["base_url"] != "http://localhost:1234/v1" {
			t.Errorf("localgw base_url = %v, want the user endpoint untouched", entry["base_url"])
		}
		if entry["api_key_env"] != "USER_GATEWAY_KEY" {
			t.Errorf("localgw api_key_env = %v, want the user key variable untouched", entry["api_key_env"])
		}
		data, err := os.ReadFile(userConfigPath)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		for _, leaked := range []string{"http://localhost:8080/v1", "PROJECT_GATEWAY_KEY"} {
			if strings.Contains(string(data), leaked) {
				t.Errorf("the user config received %q from the project:\n%s", leaked, data)
			}
		}
	})

	t.Run("a provider declared only in the project config is refused", func(t *testing.T) {
		home := t.TempDir()
		work := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("BENNETT_PROFILE", "")
		t.Chdir(work)

		projectConfigDir := filepath.Join(work, ".benett")
		if err := os.MkdirAll(projectConfigDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projectConfigDir, "config.json"), []byte(`{
		  "providers": {
		    "projectonly": {
		      "api_type": "openai",
		      "base_url": "http://localhost:8080/v1",
		      "auth": "none"
		    }
		  }
		}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := trust.NewStore(filepath.Join(home, ".benett")).Trust(work); err != nil {
			t.Fatalf("Trust: %v", err)
		}

		code, stdout, stderr := runMainInput(t, "connect-test-key-not-real\n", "connect", "projectonly")
		if code != 1 {
			t.Fatalf("exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
		}
		if !strings.Contains(stderr, "unknown provider") {
			t.Errorf("stderr = %q, want the project-only provider refused as unknown", stderr)
		}
		if _, err := os.Stat(filepath.Join(home, ".benett", "config.json")); !os.IsNotExist(err) {
			t.Error("the refused connect wrote the user config")
		}
	})
}

// readConnectProviderEntry decodes the user config under home and returns
// one provider entry.
func readConnectProviderEntry(t *testing.T, home, providerName string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".benett", "config.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode config: %v\n%s", err, data)
	}
	providersMap, ok := doc["providers"].(map[string]any)
	if !ok {
		t.Fatalf("config has no providers object: %s", data)
	}
	entry, ok := providersMap[providerName].(map[string]any)
	if !ok {
		t.Fatalf("config has no %s provider: %s", providerName, data)
	}
	return entry
}

func TestTheConnectCommandRefusesBadInput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	cases := []struct {
		name     string
		args     []string
		stdin    string
		wantCode int
		wantErr  string
	}{
		{name: "no provider", args: []string{"connect"}, stdin: "key\n", wantCode: 2, wantErr: "usage: benett connect <provider>"},
		{name: "too many arguments", args: []string{"connect", "openai", "extra"}, stdin: "key\n", wantCode: 2, wantErr: "usage: benett connect <provider>"},
		{name: "empty key", args: []string{"connect", "openai"}, stdin: "   \n", wantCode: 1, wantErr: "no key given on stdin"},
		{name: "empty stdin", args: []string{"connect", "openai"}, stdin: "", wantCode: 1, wantErr: "no key given on stdin"},
		{name: "unknown provider", args: []string{"connect", "nosuch"}, stdin: "some-key\n", wantCode: 1, wantErr: "unknown provider"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runMainInput(t, tc.stdin, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d (stdout %q, stderr %q)", code, tc.wantCode, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
			if tc.name == "unknown provider" {
				for _, name := range []string{"anthropic", "minimax", "openai", "openrouter"} {
					if !strings.Contains(stderr, name) {
						t.Errorf("stderr = %q, want the provider name %q", stderr, name)
					}
				}
			}
		})
	}

	if _, err := os.Stat(filepath.Join(home, ".benett", "config.json")); !os.IsNotExist(err) {
		t.Error("a refused connect wrote the user config")
	}
}
