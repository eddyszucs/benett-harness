package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// capturingBlockingProvider reports the last user text of each request and
// then waits for cancellation, so a test can see what the loop was asked
// without letting the run finish.
type capturingBlockingProvider struct {
	seen chan string
}

var _ provider.Provider = (*capturingBlockingProvider)(nil)

// Name implements provider.Provider.
func (p *capturingBlockingProvider) Name() string { return "capturing" }

// Complete implements provider.Provider.
func (p *capturingBlockingProvider) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	text := ""
	if len(req.Messages) > 0 {
		text = req.Messages[len(req.Messages)-1].Text()
	}
	select {
	case p.seen <- text:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// ContextWindow implements provider.Provider.
func (p *capturingBlockingProvider) ContextWindow(string) int { return 1000 }

// capturingRequestProvider reports the whole request the loop sent and then
// waits for cancellation, so a test can inspect what reached the model.
type capturingRequestProvider struct {
	seen chan provider.Request
}

var _ provider.Provider = (*capturingRequestProvider)(nil)

// Name implements provider.Provider.
func (p *capturingRequestProvider) Name() string { return "capturing-request" }

// Complete implements provider.Provider.
func (p *capturingRequestProvider) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	select {
	case p.seen <- req:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// ContextWindow implements provider.Provider.
func (p *capturingRequestProvider) ContextWindow(string) int { return 1000 }

// A factory-generated prompt reaches the loop with the "factory" origin, so
// its @-references stay literal instead of expanding into attachments the
// way a prompt typed by the user does.
func TestFactoryRunKeepsTheFactoryOriginInTheLoop(t *testing.T) {
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("the attachment body"), 0o644); err != nil {
		t.Fatalf("write the attachment file: %v", err)
	}
	engine, err := factories.New(factories.Options{
		SessionID: "tui-factory-origin",
		WorkDir:   workDir,
		GlobalDir: t.TempDir(),
		StateDir:  t.TempDir(),
		Log:       func(string, string) {},
	})
	if err != nil {
		t.Fatalf("factories.New: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	prov := &capturingRequestProvider{seen: make(chan provider.Request, 1)}
	loop := agent.New(agent.Options{
		Provider:  prov,
		WorkDir:   workDir,
		Factories: engine,
	})
	m := newModel(context.Background(), Options{
		Loop:    loop,
		Model:   "capture/model",
		WorkDir: workDir,
	})
	defer m.stop()

	const runPrompt = "please review @notes.txt"
	m.factoryFn = func(string) (string, string, error) {
		return "", runPrompt, nil
	}

	if cmd := sendPrompt(t, m, "/factory review notes"); cmd == nil {
		t.Fatal("sending the factory prompt produced no command")
	}
	var req provider.Request
	select {
	case req = <-prov.seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop never reached the provider with the generated prompt")
	}
	if len(req.Messages) == 0 {
		t.Fatal("the request carries no message")
	}
	content := req.Messages[0].Content
	if len(content) != 1 || content[0].Type != provider.BlockText || content[0].Text != runPrompt {
		t.Errorf("the factory prompt reached the model as %+v, want the literal prompt without attachments", content)
	}

	// End the run and wait for its goroutine to finish before returning:
	// the loop persists factory state while unwinding, and the TempDir
	// cleanups must not race that write.
	m.stop()
	m.tab.runWG.Wait()
}

func TestFactoryCommandShowsTheOutput(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		m := newTestModel(t)
		var got string
		m.factoryFn = func(text string) (string, string, error) {
			got = text
			return "Factories libraries\nproject: /tmp/project\n\nbuiltin:\n  review", "", nil
		}

		if cmd := sendPrompt(t, m, "/factory list"); cmd != nil {
			t.Errorf("a /factory list returned a command, want no run")
		}
		if got != "/factory list" {
			t.Errorf("factoryFn received %q, want the full typed command", got)
		}
		if v := m.input.value(); v != "" {
			t.Errorf("input = %q, want cleared after sending", v)
		}
		if len(m.input.history) != 1 || m.input.history[0] != "/factory list" {
			t.Errorf("history = %v, want /factory list kept", m.input.history)
		}
		view := m.View()
		for _, want := range []string{"Factories libraries", "project: /tmp/project", "builtin:", "review"} {
			if !strings.Contains(view, want) {
				t.Errorf("the output line %q is missing:\n%s", want, view)
			}
		}
	})

	t.Run("no args", func(t *testing.T) {
		m := newTestModel(t)
		var got string
		m.factoryFn = func(text string) (string, string, error) {
			got = text
			return "No factory found.", "", nil
		}

		sendPrompt(t, m, "/factory")
		if got != "/factory" {
			t.Errorf("factoryFn received %q, want /factory", got)
		}
		if view := m.View(); !strings.Contains(view, "No factory found.") {
			t.Errorf("the output is missing:\n%s", view)
		}
	})
}

func TestFactoryCommandFailureIsVisible(t *testing.T) {
	m := newTestModel(t)
	m.factoryFn = func(string) (string, string, error) {
		return "", "", errors.New("the factory store is unreadable")
	}

	sendPrompt(t, m, "/factory list")
	if view := m.View(); !strings.Contains(view, "factory command failed: the factory store is unreadable") {
		t.Errorf("the failure is not in the conversation:\n%s", view)
	}
}

func TestFactoryCommandUnavailable(t *testing.T) {
	m := newTestModel(t)
	sendPrompt(t, m, "/factory list")
	if view := m.View(); !strings.Contains(view, "factory commands are not available in this session") {
		t.Errorf("the unavailable note is missing:\n%s", view)
	}
	if got := m.input.value(); got != "/factory list" {
		t.Errorf("input = %q, want the typed command kept when the command is unavailable", got)
	}
	if len(m.input.history) != 0 {
		t.Errorf("history = %v, want the unavailable command not recorded", m.input.history)
	}
}

func TestFactoryCommandFailureKeepsTheTypedCommand(t *testing.T) {
	m := newTestModel(t)
	m.factoryFn = func(string) (string, string, error) {
		return "", "", errors.New("the factory store is unreadable")
	}

	sendPrompt(t, m, "/factory list")
	if view := m.View(); !strings.Contains(view, "factory command failed: the factory store is unreadable") {
		t.Errorf("the failure is not in the conversation:\n%s", view)
	}
	if got := m.input.value(); got != "/factory list" {
		t.Errorf("input = %q, want the typed command kept on a refusal", got)
	}
	if len(m.input.history) != 0 {
		t.Errorf("history = %v, want the failed command not recorded", m.input.history)
	}
}

func TestFactoryCommandRefusesWhileARequestIsRunning(t *testing.T) {
	m := newTestModel(t)
	called := false
	m.factoryFn = func(string) (string, string, error) {
		called = true
		return "", "", nil
	}
	m.running = true

	sendPrompt(t, m, "/factory list")
	if called {
		t.Fatal("the factory command ran while a request was in flight")
	}
	if view := m.View(); !strings.Contains(view, "finish the current request first") {
		t.Errorf("the running guard note is missing:\n%s", view)
	}
	if got := m.input.value(); got != "/factory list" {
		t.Errorf("input = %q, want the typed command kept while busy", got)
	}
}

func TestFactoryCommandRefusesWhileTheLoopIsBusy(t *testing.T) {
	m := newTestModel(t)
	called := false
	m.factoryFn = func(string) (string, string, error) {
		called = true
		return "", "", nil
	}
	m.loop = busyTestLoop(t)

	sendPrompt(t, m, "/factory list")
	if called {
		t.Fatal("the factory command ran while the loop had a turn in flight")
	}
	if !strings.Contains(m.View(), "finish the current request first") {
		t.Errorf("the busy guard note is missing:\n%s", m.View())
	}
	if got := m.input.value(); got != "/factory list" {
		t.Errorf("input = %q, want the typed command kept while busy", got)
	}
}

func TestFactoryCommandPromptStartsARunShowingTheTypedCommand(t *testing.T) {
	prov := &capturingBlockingProvider{seen: make(chan string, 1)}
	loop := agent.New(agent.Options{Provider: prov})
	m := newModel(context.Background(), Options{
		Loop:    loop,
		Model:   "capture/model",
		WorkDir: "/tmp/project",
	})
	defer m.stop()

	const typed = "/factory myfactory do the thing"
	const generated = "Continue with the myfactory factory for this task."
	called := false
	m.factoryFn = func(text string) (string, string, error) {
		called = true
		if text != typed {
			t.Errorf("factoryFn received %q, want %q", text, typed)
		}
		return "", generated, nil
	}

	if cmd := sendPrompt(t, m, typed); cmd == nil {
		t.Fatal("sending the factory prompt produced no command")
	}
	if !called {
		t.Fatal("factoryFn was not called")
	}
	if !m.running {
		t.Fatal("the run did not start")
	}

	entries := m.conv.entries
	if len(entries) == 0 {
		t.Fatal("the conversation has no entries")
	}
	last := entries[len(entries)-1]
	if last.kind != entryUser || last.text != typed {
		t.Errorf("the user entry is kind %v text %q, want the typed command %q", last.kind, last.text, typed)
	}
	for _, entry := range entries {
		if strings.Contains(entry.text, generated) {
			t.Errorf("the generated prompt was recorded in the conversation: %q", entry.text)
		}
	}

	select {
	case got := <-prov.seen:
		if !strings.Contains(got, generated) {
			t.Errorf("the loop was asked %q, want the generated prompt %q", got, generated)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the loop never reached the provider with the generated prompt")
	}
}

func TestThePromptAndHelpListFactory(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/fac")})

	hint := strings.Join(m.skillHint(120), "\n")
	if !strings.Contains(hint, "/factory") {
		t.Errorf("skillHint = %q, want /factory suggested", hint)
	}

	help := strings.Join(m.helpBox(160), "\n")
	for _, want := range []string{"/factory", "factory playbooks"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not mention %q:\n%s", want, help)
		}
	}
}
