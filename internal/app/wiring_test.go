package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestProviderNameOf checks the routing name of a model.
//
// A skill may ask for another model of the provider of the session, and for
// no other one: the name of the provider is what decides.
func TestProviderNameOf(t *testing.T) {
	cases := []struct {
		model string
		want  string
	}{
		{model: "minimax/MiniMax-M3.1-Flash", want: "minimax"},
		{model: "openrouter/some/model", want: "openrouter"},
		{model: "minimax", want: "minimax"},
		{model: "", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			if got := providerNameOf(tc.model); got != tc.want {
				t.Errorf("the provider of %q is %q, want %q", tc.model, got, tc.want)
			}
		})
	}
}

// TestKeyEnvName checks the environment variable the key of a provider is
// read from.
//
// The name the configuration declares wins, because the user may have put
// the key of the provider somewhere else.
func TestKeyEnvName(t *testing.T) {
	cases := []struct {
		name string
		// provider is the configuration of the provider.
		provider config.ProviderConfig
		// routing is the name the provider is routed by.
		routing string
		want    string
	}{
		{
			name:     "the name of the configuration",
			provider: config.ProviderConfig{APIKeyEnv: "MY_KEY"},
			routing:  "minimax",
			want:     "MY_KEY",
		},
		{
			name:    "the name of the provider",
			routing: "minimax",
			want:    "BENNETT_MINIMAX_API_KEY",
		},
		{
			// The name of a provider with a dash is spelled with an
			// underscore, because that is the name the configuration
			// reads the key from: the message has to name a variable
			// that exists.
			name:    "a provider with a dash in its name",
			routing: "my-provider",
			want:    "BENNETT_MY_PROVIDER_API_KEY",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cli.KeyEnvName(tc.provider, tc.routing); got != tc.want {
				t.Errorf("the variable is %q, want %q", got, tc.want)
			}
		})
	}
}

// TestWindowFor checks the context window of a model.
//
// The declared window of the configuration wins over the table of the
// provider: the configuration is what the user declared.
func TestWindowFor(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["openrouter"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models:  map[string]config.ModelConfig{"some-model": {ContextWindow: 12345}},
	}

	prov := &stubProvider{}
	window := windowFor(cfg, provider.NewRegistry(map[string]provider.Provider{"stub": prov}), prov)

	cases := []struct {
		model string
		want  int
	}{
		{model: "minimax/MiniMax-M3.1-Flash", want: 1000000},
		{model: "openrouter/some-model", want: 12345},
		{model: "nosuch/model", want: stubContextWindow},
	}

	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			if got := window(tc.model); got != tc.want {
				t.Errorf("the window of %q is %d, want %d", tc.model, got, tc.want)
			}
		})
	}
}

// TestInputWindowFor checks the separate input-token limit of a model and
// the resolved context window of an OpenRouter vendor-prefixed model id. The
// snapshot record of openai/gpt-5.6 publishes context 1050000 and input
// 922000; openrouter/stepfun/step-5 resolves its snapshot context and input
// limit by the fully qualified id the loop callbacks pass.
func TestInputWindowFor(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["openai"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models:  map[string]config.ModelConfig{"gpt-5.6": {}},
	}
	prov := &stubProvider{}
	window := windowFor(cfg, nil, prov)
	input := inputWindowFor(cfg)

	if got := window("openai/gpt-5.6"); got != 1_050_000 {
		t.Errorf("windowFor(openai/gpt-5.6) = %d, want 1050000 from the snapshot", got)
	}
	if got := input("openai/gpt-5.6"); got != 922_000 {
		t.Errorf("inputWindowFor(openai/gpt-5.6) = %d, want 922000 from the snapshot", got)
	}
	if got := window("openrouter/stepfun/step-5"); got != 1_048_576 {
		t.Errorf("windowFor(openrouter/stepfun/step-5) = %d, want 1048576 from the snapshot", got)
	}
	if got := input("openrouter/stepfun/step-5"); got != 1_000_000 {
		t.Errorf("inputWindowFor(openrouter/stepfun/step-5) = %d, want 1000000 from the snapshot", got)
	}
}

// TestTheLimitsOfTheWebFetch checks the limits the session hands to the
// fetch tool.
//
// The configuration decides them, and a limit that is not set falls back to
// the built-in one.
func TestTheLimitsOfTheWebFetch(t *testing.T) {
	cases := []struct {
		name       string
		fetch      config.WebFetchConfig
		wantTime   time.Duration
		wantBody   int
		wantText   int
		wantTimout bool
	}{
		{
			name:     "the defaults",
			wantTime: tools.DefaultFetchTimeout,
			wantBody: tools.DefaultMaxBody,
			wantText: tools.DefaultMaxText,
		},
		{
			name: "the limits of the configuration",
			fetch: config.WebFetchConfig{
				TimeoutMS:    1500,
				MaxBytes:     4096,
				MaxTextBytes: 2048,
			},
			wantTime: 1500 * time.Millisecond,
			wantBody: 4096,
			wantText: 2048,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Web.Fetch = tc.fetch

			if got := fetchTimeout(cfg); got != tc.wantTime {
				t.Errorf("the timeout is %v, want %v", got, tc.wantTime)
			}
			if got := fetchMaxBytes(cfg); got != tc.wantBody {
				t.Errorf("the limit of the body is %d, want %d", got, tc.wantBody)
			}
			if got := fetchMaxTextBytes(cfg); got != tc.wantText {
				t.Errorf("the limit of the text is %d, want %d", got, tc.wantText)
			}
		})
	}
}

// TestProviderConfigOf checks the configuration of the provider of a model.
//
// A model whose provider is unknown has no configuration: the session that
// asks for it stops on the way.
func TestProviderConfigOf(t *testing.T) {
	cfg := config.Default()

	pc := providerConfigOf(cfg, "minimax/MiniMax-M3.1-Flash")
	if pc.APIType != config.APITypeAnthropic {
		t.Errorf("the api type is %q, want %q", pc.APIType, config.APITypeAnthropic)
	}
	if pc.APIKeyEnv != "MINIMAX_API_KEY" {
		t.Errorf("the variable of the key is %q, want %q", pc.APIKeyEnv, "MINIMAX_API_KEY")
	}

	got := providerConfigOf(cfg, "nosuch/model")
	if got.APIType != "" || got.BaseURL != "" || got.APIKeyEnv != "" {
		t.Errorf("the configuration of an unknown model is %+v, want an empty one", got)
	}
}

// TestBuildSearcher checks the searcher of the harness.
//
// A search without a key is a request that cannot be answered, and the key
// belongs to the user: the session says so instead of pretending to search.
func TestBuildSearcher(t *testing.T) {
	cases := []struct {
		name string
		key  string
		// provider is the search engine of the configuration.
		provider string
		wantTool bool
		wantErr  string
	}{
		{name: "without a key", key: ""},
		{name: "with a key", key: "the-search-key", wantTool: true},
		{name: "the default engine", key: "the-search-key", provider: config.DefaultWebSearchProvider, wantTool: true},
		{name: "an engine that does not exist", key: "the-search-key", provider: "nosuch", wantErr: "unknown provider"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BRAVE_SEARCH_API_KEY", tc.key)

			cfg := config.Default()
			if tc.provider != "" {
				cfg.Web.Search.Provider = tc.provider
			}

			searcher, err := buildSearcher(cfg)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatal("the searcher was built")
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("the error %q does not hold %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("the searcher was not built: %v", err)
			}
			if tc.wantTool && searcher == nil {
				t.Error("the searcher is nil although the key is there")
			}
			if !tc.wantTool && searcher != nil {
				t.Error("the searcher was built although the key is missing")
			}
		})
	}
}

// TestToolPreview checks the preview of a tool call.
//
// The modal of the approval renders it, so the user decides on the change
// and not only on the arguments of the call.
func TestToolPreview(t *testing.T) {
	registry := tools.NewRegistry(tools.NewWriteFile(), tools.NewReadFile())
	preview := toolPreview(registry)

	t.Run("a tool that does not exist", func(t *testing.T) {
		_, err := preview(permission.ToolCall{Name: "nosuch", Args: map[string]any{}})
		if err == nil {
			t.Fatal("the preview was built")
		}
		if !strings.Contains(err.Error(), "unknown tool: nosuch") {
			t.Errorf("the error %q does not name the tool", err)
		}
	})

	t.Run("a tool that changes nothing", func(t *testing.T) {
		_, err := preview(permission.ToolCall{Name: "read_file", Args: map[string]any{"path": "x.txt"}})
		if err == nil {
			t.Fatal("the preview was built")
		}
		if !strings.Contains(err.Error(), "read_file has no preview") {
			t.Errorf("the error %q does not say that the tool has no preview", err)
		}
	})

	t.Run("a tool that writes a file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "notes.txt")
		if err := os.WriteFile(path, []byte("the old text\n"), 0o644); err != nil {
			t.Fatalf("write the file: %v", err)
		}

		out, err := preview(permission.ToolCall{
			Name: "write_file",
			Args: map[string]any{"path": path, "content": "the new text\n"},
		})
		if err != nil {
			t.Fatalf("the preview failed: %v", err)
		}
		if !strings.Contains(out, path) {
			t.Errorf("the preview does not name the file:\n%s", out)
		}
		if !strings.Contains(out, "-the old text") {
			t.Errorf("the preview does not hold the old text:\n%s", out)
		}
		if !strings.Contains(out, "+the new text") {
			t.Errorf("the preview does not hold the new text:\n%s", out)
		}
	})
}

// TestPlanDecided checks what the decision of the user about a plan does to
// the mode of the session.
//
// An approved plan leaves the plan mode, so the writes that follow it are
// allowed. A session in another mode keeps its mode, and the approval of
// one plan is not the approval of the next one.
func TestPlanDecided(t *testing.T) {
	cases := []struct {
		name string
		mode permission.Mode
		// approved is the decision of the user.
		approved bool
		want     permission.Mode
	}{
		{name: "an approved plan leaves the plan mode", mode: permission.ModePlan, approved: true, want: permission.ModeAcceptEdits},
		{name: "a refused plan keeps the plan mode", mode: permission.ModePlan, approved: false, want: permission.ModePlan},
		{name: "an approved plan in another mode keeps the mode", mode: permission.ModeDefault, approved: true, want: permission.ModeDefault},
		{name: "a refused plan in another mode keeps the mode", mode: permission.ModeBypass, approved: false, want: permission.ModeBypass},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTables,
				Mode:    tc.mode,
				WorkDir: t.TempDir(),
			})
			decider := &planDecider{policy: policy}

			decider.PlanDecided(tc.approved)

			if got := policy.Mode(); got != tc.want {
				t.Errorf("the mode is %q, want %q", got, tc.want)
			}
		})
	}
}
