package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// fakeMCPChecker stands in for the MCP probe of doctor.
type fakeMCPChecker struct {
	checks  []tui.DoctorCheck
	trusted bool
	called  bool
}

func (f *fakeMCPChecker) Check(_ context.Context, _ config.Paths, trusted bool) []tui.DoctorCheck {
	f.called = true
	f.trusted = trusted
	return f.checks
}

// fixedProbe answers every probe with one status, latency and error.
func fixedProbe(status int, latency time.Duration, err error) ProbeFunc {
	return func(context.Context, string) (int, time.Duration, error) {
		return status, latency, err
	}
}

func findCheck(t *testing.T, checks []tui.DoctorCheck, name string) tui.DoctorCheck {
	t.Helper()
	for _, check := range checks {
		if check.Name == name {
			return check
		}
	}
	var names []string
	for _, check := range checks {
		names = append(names, check.Name)
	}
	t.Fatalf("no check named %q (have: %s)", name, strings.Join(names, ", "))
	return tui.DoctorCheck{}
}

func clearProviderKeys(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "MINIMAX_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY",
		"BENNETT_ANTHROPIC_API_KEY", "BENNETT_MINIMAX_API_KEY", "BENNETT_OPENAI_API_KEY", "BENNETT_OPENROUTER_API_KEY",
		"ACME_API_KEY", "SECRET_API_KEY", "LOCAL_KEY",
	} {
		t.Setenv(name, "")
	}
}

func TestDoctorChecksCredentialsAndReachability(t *testing.T) {
	home, work := appTestEnv(t)
	clearProviderKeys(t)

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "providers": {
	    "acme": {"api_type": "openai", "base_url": "https://acme.example/v1", "api_key_env": "ACME_API_KEY", "models": {"m": {"context_window": 1000}}},
	    "secret": {"api_type": "openai", "base_url": "https://secret.example/v1", "api_key_env": "SECRET_API_KEY", "api_key": "not-for-printing-9f3a", "models": {"m": {"context_window": 1000}}},
	    "localnone": {"api_type": "openai", "base_url": "http://127.0.0.1:1/v1", "auth": "none", "models": {"m": {"context_window": 1000}}},
	    "localkey": {"api_type": "openai", "base_url": "http://localhost:1234/v1", "api_key_env": "LOCAL_KEY", "models": {"m": {"context_window": 1000}}}
	  }
	}`)

	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	mcp := &fakeMCPChecker{checks: []tui.DoctorCheck{
		{Status: tui.DoctorOK, Name: "mcp fake", Detail: "started (1 tools)"},
	}}
	checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
		Version: "v-test",
		Probe:   fixedProbe(401, 12*time.Millisecond, nil),
		MCP:     mcp,
	})

	if acme := findCheck(t, checks, "provider acme key"); acme.Status != tui.DoctorFail ||
		!strings.Contains(acme.Detail, "ACME_API_KEY") ||
		!strings.Contains(acme.Detail, "paste one with /connect") {
		t.Errorf("acme key check = %+v, want fail with the env hint and /connect", acme)
	}
	if anthropic := findCheck(t, checks, "provider anthropic key"); anthropic.Status != tui.DoctorFail ||
		!strings.Contains(anthropic.Detail, "ANTHROPIC_API_KEY") {
		t.Errorf("anthropic key check = %+v, want fail naming the env", anthropic)
	}
	if localNone := findCheck(t, checks, "provider localnone key"); localNone.Status != tui.DoctorWarn ||
		localNone.Detail != "no key (auth none)" {
		t.Errorf("localnone key check = %+v, want warn no key (auth none)", localNone)
	}
	if localKey := findCheck(t, checks, "provider localkey key"); localKey.Status != tui.DoctorWarn ||
		localKey.Detail != "local provider without a key" {
		t.Errorf("localkey key check = %+v, want warn local provider without a key", localKey)
	}
	if secret := findCheck(t, checks, "provider secret key"); secret.Status != tui.DoctorOK ||
		!strings.Contains(secret.Detail, "key found (user config)") {
		t.Errorf("secret key check = %+v, want ok from the user config", secret)
	}
	if reach := findCheck(t, checks, "provider acme reachability"); reach.Status != tui.DoctorOK ||
		!strings.Contains(reach.Detail, "reachable") || !strings.Contains(reach.Detail, "HTTP 401") {
		t.Errorf("acme reachability = %+v, want ok HTTP 401", reach)
	}
	for _, check := range checks {
		if strings.Contains(check.Detail, "not-for-printing-9f3a") {
			t.Fatalf("the credential value reached the report: %+v", check)
		}
	}

	if !mcp.called {
		t.Error("the MCP checker was not called")
	}
	if mcp.trusted {
		t.Error("an untrusted project was reported as trusted to the MCP checker")
	}

	t.Run("env key wins", func(t *testing.T) {
		t.Setenv("ACME_API_KEY", "env-secret-77aa")
		checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
			Probe: fixedProbe(200, time.Millisecond, nil),
			MCP:   mcp,
		})
		acme := findCheck(t, checks, "provider acme key")
		if acme.Status != tui.DoctorOK || !strings.Contains(acme.Detail, "key found (env ACME_API_KEY)") {
			t.Errorf("acme key check = %+v, want ok from the environment", acme)
		}
		if strings.Contains(acme.Detail, "env-secret-77aa") {
			t.Errorf("the credential value reached the check: %q", acme.Detail)
		}
	})
}

func TestDoctorReportsUnreachableProviders(t *testing.T) {
	home, work := appTestEnv(t)
	clearProviderKeys(t)

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "providers": {
	    "acme": {"api_type": "openai", "base_url": "https://acme.example/v1", "api_key_env": "ACME_API_KEY", "models": {"m": {"context_window": 1000}}}
	  }
	}`)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
		Probe: fixedProbe(0, 0, errors.New("dial tcp: timeout")),
		MCP:   &fakeMCPChecker{},
	})
	reach := findCheck(t, checks, "provider acme reachability")
	if reach.Status != tui.DoctorFail ||
		!strings.Contains(reach.Detail, "unreachable") ||
		!strings.Contains(reach.Detail, "check network/proxy") {
		t.Errorf("reachability = %+v, want fail with unreachable and the proxy hint", reach)
	}
}

func TestDoctorLoopbackUnreachableIsWarn(t *testing.T) {
	home, work := appTestEnv(t)
	clearProviderKeys(t)

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "providers": {
	    "localnone": {"api_type": "openai", "base_url": "http://127.0.0.1:1/v1", "auth": "none", "models": {"m": {"context_window": 1000}}}
	  }
	}`)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
		Probe: fixedProbe(0, 0, errors.New("dial tcp 127.0.0.1:1: connectex: connection refused\nsecond line")),
		MCP:   &fakeMCPChecker{},
	})
	reach := findCheck(t, checks, "provider localnone reachability")
	if reach.Status != tui.DoctorWarn ||
		!strings.Contains(reach.Detail, "unreachable") ||
		!strings.Contains(reach.Detail, "local endpoint not running") {
		t.Errorf("reachability = %+v, want warn with the local endpoint hint", reach)
	}
	if strings.Contains(reach.Detail, "check network/proxy") {
		t.Errorf("loopback reachability carries the remote proxy hint: %+v", reach)
	}
	if strings.Contains(reach.Detail, "\n") {
		t.Errorf("loopback reachability detail is not single-line: %q", reach.Detail)
	}
}

func TestDoctorConfigErrorAndWarnings(t *testing.T) {
	t.Run("a parse error is a fail line", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearProviderKeys(t)
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{not json`)

		paths, err := config.ResolvePaths(work)
		if err != nil {
			t.Fatalf("ResolvePaths: %v", err)
		}
		checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
			Probe: fixedProbe(200, time.Millisecond, nil),
			MCP:   &fakeMCPChecker{},
		})

		cfg := findCheck(t, checks, "config")
		if cfg.Status != tui.DoctorFail || !strings.Contains(cfg.Detail, "parse config") {
			t.Errorf("config check = %+v, want fail with the parse error", cfg)
		}
		for _, check := range checks {
			if strings.HasPrefix(check.Name, "provider ") {
				t.Errorf("a provider was checked although the configuration failed: %+v", check)
			}
		}
		if got := findCheck(t, checks, "sessions"); got.Status != tui.DoctorWarn ||
			!strings.Contains(got.Detail, "will be created on first session") {
			t.Errorf("sessions check = %+v, want the missing-directory warning", got)
		}
	})

	t.Run("project warnings are warn lines", func(t *testing.T) {
		_, work := appTestEnv(t)
		clearProviderKeys(t)
		writeFileIn(t, filepath.Join(work, config.DirName, "config.json"), `{"model":"minimax/MiniMax-M3"}`)

		paths, err := config.ResolvePaths(work)
		if err != nil {
			t.Fatalf("ResolvePaths: %v", err)
		}
		mcp := &fakeMCPChecker{}
		checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
			Probe: fixedProbe(200, time.Millisecond, nil),
			MCP:   mcp,
		})
		found := false
		for _, check := range checks {
			if check.Status == tui.DoctorWarn && check.Name == "config" &&
				strings.Contains(check.Detail, "project model is ignored") {
				found = true
			}
		}
		if !found {
			t.Errorf("no warn line for the project warning: %+v", checks)
		}
		if mcp.trusted {
			t.Error("the untrusted project was reported as trusted")
		}
	})
}

func TestRunDoctorOutputAndExitCode(t *testing.T) {
	home, work := appTestEnv(t)
	clearProviderKeys(t)
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "providers": {
	    "acme": {"api_type": "openai", "base_url": "https://acme.example/v1", "api_key_env": "ACME_API_KEY", "models": {"m": {"context_window": 1000}}}
	  }
	}`)
	if err := os.MkdirAll(filepath.Join(home, config.DirName, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}

	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}

	t.Run("text with a failure exits 1", func(t *testing.T) {
		var out bytes.Buffer
		code, err := runDoctor(&out, paths, "v-test", false, DoctorOptions{
			Probe: fixedProbe(200, time.Millisecond, nil),
			MCP:   &fakeMCPChecker{},
		})
		if err != nil {
			t.Fatalf("runDoctor: %v", err)
		}
		if code != 1 {
			t.Errorf("exit code = %d, want 1 because the acme key is missing", code)
		}
		text := out.String()
		if !strings.Contains(text, "✗ provider acme key:") {
			t.Errorf("report does not use the fail glyph:\n%s", text)
		}
		if !strings.Contains(text, "✓ sessions: writable") {
			t.Errorf("report does not say the sessions directory is writable:\n%s", text)
		}
		if !strings.Contains(text, "✓ bench: benett v-test · go "+runtime.Version()) {
			t.Errorf("report has no bench line:\n%s", text)
		}
	})

	t.Run("json with no failure exits 0", func(t *testing.T) {
		t.Setenv("ACME_API_KEY", "acme-key-value")
		t.Setenv("ANTHROPIC_API_KEY", "anthropic-key-value")
		t.Setenv("MINIMAX_API_KEY", "minimax-key-value")
		t.Setenv("OPENROUTER_API_KEY", "openrouter-key-value")
		var out bytes.Buffer
		code, err := runDoctor(&out, paths, "v-test", true, DoctorOptions{
			Probe: fixedProbe(200, time.Millisecond, nil),
			MCP:   &fakeMCPChecker{},
		})
		if err != nil {
			t.Fatalf("runDoctor: %v", err)
		}
		if code != 0 {
			t.Errorf("exit code = %d, want 0 (report %s)", code, out.String())
		}
		var payload struct {
			Checks []tui.DoctorCheck `json:"checks"`
		}
		if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
			t.Fatalf("the JSON report does not parse: %v\n%s", err, out.String())
		}
		if len(payload.Checks) == 0 {
			t.Fatal("the JSON report has no checks")
		}
		if strings.Contains(out.String(), "acme-key-value") {
			t.Error("the credential value reached the JSON report")
		}
	})

	t.Run("a warn only report exits 0", func(t *testing.T) {
		if code := doctorExitCode([]tui.DoctorCheck{
			{Status: tui.DoctorOK},
			{Status: tui.DoctorWarn},
		}); code != 0 {
			t.Errorf("doctorExitCode(ok+warn) = %d, want 0", code)
		}
		if code := doctorExitCode([]tui.DoctorCheck{{Status: tui.DoctorFail}}); code != 1 {
			t.Errorf("doctorExitCode(fail) = %d, want 1", code)
		}
	})
}

// TestDoctorDefsForServerAttributesToolsToTheLongestServerName checks that a
// plugin server nested in another server name owns its tools and the outer
// server does not collect them.
func TestDoctorDefsForServerAttributesToolsToTheLongestServerName(t *testing.T) {
	registry := tools.NewRegistry(
		doctorFakeTool{name: "plugin_demo_tool", display: "plugin/demo/tool"},
		doctorFakeTool{name: "plugin_other", display: "plugin/other", deferred: true},
		doctorFakeTool{name: "unrelated", display: "unrelated/tool"},
	)
	servers := []mcp.Server{{Name: "plugin"}, {Name: "plugin/demo"}}

	tests := []struct {
		name         string
		server       string
		wantDeferred []string
		wantEager    []string
	}{
		{
			name:         "the nested server owns the nested tool",
			server:       "plugin/demo",
			wantEager:    []string{"plugin_demo_tool"},
			wantDeferred: nil,
		},
		{
			name:         "the outer server keeps only its own tool",
			server:       "plugin",
			wantEager:    nil,
			wantDeferred: []string{"plugin_other"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deferredDefs, eagerDefs := doctorDefsForServer(registry, servers, tt.server)
			if got := defNames(deferredDefs); !slices.Equal(got, tt.wantDeferred) {
				t.Errorf("deferred defs = %v, want %v", got, tt.wantDeferred)
			}
			if got := defNames(eagerDefs); !slices.Equal(got, tt.wantEager) {
				t.Errorf("eager defs = %v, want %v", got, tt.wantEager)
			}
			for _, def := range append(append([]provider.ToolDefinition(nil), deferredDefs...), eagerDefs...) {
				if def.Name == "plugin_demo_tool" && tt.server != "plugin/demo" {
					t.Errorf("the nested tool reached the server %q", tt.server)
				}
				if def.Description == "" || def.InputSchema == nil {
					t.Errorf("the provider definition of %q is incomplete: %+v", def.Name, def)
				}
			}
		})
	}
}

// doctorFakeTool is a registry tool for the doctor attribution test.
type doctorFakeTool struct {
	name     string
	display  string
	deferred bool
}

var _ tools.Tool = doctorFakeTool{}
var _ tools.DisplayNamer = doctorFakeTool{}
var _ tools.Deferred = doctorFakeTool{}

func (t doctorFakeTool) Name() string { return t.name }
func (t doctorFakeTool) Description() string {
	return "the description of " + t.name
}
func (t doctorFakeTool) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (t doctorFakeTool) Run(context.Context, map[string]any) (string, error) { return "", nil }
func (t doctorFakeTool) DisplayName() string                                 { return t.display }
func (t doctorFakeTool) Deferred() bool                                      { return t.deferred }

func defNames(defs []provider.ToolDefinition) []string {
	if len(defs) == 0 {
		return nil
	}
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		names = append(names, def.Name)
	}
	return names
}

// TestDoctorMCPStartedCheck checks the doctor line of a started server
// rendered from its deferred and eager tool definitions.
func TestDoctorMCPStartedCheck(t *testing.T) {
	small := func(name string) provider.ToolDefinition {
		return provider.ToolDefinition{Name: name, Description: "a small tool"}
	}
	big := func(name string) provider.ToolDefinition {
		return provider.ToolDefinition{Name: name, Description: strings.Repeat("x", 90000)}
	}

	mixedDeferred := []provider.ToolDefinition{small("srv/one"), small("srv/two")}
	mixedEager := []provider.ToolDefinition{small("srv/three")}
	mixedTokens := provider.EstimateTokens(mixedDeferred) + provider.EstimateTokens(mixedEager)

	bigDeferred := []provider.ToolDefinition{big("srv/big")}
	bigDeferredTokens := provider.EstimateTokens(bigDeferred)
	bigEager := []provider.ToolDefinition{big("srv/big-eager")}
	bigEagerTokens := provider.EstimateTokens(bigEager)
	if bigDeferredTokens <= 20000 || bigEagerTokens <= 20000 {
		t.Fatalf("the big fixtures estimate %d/%d tokens, want both more than 20000", bigDeferredTokens, bigEagerTokens)
	}

	tests := []struct {
		name       string
		server     mcp.Server
		deferred   []provider.ToolDefinition
		eager      []provider.ToolDefinition
		wantStatus string
		wantDetail []string
		notDetail  []string
	}{
		{
			name:       "mixed deferred and eager",
			server:     mcp.Server{Name: "srv"},
			deferred:   mixedDeferred,
			eager:      mixedEager,
			wantStatus: tui.DoctorOK,
			wantDetail: []string{
				fmt.Sprintf("started (3 tools: 2 deferred, 1 eager, ~%d schema tokens)", mixedTokens),
			},
			notDetail: []string{"always_load"},
		},
		{
			name:       "always_load with large eager defs warns",
			server:     mcp.Server{Name: "srv", AlwaysLoad: true},
			eager:      bigEager,
			wantStatus: tui.DoctorWarn,
			wantDetail: []string{
				"0 deferred, 1 eager",
				fmt.Sprintf("~%d schema tokens", bigEagerTokens),
				"always_load",
				fmt.Sprintf("~%d tokens of deferrable tool schemas", bigEagerTokens),
			},
		},
		{
			name:       "large deferred defs without always_load are ok",
			server:     mcp.Server{Name: "srv"},
			deferred:   bigDeferred,
			wantStatus: tui.DoctorOK,
			wantDetail: []string{
				"1 deferred, 0 eager",
				fmt.Sprintf("~%d schema tokens", bigDeferredTokens),
			},
			notDetail: []string{"always_load"},
		},
		{
			name:       "large eager defs without always_load are ok",
			server:     mcp.Server{Name: "srv"},
			eager:      bigEager,
			wantStatus: tui.DoctorOK,
			wantDetail: []string{
				"0 deferred, 1 eager",
				fmt.Sprintf("~%d schema tokens", bigEagerTokens),
			},
			notDetail: []string{"always_load"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := doctorMCPStartedCheck(tt.server, tt.deferred, tt.eager)
			if check.Name != "mcp "+tt.server.Name {
				t.Errorf("check name = %q, want %q", check.Name, "mcp "+tt.server.Name)
			}
			if check.Status != tt.wantStatus {
				t.Errorf("check status = %q, want %q (detail %q)", check.Status, tt.wantStatus, check.Detail)
			}
			for _, want := range tt.wantDetail {
				if !strings.Contains(check.Detail, want) {
					t.Errorf("check detail = %q, want it to contain %q", check.Detail, want)
				}
			}
			for _, unwanted := range tt.notDetail {
				if strings.Contains(check.Detail, unwanted) {
					t.Errorf("check detail = %q, want it not to contain %q", check.Detail, unwanted)
				}
			}
		})
	}
}

func TestDoctorReportsTheSandboxCheck(t *testing.T) {
	home, work := appTestEnv(t)
	clearProviderKeys(t)
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{}`)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
		Version: "v-test",
		Probe:   fixedProbe(200, time.Millisecond, nil),
		MCP:     &fakeMCPChecker{},
	})
	check := findCheck(t, checks, "sandbox")
	if !strings.Contains(check.Detail, "workspace-write") {
		t.Errorf("sandbox check detail = %q, want the default workspace-write level", check.Detail)
	}
	switch runtime.GOOS {
	case "windows":
		if check.Status != tui.DoctorOK || check.Detail != "workspace-write (windows: degraded (privilege strip only))" {
			t.Errorf("sandbox check = %+v, want the degraded Windows line", check)
		}
	case "darwin":
		if check.Status == tui.DoctorOK {
			if !strings.Contains(check.Detail, "seatbelt") {
				t.Errorf("sandbox check = %+v, want the Seatbelt capability", check)
			}
		} else if !strings.Contains(check.Detail, "sandbox-exec") {
			t.Errorf("sandbox check = %+v, want the missing sandbox-exec failure", check)
		}
	case "linux":
		if check.Status != tui.DoctorOK {
			if !strings.Contains(check.Detail, "sandbox") && !strings.Contains(check.Detail, "Landlock") {
				t.Errorf("sandbox check = %+v, want the Landlock failure to be named", check)
			}
		} else if !strings.Contains(check.Detail, "landlock abi") {
			t.Errorf("sandbox check = %+v, want the Landlock capability", check)
		}
	}

	t.Run("full level", func(t *testing.T) {
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{"sandbox":{"level":"full"}}`)
		checks := RunDoctorChecks(context.Background(), paths, DoctorOptions{
			Probe: fixedProbe(200, time.Millisecond, nil),
			MCP:   &fakeMCPChecker{},
		})
		full := findCheck(t, checks, "sandbox")
		if full.Status != tui.DoctorOK || full.Detail != "full (none (full))" {
			t.Errorf("sandbox check = %+v, want full (none (full))", full)
		}
	})
}
