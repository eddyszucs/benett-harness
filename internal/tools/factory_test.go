package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/factories"
)

// stubFactoryEngine is a factory engine whose run can be switched on and
// off.
type stubFactoryEngine struct {
	active bool
}

func (s *stubFactoryEngine) HasActive() bool { return s.active }
func (s *stubFactoryEngine) Step(string, int, factories.StepStatus, string) (string, error) {
	if !s.active {
		return "", errors.New("no factory is active in this session")
	}
	return "recorded", nil
}
func (s *stubFactoryEngine) Show(string) (string, error)  { return "playbook", nil }
func (s *stubFactoryEngine) Brief(string) (string, error) { return "brief", nil }

func TestTheFactoryToolsAreOfferedOnlyWithAnActiveRun(t *testing.T) {
	engine := &stubFactoryEngine{}
	step := NewFactoryStep(engine)
	show := NewFactoryShow(engine)
	brief := NewFactoryBrief(engine)

	for name, tool := range map[string]Tool{"factory_step": step, "factory_show": show, "factory_brief": brief} {
		if Offered(tool) {
			t.Errorf("%s is offered with no active factory", name)
		}
	}

	engine.active = true
	for name, tool := range map[string]Tool{"factory_step": step, "factory_show": show, "factory_brief": brief} {
		if !Offered(tool) {
			t.Errorf("%s is not offered with an active factory", name)
		}
	}
}

func TestTheFactoryToolsWithoutAnActiveRunRefuse(t *testing.T) {
	registry := NewRegistry(NewFactoryStep(&stubFactoryEngine{}))
	tool, _ := registry.Get("factory_step")
	if _, err := tool.Run(context.Background(), map[string]any{"step": 1, "status": "done"}); err == nil {
		t.Fatal("the tool ran without an active factory")
	}
}

func TestTheFactoryStepValidatesItsArguments(t *testing.T) {
	engine := &stubFactoryEngine{active: true}
	tool := NewFactoryStep(engine)

	if _, err := tool.Run(context.Background(), map[string]any{"status": "done"}); err == nil {
		t.Error("a missing step was accepted")
	}
	if _, err := tool.Run(context.Background(), map[string]any{"step": 1}); err == nil {
		t.Error("a missing status was accepted")
	}
}
