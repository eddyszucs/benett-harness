package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// featureModel builds a model for the provider, model and effort commands.
func featureModel(t *testing.T, opts Options) *model {
	t.Helper()
	if opts.Loop == nil {
		opts.Loop = agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	}
	if opts.Model == "" {
		opts.Model = "minimax/MiniMax-M3.1-Flash"
	}
	if opts.WorkDir == "" {
		opts.WorkDir = "/tmp/project"
	}
	return newModel(context.Background(), opts)
}

// enterCommand types a command into the prompt and presses enter.
func enterCommand(t *testing.T, m *model, text string) {
	t.Helper()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
}

// key builds a key message for tests.
func pressKey(m *model, msg tea.KeyMsg) {
	m.Update(msg)
}

func sampleModels() []ModelInfo {
	return []ModelInfo{
		{
			Qualified: "minimax/MiniMax-M3.1-Flash", Provider: "minimax", Model: "MiniMax-M3.1-Flash",
			Window: 1_000_000, Configured: true, Source: "config", Current: true,
		},
		{
			Qualified: "anthropic/claude-sonnet-4-5", Provider: "anthropic", Model: "claude-sonnet-4-5",
			Window: 200_000, Configured: true, Source: "config",
		},
		{
			Qualified: "openai/gpt-5", Provider: "openai", Model: "gpt-5",
			Window: 200_000, Configured: false, Source: "catalogue", //nolint:misspell // the source tag contract
		},
	}
}

func TestModelsPickerSwitchesTheModel(t *testing.T) {
	var called []string
	m := featureModel(t, Options{
		ModelList: sampleModels,
		SetModel: func(model string) (string, int, error) {
			called = append(called, model)
			return "minimax/MiniMax-M3.1-Flash", 200_000, nil
		},
		Effort: func() string { return "" },
	})

	enterCommand(t, m, "/models")
	if m.models == nil {
		t.Fatal("/models did not open the picker")
	}
	box := strings.Join(m.modelsBox(120), "\n")
	for _, want := range []string{"minimax/MiniMax-M3.1-Flash", "(current)", "1M", "200k", "not configured"} {
		if !strings.Contains(box, want) {
			t.Errorf("the picker box does not contain %q:\n%s", want, box)
		}
	}

	// The selection starts on the current entry.
	if got := m.models.selected; got != 0 {
		t.Fatalf("selected = %d, want the current model at 0", got)
	}
	pressKey(m, tea.KeyMsg{Type: tea.KeyDown})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})

	if len(called) != 1 || called[0] != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("SetModel calls = %v, want the selected model", called)
	}
	if m.models != nil {
		t.Error("the picker stayed open after a switch")
	}
	if m.model != "anthropic/claude-sonnet-4-5" {
		t.Errorf("tab model = %q, want the new model", m.model)
	}
	if m.contextWindow != 200_000 {
		t.Errorf("context window = %d, want 200000", m.contextWindow)
	}
	view := m.View()
	if !strings.Contains(view, "model switched to anthropic/claude-sonnet-4-5 (context 200k)") {
		t.Errorf("the view does not show the switch:\n%s", view)
	}
}

// Configured rows take the normal text style; the catalog rows of an
// unconfigured provider stay dim.
func TestModelsRowStylesConfiguredAndUnconfigured(t *testing.T) {
	forceColor(t)
	m := featureModel(t, Options{ModelList: sampleModels})
	enterCommand(t, m, "/models")
	if m.models == nil {
		t.Fatal("/models did not open the picker")
	}

	configured := m.modelsRow(1, m.models.entries[1], 160)
	if want := m.theme.text.Render("  anthropic/claude-sonnet-4-5  [config 200k]"); configured != want {
		t.Errorf("configured row = %q, want the normal text style %q", configured, want)
	}
	unconfigured := m.modelsRow(2, m.models.entries[2], 160)
	if want := m.theme.dim.Render("  openai/gpt-5  [catalogue 200k]  not configured"); unconfigured != want { //nolint:misspell // the feature contract names this tag "catalogue"
		t.Errorf("unconfigured row = %q, want the dim style %q", unconfigured, want)
	}
}

func TestModelsPickerSwitchingWhileRunningIsRefused(t *testing.T) {
	called := false
	m := featureModel(t, Options{
		ModelList: sampleModels,
		SetModel: func(model string) (string, int, error) {
			called = true
			return "", 0, nil
		},
	})
	m.running = true

	enterCommand(t, m, "/models")
	if m.models != nil {
		t.Error("the picker opened while a request was running")
	}
	if !strings.Contains(m.View(), "finish the current request first") {
		t.Errorf("the view does not carry the guard note:\n%s", m.View())
	}

	enterCommand(t, m, "/model anthropic/claude-sonnet-4-5")
	enterCommand(t, m, "/effort high")
	if m.effortPicker != nil {
		t.Error("the effort picker opened while a request was running")
	}
	if called {
		t.Error("SetModel ran while a request was running")
	}
}

// A turn of a scheduled loop runs on the loop without raising the running
// flag of the interface: the model and effort commands still refuse to race
// it. The loop guards its setters too, but the handlers must refuse before
// they open a modal or mutate the tab.
func TestModelCommandsRefuseABusyLoop(t *testing.T) {
	called := false
	m := featureModel(t, Options{
		Loop:      busyTestLoop(t),
		ModelList: sampleModels,
		SetModel: func(string) (string, int, error) {
			called = true
			return "", 0, nil
		},
		SetEffort: func(string) (bool, error) {
			called = true
			return true, nil
		},
		Effort: func() string { return "" },
	})
	if m.running || !m.loopBusy() {
		t.Fatalf("running = %v busy = %v, want an idle model over a busy loop", m.running, m.loopBusy())
	}

	for _, command := range []string{"/models", "/model anthropic/claude-sonnet-4-5", "/effort", "/effort high"} {
		t.Run(command, func(t *testing.T) {
			m.input.reset()
			enterCommand(t, m, command)

			if m.models != nil {
				t.Error("the model picker opened while the loop had a turn in flight")
			}
			if m.effortPicker != nil {
				t.Error("the effort picker opened while the loop had a turn in flight")
			}
			if called {
				t.Error("a model or effort setter ran while the loop had a turn in flight")
			}
			if view := m.View(); !strings.Contains(view, "finish the current request first") {
				t.Errorf("the guard note is missing:\n%s", view)
			}
		})
	}
}

func TestModelsPickerBlocksAnUnconfiguredProvider(t *testing.T) {
	called := false
	m := featureModel(t, Options{
		ModelList: sampleModels,
		SetModel: func(model string) (string, int, error) {
			called = true
			return "", 0, nil
		},
	})

	enterCommand(t, m, "/models")
	pressKey(m, tea.KeyMsg{Type: tea.KeyDown})
	pressKey(m, tea.KeyMsg{Type: tea.KeyDown})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})

	if called {
		t.Error("SetModel was called for an unconfigured provider")
	}
	if m.models == nil {
		t.Fatal("the picker closed on a refused switch")
	}
	box := strings.Join(m.modelsBox(140), "\n")
	if !strings.Contains(box, "not configured in this session — run /connect first") {
		t.Errorf("the box does not carry the hint:\n%s", box)
	}
}

func TestModelsPickerEscCloses(t *testing.T) {
	called := false
	m := featureModel(t, Options{
		ModelList: sampleModels,
		SetModel: func(model string) (string, int, error) {
			called = true
			return "", 0, nil
		},
	})
	enterCommand(t, m, "/models")
	pressKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.models != nil {
		t.Error("escape did not close the picker")
	}
	if called {
		t.Error("escape switched the model")
	}
}

func TestModelDirectForms(t *testing.T) {
	t.Run("exact qualified", func(t *testing.T) {
		var called []string
		m := featureModel(t, Options{
			ModelList: sampleModels,
			SetModel: func(model string) (string, int, error) {
				called = append(called, model)
				return "", 200_000, nil
			},
		})
		enterCommand(t, m, "/model anthropic/claude-sonnet-4-5")
		if len(called) != 1 || called[0] != "anthropic/claude-sonnet-4-5" {
			t.Fatalf("SetModel calls = %v", called)
		}
		if !strings.Contains(m.View(), "model switched to anthropic/claude-sonnet-4-5") {
			t.Errorf("the view does not show the switch:\n%s", m.View())
		}
	})

	t.Run("bare unique match", func(t *testing.T) {
		var called []string
		m := featureModel(t, Options{
			ModelList: sampleModels,
			SetModel: func(model string) (string, int, error) {
				called = append(called, model)
				return "", 200_000, nil
			},
		})
		enterCommand(t, m, "/model claude-sonnet-4-5")
		if len(called) != 1 || called[0] != "anthropic/claude-sonnet-4-5" {
			t.Fatalf("SetModel calls = %v, want the qualified match", called)
		}
	})

	t.Run("bare name of /model alone opens the picker", func(t *testing.T) {
		m := featureModel(t, Options{ModelList: sampleModels})
		enterCommand(t, m, "/model")
		if m.models == nil {
			t.Fatal("/model with no argument did not open the picker")
		}
	})

	t.Run("ambiguous bare name", func(t *testing.T) {
		called := false
		list := append(sampleModels(),
			ModelInfo{Qualified: "openrouter/gpt-5", Provider: "openrouter", Model: "gpt-5", Window: 200_000, Configured: true, Source: "config"},
		)
		m := featureModel(t, Options{
			ModelList: func() []ModelInfo { return list },
			SetModel: func(model string) (string, int, error) {
				called = true
				return "", 0, nil
			},
		})
		enterCommand(t, m, "/model gpt-5")
		if called {
			t.Error("an ambiguous name switched the model")
		}
		if !strings.Contains(m.View(), "ambiguous") {
			t.Errorf("the view does not report the ambiguity:\n%s", m.View())
		}
	})

	t.Run("unknown name", func(t *testing.T) {
		m := featureModel(t, Options{ModelList: sampleModels})
		enterCommand(t, m, "/model nosuch")
		if !strings.Contains(m.View(), "unknown model") {
			t.Errorf("the view does not report the unknown model:\n%s", m.View())
		}
	})

	t.Run("unconfigured direct switch is refused with the hint", func(t *testing.T) {
		called := false
		m := featureModel(t, Options{
			ModelList: sampleModels,
			SetModel: func(model string) (string, int, error) {
				called = true
				return "", 0, nil
			},
		})
		enterCommand(t, m, "/model openai/gpt-5")
		if called {
			t.Error("SetModel was called for an unconfigured provider")
		}
		if !strings.Contains(m.View(), "not configured in this session — run /connect first") {
			t.Errorf("the view does not carry the hint:\n%s", m.View())
		}
	})
}

func TestModelsSwitchNotesUnsupportedEffort(t *testing.T) {
	// MiniMax-M3 is a toggle-only model: it has no effort level to send.
	m := featureModel(t, Options{
		ModelList: func() []ModelInfo {
			return []ModelInfo{
				{
					Qualified: "minimax/MiniMax-M3.1-Flash", Provider: "minimax", Model: "MiniMax-M3.1-Flash",
					Window: 1_000_000, Configured: true, Source: "config", Current: true,
				},
				{
					Qualified: "minimax/MiniMax-M3", Provider: "minimax", Model: "MiniMax-M3",
					Window: 1_000_000, Configured: true, Source: "config", ReasoningKind: "toggle",
				},
			}
		},
		SetModel: func(model string) (string, int, error) {
			return "", 1_000_000, nil
		},
		Effort: func() string { return "high" },
	})
	enterCommand(t, m, "/model minimax/MiniMax-M3")
	view := m.View()
	if !strings.Contains(view, "effort high is not supported by MiniMax-M3") {
		t.Errorf("the view does not mention the unsupported effort:\n%s", view)
	}
}

func TestModelsSwitchNotesUnsupportedEffortForProvider(t *testing.T) {
	m := featureModel(t, Options{
		ModelList: sampleModels,
		SetModel: func(model string) (string, int, error) {
			return "", 32_000, nil
		},
		Effort: func() string { return "high" },
	})
	m.noteModelSwitched(ModelInfo{
		Qualified: "ollama/qwen3:8b",
		Provider:  "ollama",
		Model:     "qwen3:8b",
		Window:    32_000,
	}, 32_000)
	view := m.View()
	if !strings.Contains(view, "effort high is not supported by qwen3:8b") {
		t.Errorf("the view does not mention the unsupported effort for ollama:\n%s", view)
	}
}

func TestEffortPickerAndDirectForms(t *testing.T) {
	effort := ""
	var calls []string
	supported := true
	m := featureModel(t, Options{
		ModelList: sampleModels,
		SetEffort: func(level string) (bool, error) {
			calls = append(calls, level)
			if level == "off" {
				effort = ""
			} else {
				effort = level
			}
			return supported, nil
		},
		Effort: func() string { return effort },
	})

	enterCommand(t, m, "/effort")
	if m.effortPicker == nil {
		t.Fatal("/effort did not open the picker")
	}
	box := strings.Join(m.effortBox(100), "\n")
	if !strings.Contains(box, "off (current)") {
		t.Errorf("the picker does not mark the current level:\n%s", box)
	}
	pressKey(m, tea.KeyMsg{Type: tea.KeyDown})
	pressKey(m, tea.KeyMsg{Type: tea.KeyDown})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(calls) != 1 || calls[0] != "medium" {
		t.Fatalf("SetEffort calls = %v, want medium", calls)
	}
	if m.effortPicker != nil {
		t.Error("the picker stayed open after setting the effort")
	}
	if !strings.Contains(m.View(), "effort set to medium (supported by minimax/MiniMax-M3.1-Flash)") {
		t.Errorf("the view does not state the support:\n%s", m.View())
	}
	if line := m.statusLine(160); !strings.Contains(line, "effort:medium") {
		t.Errorf("the status line = %q, want the effort segment", line)
	}

	supported = false
	enterCommand(t, m, "/effort high")
	if len(calls) != 2 || calls[1] != "high" {
		t.Fatalf("SetEffort calls = %v, want high", calls)
	}
	view := m.View()
	if !strings.Contains(view, "not supported by minimax/MiniMax-M3.1-Flash") {
		t.Errorf("the view does not report the unsupported effort:\n%s", view)
	}

	enterCommand(t, m, "/effort turbo")
	if !strings.Contains(m.View(), "usage: /effort [off|none|minimal|low|medium|high|xhigh|max]") {
		t.Errorf("the view does not carry the usage note:\n%s", m.View())
	}

	enterCommand(t, m, "/effort off")
	if got := m.effort(); got != "" {
		t.Errorf("effort after off = %q, want empty", got)
	}
	if line := m.statusLine(160); strings.Contains(line, "effort:") {
		t.Errorf("the status line = %q, want no effort segment when off", line)
	}
}

func sampleProviders() []ProviderInfo {
	return []ProviderInfo{
		{
			Name: "anthropic", Label: "Anthropic", BaseURL: "https://api.anthropic.com",
			APIType: "anthropic", KeyEnv: "BENETT_TEST_PROVIDER_KEY", EnvSet: true,
		},
		{
			Name: "openai", Label: "OpenAI", BaseURL: "https://api.openai.com/v1",
			APIType: "openai", KeyEnv: "BENETT_TEST_MISSING_KEY", EnvSet: false,
		},
		{
			Name: "local", Label: "custom", BaseURL: "http://127.0.0.1:11434/v1",
			APIType: "openai", KeyEnv: "BENETT_TEST_LOCAL_KEY", Configured: true, Custom: true,
		},
	}
}

func TestConnectModalShowsPresenceOnlyAndSavesMasked(t *testing.T) {
	const envSecret = "env-secret-value-never-shown"
	const pastedSecret = "pasted-secret-key-value"
	t.Setenv("BENETT_TEST_PROVIDER_KEY", envSecret)
	t.Setenv("BENETT_TEST_LOCAL_KEY", "")

	var savedProvider, savedKey string
	connectCalls := 0
	m := featureModel(t, Options{
		Providers: sampleProviders,
		Connect: func(providerName, key string) error {
			connectCalls++
			savedProvider = providerName
			savedKey = key
			return nil
		},
	})

	enterCommand(t, m, "/connect")
	if m.connect == nil {
		t.Fatal("/connect did not open the modal")
	}
	box := strings.Join(m.connectBox(140), "\n")
	for _, want := range []string{
		"env BENETT_TEST_PROVIDER_KEY set",
		"env BENETT_TEST_MISSING_KEY missing",
		"local (custom)",
		"configured",
		"not configured",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the connect box does not contain %q:\n%s", want, box)
		}
	}
	if strings.Contains(box, envSecret) || strings.Contains(m.View(), envSecret) {
		t.Error("the connect modal shows the value of an environment variable")
	}

	// Enter on the first provider opens the masked input.
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.connect == nil || !m.connect.entering {
		t.Fatal("enter did not open the key input")
	}
	pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(pastedSecret)})
	box = strings.Join(m.connectBox(140), "\n")
	if !strings.Contains(box, strings.Repeat("•", len([]rune(pastedSecret)))) {
		t.Errorf("the key input is not masked with bullets:\n%s", box)
	}
	if strings.Contains(box, pastedSecret) || strings.Contains(m.View(), pastedSecret) {
		t.Error("the modal shows the pasted key")
	}

	// Backspace edits one rune.
	pressKey(m, tea.KeyMsg{Type: tea.KeyBackspace})
	if got := len(m.connect.key); got != len([]rune(pastedSecret))-1 {
		t.Errorf("key length after backspace = %d, want %d", got, len([]rune(pastedSecret))-1)
	}
	pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(pastedSecret[len(pastedSecret)-1:])})

	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if connectCalls != 1 {
		t.Fatalf("Connect calls = %d, want 1", connectCalls)
	}
	if savedProvider != "anthropic" || savedKey != pastedSecret {
		t.Errorf("Connect(%q, %q), want the pasted key for anthropic", savedProvider, savedKey)
	}
	if m.connect != nil {
		t.Error("the connect modal stayed open after saving")
	}
	view := m.View()
	if !strings.Contains(view, "saved to user config — restart benett to use anthropic") {
		t.Errorf("the view does not show the saved note:\n%s", view)
	}
	if strings.Contains(view, pastedSecret) {
		t.Error("the conversation shows the pasted key")
	}
}

func TestConnectModalEscCancelsAndEmptyKeyIsRefused(t *testing.T) {
	connectCalls := 0
	m := featureModel(t, Options{
		Providers: sampleProviders,
		Connect: func(providerName, key string) error {
			connectCalls++
			return nil
		},
	})
	enterCommand(t, m, "/connect")
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("typed")})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.connect != nil {
		t.Error("escape did not close the connect modal")
	}
	if connectCalls != 0 {
		t.Error("escape saved a key")
	}

	// An empty key is refused without calling the save function.
	enterCommand(t, m, "/connect")
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if connectCalls != 0 {
		t.Error("an empty key reached the save function")
	}
	box := strings.Join(m.connectBox(120), "\n")
	if !strings.Contains(box, "a key is required") {
		t.Errorf("the box does not say the key is required:\n%s", box)
	}
}

func TestConnectModalStaysOnErrorAndRedactsTheKey(t *testing.T) {
	const secret = "pasted-secret-key-value"
	m := featureModel(t, Options{
		Providers: sampleProviders,
		Connect: func(providerName, key string) error {
			return fmt.Errorf("cannot save %s", key)
		},
	})
	enterCommand(t, m, "/connect")
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(secret)})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})

	if m.connect == nil {
		t.Fatal("the modal closed on a failed save")
	}
	box := strings.Join(m.connectBox(160), "\n")
	if !strings.Contains(box, "could not save the key") {
		t.Errorf("the box does not report the failure:\n%s", box)
	}
	if strings.Contains(box, secret) || strings.Contains(m.View(), secret) {
		t.Error("the modal echoed the pasted key in an error")
	}
	if !strings.Contains(box, "[redacted]") {
		t.Errorf("the echoed key was not redacted:\n%s", box)
	}
}

func TestConnectSavesKeylessProviderImmediately(t *testing.T) {
	providers := []ProviderInfo{
		{
			Name: "anthropic", Label: "Anthropic", BaseURL: "https://api.anthropic.com",
			APIType: "anthropic", KeyEnv: "BENETT_TEST_MISSING_KEY",
		},
		{
			Name: "ollama", Label: "Ollama (local)", BaseURL: "http://localhost:11434/v1",
			APIType: "openai", Auth: "none",
		},
	}
	var calls int
	var savedProvider, savedKey string
	m := featureModel(t, Options{
		Providers: func() []ProviderInfo { return providers },
		Connect: func(providerName, key string) error {
			calls++
			savedProvider = providerName
			savedKey = key
			return nil
		},
	})

	enterCommand(t, m, "/connect")
	if m.connect == nil {
		t.Fatal("/connect did not open the modal")
	}
	pressKey(m, tea.KeyMsg{Type: tea.KeyDown})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})

	if calls != 1 {
		t.Fatalf("Connect calls = %d, want 1", calls)
	}
	if savedProvider != "ollama" || savedKey != "" {
		t.Errorf("Connect(%q, %q), want ollama with an empty key", savedProvider, savedKey)
	}
	if m.connect != nil {
		t.Error("the connect modal stayed open after saving a keyless provider")
	}
	view := m.View()
	if !strings.Contains(view, "saved to user config — restart benett to use ollama") {
		t.Errorf("the view does not show the saved note:\n%s", view)
	}
}

func TestProviderInfosComeFromTheSessionCallback(t *testing.T) {
	// The provider catalog belongs to the composition root: the interface
	// reads the list through the Options callback and has no catalog of
	// its own when the callback is absent.
	m := featureModel(t, Options{
		Providers: func() []ProviderInfo {
			return []ProviderInfo{{Name: "ollama", Label: "Ollama", Auth: "none"}}
		},
	})
	found := false
	for _, info := range m.providerInfos() {
		if info.Name == "ollama" {
			found = true
			if info.Auth != "none" {
				t.Errorf("ollama Auth = %q, want none", info.Auth)
			}
		}
	}
	if !found {
		t.Error("providerInfos does not list the provider of the callback")
	}

	if infos := featureModel(t, Options{}).providerInfos(); len(infos) != 0 {
		t.Errorf("providerInfos without a callback = %v, want none", infos)
	}
}

func TestStatusLineShowsEffortOnlyWhenSet(t *testing.T) {
	m := featureModel(t, Options{Effort: func() string { return "" }})
	if line := m.statusLine(120); strings.Contains(line, "effort:") {
		t.Errorf("the status line = %q, want no effort when off", line)
	}

	m = featureModel(t, Options{Effort: func() string { return "high" }})
	line := m.statusLine(120)
	if !strings.Contains(line, "effort:high") {
		t.Errorf("the status line = %q, want effort:high", line)
	}
}

func TestModelsHelpAndHint(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "ok"}})
	m := newModel(context.Background(), Options{
		Loop:  loop,
		Model: "stub/model",
		Skills: []skills.Skill{
			{Name: "models", Description: "a skill with a builtin name"},
			{Name: "review", Description: "Review a diff"},
		},
	})

	for _, prefix := range []string{"/conn", "/mod", "/eff"} {
		m.input.reset()
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(prefix)})
		hint := m.skillHint(240)
		if len(hint) != 1 {
			t.Fatalf("hint for %q has %d lines, want one", prefix, len(hint))
		}
		want := map[string]string{"/conn": "/connect", "/mod": "/model", "/eff": "/effort"}[prefix]
		if !strings.Contains(hint[0], want) {
			t.Errorf("hint for %q = %q, want %q", prefix, hint[0], want)
		}
	}

	m.input.reset()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/mod")})
	hint := m.skillHint(240)
	if got := strings.Count(hint[0], "/models"); got != 1 {
		t.Errorf("hint = %q, want /models once (a skill of the same name is shadowed)", hint[0])
	}

	box := strings.Join(m.helpBox(140), "\n")
	for _, want := range []string{"/connect", "/models", "/model [name]", "/effort [off|none|minimal|low|medium|high|xhigh|max]"} {
		if !strings.Contains(box, want) {
			t.Errorf("the help box does not list %q:\n%s", want, box)
		}
	}
}
