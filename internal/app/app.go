// Package app is the composition root.
//
// It is the only package that knows every other package: it reads the
// configuration, builds the providers, the tools, the permission policy and
// the agent loop, and hands them to the interface that runs them. Nothing
// else wires anything together, and nothing is registered globally.
package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/prompt"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/provider/anthropic"
	"github.com/eddyszucs/benett-harness/internal/provider/openai"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// DefaultShellTimeout is the timeout of the shell tool when the
// configuration does not set one.
const DefaultShellTimeout = 120 * time.Second

// Options configures a run.
type Options struct {
	// Version is the version string shown in the UI.
	Version string

	// Model overrides the configured model.
	Model string

	// WorkDir is the directory the session runs in. Empty means the
	// current directory.
	WorkDir string

	// Print runs one task non-interactively and writes the answer to
	// stdout. Empty means the interactive session.
	Print string

	// PermissionMode overrides the configured permission mode. It is one
	// of default, acceptEdits, plan or bypass.
	PermissionMode string

	// Prompt is the file that replaces the built-in system prompt.
	Prompt string
}

// Run executes a benett session.
func Run(stdout, stderr io.Writer, opts Options) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	session, err := Build(opts)
	if err != nil {
		return err
	}

	if opts.Print != "" {
		return runPrint(ctx, stdout, session, opts.Print)
	}
	return tui.Run(ctx, tui.Options{
		Loop:          session.Loop,
		Model:         session.Model,
		WorkDir:       session.WorkDir,
		Branch:        session.Branch,
		ContextWindow: session.ContextWindow,
		Preview:       toolPreview(session.Tools),
	})
}

// toolPreview renders what a tool call would change.
//
// The tools that change files implement tools.Previewer; the others have
// nothing to show, and the modal falls back to the arguments.
func toolPreview(registry *tools.Registry) func(permission.ToolCall) (string, error) {
	return func(call permission.ToolCall) (string, error) {
		tool, ok := registry.Get(call.Name)
		if !ok {
			return "", fmt.Errorf("unknown tool: %s", call.Name)
		}
		previewer, ok := tool.(tools.Previewer)
		if !ok {
			return "", fmt.Errorf("%s has no preview", call.Name)
		}
		return previewer.Preview(call.Args)
	}
}

// Session holds everything a run needs, already wired.
type Session struct {
	// Loop is the agent loop.
	Loop *agent.Loop

	// Provider reaches the model.
	Provider provider.Provider

	// Tools is the registry the model may call.
	Tools *tools.Registry

	// Permission decides whether a tool call may run.
	Permission permission.Manager

	// SystemPrompt is the prompt sent with every request.
	SystemPrompt string

	// ModelName is the bare model name, without the provider prefix.
	ModelName string

	// ContextWindow is the context window of the model in tokens. It
	// drives the compaction budget.
	ContextWindow int

	// MaxTurns caps the round-trips of one request.
	MaxTurns int

	// Model is the model in use.
	Model string

	// WorkDir is the directory the session runs in.
	WorkDir string

	// Prompt is the file that replaces the built-in system prompt.
	Prompt string

	// Branch is the git branch of the working directory, if any.
	Branch string

	// Config is the effective configuration.
	Config config.Config

	// Paths are the resolved locations.
	Paths config.Paths
}

// Build wires a session from the configuration on disk.
func Build(opts Options) (*Session, error) {
	paths, err := config.ResolvePaths(opts.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("resolve paths: %w", err)
	}

	cfg, err := config.Load(paths)
	if err != nil {
		return nil, err
	}
	if opts.Model != "" {
		cfg.Model = opts.Model
	}
	if opts.PermissionMode != "" {
		cfg.Permissions.Mode = opts.PermissionMode
	}

	mode, err := permission.ParseMode(cfg.Permissions.Mode)
	if err != nil {
		return nil, fmt.Errorf("permission mode %q: %w", cfg.Permissions.Mode, err)
	}

	prov, modelName, err := buildProvider(cfg)
	if err != nil {
		return nil, err
	}

	registry := buildTools(cfg)
	policy, err := buildPolicy(paths, mode)
	if err != nil {
		return nil, err
	}

	instructionFiles, err := prompt.Files(paths.UserDir, paths.WorkDir)
	if err != nil {
		return nil, err
	}

	environment := prompt.Detect(paths.WorkDir)

	templatePath, err := prompt.ResolveTemplate(opts.Prompt, paths.UserPromptFile("system"))
	if err != nil {
		return nil, err
	}

	systemPrompt, err := prompt.System(prompt.Options{
		Environment: environment,
		Files:       instructionFiles,
		Template:    templatePath,
	})
	if err != nil {
		return nil, err
	}

	// The declared window of the configuration wins over the provider's
	// own table: the configuration is what the user declared.
	contextWindow := cfg.ContextWindowFor(cfg.Model)
	if contextWindow <= 0 {
		contextWindow = prov.ContextWindow(modelName)
	}

	// The static part of the prompt is the same from session to session,
	// so it is a cache breakpoint; the environment behind it is not.
	systemBlocks := []provider.SystemBlock{
		{Text: systemPrompt.Static, Cacheable: true},
	}
	if systemPrompt.Dynamic != "" {
		systemBlocks = append(systemBlocks, provider.SystemBlock{Text: systemPrompt.Dynamic})
	}

	loop := agent.New(agent.Options{
		Provider:     prov,
		Tools:        registry,
		Permission:   policy,
		SystemPrompt: systemPrompt.Text(),
		SystemBlocks: systemBlocks,
		Model:        modelName,
		MaxTurns:     cfg.Agent.MaxTurns,
	})

	return &Session{
		Loop:          loop,
		Provider:      prov,
		Tools:         registry,
		Permission:    policy,
		SystemPrompt:  systemPrompt.Text(),
		ModelName:     modelName,
		ContextWindow: contextWindow,
		MaxTurns:      cfg.Agent.MaxTurns,
		Model:         cfg.Model,
		WorkDir:       paths.WorkDir,
		Branch:        environment.Branch,
		Config:        cfg,
		Paths:         paths,
	}, nil
}

// buildProvider creates the provider that serves the configured model.
func buildProvider(cfg config.Config) (provider.Provider, string, error) {
	pc, modelName, err := cfg.ResolveProvider(cfg.Model)
	if err != nil {
		return nil, "", err
	}

	providerName := providerNameOf(cfg.Model)

	apiKey := cfg.APIKey(providerName)
	if apiKey == "" {
		return nil, "", fmt.Errorf(
			"no API key for provider %q: set %s in the environment",
			providerName, keyEnvName(pc, providerName))
	}

	baseURL := pc.BaseURL
	if override := cfg.OverrideBaseURL(providerName); override != "" {
		baseURL = override
	}

	switch pc.APIType {
	case config.APITypeAnthropic:
		return anthropic.New(apiKey, baseURL), modelName, nil
	case config.APITypeOpenAI:
		return openai.New(apiKey, baseURL), modelName, nil
	default:
		return nil, "", fmt.Errorf("provider %q: unknown api_type %q", providerName, pc.APIType)
	}
}

// keyEnvName returns the environment variable the API key is read from.
func keyEnvName(pc config.ProviderConfig, providerName string) string {
	if pc.APIKeyEnv != "" {
		return pc.APIKeyEnv
	}
	return "BENNETT_" + strings.ToUpper(providerName) + "_API_KEY"
}

// providerNameOf returns the provider part of a model string.
func providerNameOf(model string) string {
	if idx := strings.Index(model, "/"); idx >= 0 {
		return model[:idx]
	}
	return model
}

// buildTools registers the built-in tools.
func buildTools(cfg config.Config) *tools.Registry {
	timeout := DefaultShellTimeout
	if cfg.Agent.ShellTimeoutMS > 0 {
		timeout = time.Duration(cfg.Agent.ShellTimeoutMS) * time.Millisecond
	}

	// The background tools read and stop the jobs of this shell tool, so
	// they share its job table.
	shell := tools.NewShell(timeout)

	return tools.NewRegistry(
		tools.NewReadFile(),
		tools.NewReadFiles(),
		tools.NewWriteFile(),
		tools.NewEditFile(),
		tools.NewApplyPatch(),
		tools.NewLs(),
		tools.NewGlob(),
		tools.NewGrep(),
		shell,
		tools.NewShellOutput(shell),
		tools.NewShellStop(shell),
	)
}

// buildPolicy loads the allowlists and returns the permission policy.
//
// The personal project file wins over the committed policy, which wins over
// the global file.
func buildPolicy(paths config.Paths, mode permission.Mode) (*permission.Policy, error) {
	local, err := permission.LoadAllowlist(paths.LocalAllowlistFile())
	if err != nil {
		return nil, err
	}
	project, err := permission.LoadAllowlist(paths.ProjectAllowlistFile())
	if err != nil {
		return nil, err
	}
	global, err := permission.LoadAllowlist(paths.UserAllowlistFile())
	if err != nil {
		return nil, err
	}

	return permission.NewPolicy(permission.PolicyOptions{
		Mode:      mode,
		WorkDir:   paths.WorkDir,
		Lists:     []permission.Allowlist{local, project, global},
		LocalPath: paths.LocalAllowlistFile(),
	}), nil
}

// runPrint runs one task non-interactively and writes the answer to stdout.
func runPrint(ctx context.Context, stdout io.Writer, session *Session, task string) error {
	sink := &printSink{out: stdout}

	loop := agent.New(agent.Options{
		Provider:     session.Provider,
		Tools:        session.Tools,
		Permission:   session.Permission,
		Sink:         sink,
		SystemPrompt: session.SystemPrompt,
		Model:        session.ModelName,
		MaxTurns:     session.MaxTurns,
	})

	resp, err := loop.Run(ctx, task)
	if err != nil {
		return err
	}

	// The sink already streamed the text as it arrived. Only a provider
	// that produced nothing printable needs the final answer here.
	if !sink.wrote && resp.Text() != "" {
		fmt.Fprintln(stdout, resp.Text())
	}
	return nil
}

// printSink writes the assistant text to a writer as it streams.
type printSink struct {
	out io.Writer

	// wrote records that something was written, so the final response
	// is not printed a second time.
	wrote bool
}

// TextDelta implements provider.EventSink.
func (s *printSink) TextDelta(text string) {
	s.wrote = true
	fmt.Fprint(s.out, text)
}

// ToolCallStarted implements provider.EventSink.
func (s *printSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *printSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *printSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *printSink) ToolResult(id, name, output string, isError bool) {
	s.wrote = true
	if isError {
		fmt.Fprintf(s.out, "\n[%s failed] %s\n", name, output)
		return
	}
	fmt.Fprintf(s.out, "\n[%s] %s\n", name, output)
}

// TokenUsage implements provider.EventSink.
func (s *printSink) TokenUsage(provider.Usage) {}
