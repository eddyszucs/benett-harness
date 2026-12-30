package agent

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

// modelUsageFake answers each request with the usage configured for its
// model. A request with a system prompt is the compaction summary call.
type modelUsageFake struct {
	mu    sync.Mutex
	usage map[string]provider.Usage
}

func newModelUsageFake() *modelUsageFake {
	return &modelUsageFake{usage: map[string]provider.Usage{
		"m1":          {InputTokens: 100, OutputTokens: 10, CacheReadTokens: 20},
		"m2":          {InputTokens: 50, OutputTokens: 5, CacheCreationTokens: 10},
		"child-model": {InputTokens: 40, OutputTokens: 4, CacheReadTokens: 10, CacheCreationTokens: 5},
	}}
}

func (p *modelUsageFake) Name() string { return "fake" }

func (p *modelUsageFake) ContextWindow(string) int { return 1000 }

func (p *modelUsageFake) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	if req.System != "" {
		return &provider.Response{
			Model:      req.Model,
			Content:    []provider.Content{{Type: provider.BlockText, Text: headedSummary("the summary")}},
			StopReason: "end_turn",
			Usage:      provider.Usage{InputTokens: 30, OutputTokens: 3},
		}, nil
	}
	p.mu.Lock()
	usage := p.usage[req.Model]
	p.mu.Unlock()
	return &provider.Response{
		Model:      req.Model,
		Content:    []provider.Content{{Type: provider.BlockText, Text: "answer for " + req.Model}},
		StopReason: "end_turn",
		Usage:      usage,
	}, nil
}

// eventRecorder captures the events a loop records.
type eventRecorder struct {
	mu     sync.Mutex
	events []session.Event
}

func (r *eventRecorder) Record(ev session.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	return nil
}

func TestUsageByModelAttributesAMidSessionSwitch(t *testing.T) {
	fake := newModelUsageFake()
	loop := New(Options{
		Provider:     fake,
		Model:        "m1",
		ProviderName: "fake",
		MaxTurns:     2,
	})

	if _, err := loop.Run(context.Background(), "one"); err != nil {
		t.Fatalf("Run one: %v", err)
	}
	if _, _, err := loop.SetModel("m2"); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if _, err := loop.Run(context.Background(), "two"); err != nil {
		t.Fatalf("Run two: %v", err)
	}

	byModel := loop.UsageByModel()
	if len(byModel) != 2 {
		t.Fatalf("UsageByModel = %+v, want two models", byModel)
	}
	m1 := byModel["fake/m1"]
	if m1.InputTokens != 100 || m1.OutputTokens != 10 || m1.CacheReadTokens != 20 {
		t.Errorf("fake/m1 = %+v, want 100/10 cache read 20", m1)
	}
	if m1.TotalInputTokens() != 120 {
		t.Errorf("fake/m1 total input = %d, want 120", m1.TotalInputTokens())
	}
	m2 := byModel["fake/m2"]
	if m2.InputTokens != 50 || m2.OutputTokens != 5 || m2.CacheCreationTokens != 10 {
		t.Errorf("fake/m2 = %+v, want 50/5 cache creation 10", m2)
	}
	if m2.TotalInputTokens() != 60 {
		t.Errorf("fake/m2 total input = %d, want 60", m2.TotalInputTokens())
	}
}

func TestUsageByModelCountsCompactionAndRecordsTheModel(t *testing.T) {
	fake := newModelUsageFake()
	recorder := &eventRecorder{}
	loop := New(Options{
		Provider:            fake,
		Model:               "m1",
		ProviderName:        "fake",
		ContextWindow:       100,
		CompactionThreshold: 0.5,
		KeepTail:            1,
		MaxTurns:            5,
		Recorder:            recorder,
	})

	if _, err := loop.Run(context.Background(), "one"); err != nil {
		t.Fatalf("Run one: %v", err)
	}
	if _, err := loop.Run(context.Background(), "two"); err != nil {
		t.Fatalf("Run two: %v", err)
	}

	byModel := loop.UsageByModel()
	m1 := byModel["fake/m1"]
	// Two main calls (100 input / 10 output / 20 cache read each) plus
	// the summary call (30 input / 3 output).
	if m1.InputTokens != 230 || m1.OutputTokens != 23 || m1.CacheReadTokens != 40 {
		t.Errorf("fake/m1 = %+v, want input 230 output 23 cache read 40", m1)
	}

	recorder.mu.Lock()
	events := append([]session.Event(nil), recorder.events...)
	recorder.mu.Unlock()

	compactions := 0
	for _, ev := range events {
		switch ev.Type {
		case session.EventAssistantMessage:
			if ev.Message == nil || ev.Message.Usage == nil {
				t.Fatalf("assistant event without usage: %+v", ev)
			}
			if ev.Message.Usage.Model != "fake/m1" {
				t.Errorf("assistant usage model = %q, want fake/m1", ev.Message.Usage.Model)
			}
		case session.EventCompaction:
			compactions++
			if ev.Compaction == nil || ev.Compaction.Usage == nil {
				t.Fatalf("compaction event without usage: %+v", ev)
			}
			if ev.Compaction.Usage.Model != "fake/m1" {
				t.Errorf("compaction usage model = %q, want fake/m1", ev.Compaction.Usage.Model)
			}
		}
	}
	if compactions != 1 {
		t.Errorf("recorded %d compactions, want 1", compactions)
	}
}

func TestUsageByModelAttributesASubagentToTheChildModel(t *testing.T) {
	agentsDir := t.TempDir()
	definition := "---\nname: helper\ndescription: Helps with things\nmodel: child-model\n---\n\nYou help.\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "helper.md"), []byte(definition), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err := subagent.Load(agentsDir, "", nil)
	if err != nil {
		t.Fatalf("subagent.Load: %v", err)
	}

	fake := newModelUsageFake()
	loop := New(Options{
		Provider:      fake,
		Model:         "parent-model",
		ProviderName:  "fake",
		Subagents:     registry,
		ContextWindow: 1000,
		MaxTurns:      2,
	})

	result, err := loop.Spawn(context.Background(), "helper", "do it")
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if result == "" {
		t.Fatal("the subagent returned an empty result")
	}

	byModel := loop.UsageByModel()
	if len(byModel) != 1 {
		t.Fatalf("UsageByModel = %+v, want only the child model", byModel)
	}
	child := byModel["fake/child-model"]
	if child.InputTokens != 40 || child.CacheReadTokens != 10 || child.CacheCreationTokens != 5 ||
		child.OutputTokens != 4 || child.TotalInputTokens() != 55 {
		t.Errorf("fake/child-model = %+v (total input %d), want uncached 40 cache read 10 creation 5 output 4 total input 55",
			child, child.TotalInputTokens())
	}
	if _, ok := byModel["fake/parent-model"]; ok {
		t.Error("the child spend was attributed to the parent model")
	}

	total := loop.Usage()
	if total.InputTokens != 40 || total.CacheReadTokens != 10 || total.CacheCreationTokens != 5 ||
		total.OutputTokens != 4 || total.TotalInputTokens() != 55 {
		t.Errorf("the aggregate usage = %+v (total input %d), want the child split kept in the aggregate",
			total, total.TotalInputTokens())
	}
}

func TestUsageByModelAttributesSideAndReviewerCalls(t *testing.T) {
	fake := newModelUsageFake()
	loop := New(Options{
		Provider:     fake,
		Model:        "m1",
		ProviderName: "fake",
		MaxTurns:     2,
	})

	if _, err := loop.SideQuestion(context.Background(), "what is this?"); err != nil {
		t.Fatalf("SideQuestion: %v", err)
	}

	m1 := loop.UsageByModel()["fake/m1"]
	if m1.TotalInputTokens() != 120 || m1.OutputTokens != 10 {
		t.Errorf("fake/m1 = %+v, want total input 120 output 10", m1)
	}
}

// TestRequestModelTracksASkillModelOverride checks that RequestModel reports
// the model that served the last request (the skill override, for its turn)
// and falls back to the configured model before a request and after a model
// switch.
func TestRequestModelTracksASkillModelOverride(t *testing.T) {
	fake := newModelUsageFake()
	loop := New(Options{
		Provider:     fake,
		Model:        "m1",
		ProviderName: "fake",
		Skills: skillRegistry(t, "other",
			"---\nname: other\ndescription: use the other model\nmodel: m2\n---\n\nUse the other model.\n"),
	})

	if got := loop.RequestModel(); got != "fake/m1" {
		t.Errorf("RequestModel before a request = %q, want the configured model fake/m1", got)
	}
	if _, err := loop.Run(context.Background(), "/other"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := loop.RequestModel(); got != "fake/m2" {
		t.Errorf("RequestModel after the override turn = %q, want the override model fake/m2", got)
	}
	if got := loop.Model(); got != "fake/m1" {
		t.Errorf("Model after the override turn = %q, want the configured model unchanged", got)
	}

	if _, _, err := loop.SetModel("fake/m1"); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if got := loop.RequestModel(); got != "fake/m1" {
		t.Errorf("RequestModel after SetModel = %q, want the configured model fake/m1", got)
	}
}

// TestRestoreSeedsUsageByModel checks that a restored session starts with
// its per-model accounting.
func TestRestoreSeedsUsageByModel(t *testing.T) {
	loop := New(Options{
		Provider:     newModelUsageFake(),
		Model:        "m2",
		ProviderName: "fake",
	})
	loop.Restore(History{
		Usage: provider.Usage{InputTokens: 60, OutputTokens: 5},
		UsageByModel: map[string]provider.Usage{
			"fake/m1": {InputTokens: 40, OutputTokens: 4},
		},
	})

	byModel := loop.UsageByModel()
	if got := byModel["fake/m1"].TotalInputTokens(); got != 40 {
		t.Errorf("restored fake/m1 total input = %d, want 40", got)
	}
	if _, err := loop.Run(context.Background(), "next"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	byModel = loop.UsageByModel()
	if got := byModel["fake/m1"].TotalInputTokens(); got != 40 {
		t.Errorf("fake/m1 after the run = %d, want 40", got)
	}
	if got := byModel["fake/m2"].TotalInputTokens(); got != 60 {
		t.Errorf("fake/m2 after the run = %d, want 60", got)
	}
}
