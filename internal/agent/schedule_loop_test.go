package agent

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// newManualScheduler returns a scheduler whose clock the test moves by hand
// and whose driver is its loop.
func newManualScheduler(now *time.Time) *Scheduler {
	return &Scheduler{
		skipped: map[string]bool{},
		now:     func() time.Time { return *now },
	}
}

func TestScheduledRunIsPrefixedAndRecorded(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	prov := &scriptedProvider{responses: []*provider.Response{finalResponse("all green")}}
	rec := &recordingRecorder{}
	sched := newManualScheduler(&now)

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
		Recorder:   rec,
		Scheduler:  sched,
	})

	if _, err := sched.CreateSchedule(tools.ScheduleSpec{
		Kind:     "interval",
		Prompt:   "check the pipeline",
		Interval: 5 * time.Minute,
	}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}

	now = now.Add(5 * time.Minute)
	sched.tick()
	sched.Stop()

	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want 1", len(prov.requests))
	}
	first := prov.requests[0].Messages[0]
	if got := first.Content[0].Text; got != "[scheduled 1] check the pipeline" {
		t.Errorf("the scheduled prompt reached the model as %q, want the prefixed prompt", got)
	}

	recorded := false
	for _, ev := range rec.events {
		if ev.Type != session.EventUserMessage || ev.Message == nil {
			continue
		}
		for _, block := range ev.Message.Blocks {
			if strings.Contains(block, "[scheduled 1] check the pipeline") {
				recorded = true
			}
		}
	}
	if !recorded {
		t.Error("the transcript holds no user_message with the scheduled prompt")
	}

	msgs := loop.Messages()
	if len(msgs) != 2 {
		t.Fatalf("the conversation holds %d messages, want 2", len(msgs))
	}
}

func TestRunRefusesAConcurrentTurn(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
	})

	done := make(chan error, 1)
	go func() {
		_, err := loop.Run(context.Background(), "first")
		done <- err
	}()

	select {
	case <-prov.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the first run did not reach the provider")
	}
	if !loop.Busy() {
		t.Error("Busy reported false while a turn was running")
	}

	_, err := loop.Run(context.Background(), "second")
	if err == nil {
		t.Fatal("a second concurrent Run was accepted")
	}
	if !strings.Contains(err.Error(), "loop busy") {
		t.Errorf("error = %q, want it to say the loop is busy", err)
	}

	close(prov.release)
	if err := <-done; err != nil {
		t.Fatalf("the first run failed: %v", err)
	}
	if loop.Busy() {
		t.Error("Busy still reports a turn after Run returned")
	}

	// The loop is free again: the next turn runs.
	if _, err := loop.Run(context.Background(), "third"); err != nil {
		t.Errorf("Run after the busy turn: %v", err)
	}
}

func TestSchedulerSkipsWhileAUserTurnRuns(t *testing.T) {
	prov := &gatedProvider{started: make(chan struct{}), release: make(chan struct{})}
	sink := &noteSink{}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	sched := newManualScheduler(&now)

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
		Scheduler:  sched,
	})
	loop.SetSink(sink)

	if _, err := sched.CreateSchedule(tools.ScheduleSpec{
		Kind:     "interval",
		Prompt:   "check in",
		Interval: 5 * time.Minute,
	}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := loop.Run(context.Background(), "the user is typing")
		done <- err
	}()
	select {
	case <-prov.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the user turn did not reach the provider")
	}

	now = now.Add(5 * time.Minute)
	sched.tick()
	if got := sink.noticeTexts(); !hasNotice(got, "scheduled 1 skipped: session busy") {
		t.Errorf("notices = %v, want the busy-skip notice", got)
	}
	job, ok := findJob(sched, "1")
	if !ok {
		t.Fatal("the loop was deleted instead of skipped")
	}
	if job.Runs != 0 {
		t.Errorf("runs = %d, want 0: a skipped fire is not a run", job.Runs)
	}

	close(prov.release)
	if err := <-done; err != nil {
		t.Fatalf("the user turn failed: %v", err)
	}

	// The next slot finds the loop free and fires.
	now = now.Add(5 * time.Minute)
	sched.tick()
	sched.Stop()
	if got := len(prov.requests()); got != 2 {
		t.Errorf("the provider was called %d times, want 2 (the user turn and the loop)", got)
	}
}

func TestScheduleToolsCreateFireAndDeleteEndToEnd(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	at := now.Add(time.Hour)

	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "loop_create", map[string]any{
			"kind":   "once",
			"prompt": "check the pipeline",
			"at":     at.Format(time.RFC3339),
		}),
		toolUseResponse("call-2", "loop_list", map[string]any{}),
		finalResponse("scheduled the reminder"),
		finalResponse("the pipeline is green"),
		toolUseResponse("call-3", "loop_create", map[string]any{
			"kind":     "interval",
			"prompt":   "ping",
			"interval": "5m",
		}),
		finalResponse("scheduled the loop"),
		toolUseResponse("call-4", "loop_list", map[string]any{}),
		toolUseResponse("call-5", "loop_delete", map[string]any{"id": "2"}),
		finalResponse("deleted the loop"),
		toolUseResponse("call-6", "loop_create", map[string]any{
			"kind":   "selfpaced",
			"prompt": "wait for CI",
		}),
		finalResponse("scheduled the watcher"),
		toolUseResponse("call-7", "loop_mark_done", map[string]any{"id": "3"}),
		finalResponse("done"),
	}}

	sched := newManualScheduler(&now)
	registry := tools.NewRegistry(
		tools.NewLoopCreate(sched, ValidateCron),
		tools.NewLoopList(sched),
		tools.NewLoopDelete(sched),
		tools.NewLoopMarkDone(sched),
	)
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: allowAll{},
		Scheduler:  sched,
	})
	ctx := context.Background()

	if _, err := loop.Run(ctx, "remind me to check the pipeline in an hour"); err != nil {
		t.Fatalf("create the reminder: %v", err)
	}
	infos := sched.ListSchedules()
	if len(infos) != 1 || infos[0].ID != "1" || infos[0].Kind != "once" {
		t.Fatalf("loops after the first turn = %+v, want the one-shot 1", infos)
	}
	results := toolResultsText(prov)
	for _, want := range []string{
		"created loop 1 (once, next " + at.UTC().Format(time.RFC3339) + ")",
		"1 once next=" + at.UTC().Format(time.RFC3339) + " runs=0/1 check the pipeline",
	} {
		if !strings.Contains(results, want) {
			t.Errorf("the tool results do not hold %q:\n%s", want, results)
		}
	}

	// The one-shot fires at its time with the prefixed prompt and is gone.
	now = at
	sched.tick()
	sched.Stop()
	if len(sched.ListSchedules()) != 0 {
		t.Errorf("the one-shot still exists after firing: %+v", sched.ListSchedules())
	}
	if got := len(prov.requests); got != 4 {
		t.Fatalf("the provider was called %d times, want 4 (two tool turns and the scheduled run)", got)
	}
	calls := prov.requests[3].Messages
	scheduled := calls[len(calls)-1].Content[0].Text
	if scheduled != "[scheduled 1] check the pipeline" {
		t.Errorf("the scheduled prompt = %q, want the prefixed prompt", scheduled)
	}

	// An interval loop is created, listed and deleted.
	if _, err := loop.Run(ctx, "ping me every five minutes"); err != nil {
		t.Fatalf("create the interval loop: %v", err)
	}
	if _, err := loop.Run(ctx, "list the loops, then delete the ping"); err != nil {
		t.Fatalf("list and delete: %v", err)
	}
	if infos := sched.ListSchedules(); len(infos) != 0 {
		t.Errorf("loops after the delete = %+v, want none", infos)
	}
	results = toolResultsText(prov)
	for _, want := range []string{
		"created loop 2 (interval, next ",
		"2 interval next=",
		"runs=0/100 ping",
		"deleted 2",
	} {
		if !strings.Contains(results, want) {
			t.Errorf("the tool results do not hold %q:\n%s", want, results)
		}
	}

	// A self-paced loop is scheduled and marked done by the model.
	if _, err := loop.Run(ctx, "watch CI until it is green"); err != nil {
		t.Fatalf("create the self-paced loop: %v", err)
	}
	if infos := sched.ListSchedules(); len(infos) != 1 || infos[0].Kind != "selfpaced" {
		t.Fatalf("loops after the self-paced create = %+v", infos)
	}
	if _, err := loop.Run(ctx, "CI is green, we are done"); err != nil {
		t.Fatalf("mark the loop done: %v", err)
	}
	if infos := sched.ListSchedules(); len(infos) != 0 {
		t.Errorf("loops after mark done = %+v, want none", infos)
	}
	if !strings.Contains(toolResultsText(prov), "loop 3 marked done") {
		t.Errorf("the tool results do not hold the mark-done answer:\n%s", toolResultsText(prov))
	}
}

func TestScheduledRunInPlanModeCannotWrite(t *testing.T) {
	work := t.TempDir()
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:    permission.ModePlan,
		WorkDir: work,
	})
	writeTool := &fakeTool{name: "write_file"}
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{
			"path":    filepath.Join(work, "out.txt"),
			"content": "hello\n",
		}),
		finalResponse("I could not write the file in plan mode"),
	}}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	sched := newManualScheduler(&now)

	New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(writeTool),
		Permission: policy,
		Scheduler:  sched,
	})
	if _, err := sched.CreateSchedule(tools.ScheduleSpec{
		Kind:     "interval",
		Prompt:   "write the report",
		Interval: time.Minute,
	}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}

	now = now.Add(time.Minute)
	sched.tick()
	sched.Stop()

	if writeTool.ran {
		t.Fatal("the write tool ran inside a scheduled turn of a plan-mode session")
	}
	if len(prov.requests) != 2 {
		t.Fatalf("the provider was called %d times, want 2", len(prov.requests))
	}
	result := lastToolResult(t, prov.requests[1])
	if !result.IsError {
		t.Errorf("the tool result is not an error: %+v", result)
	}
	if !strings.Contains(result.Text, "permission denied") || !strings.Contains(result.Text, "plan mode") {
		t.Errorf("the tool result = %q, want a plan-mode denial", result.Text)
	}
}

func TestChildrenDoNotReceiveTheScheduleTools(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("the answer of the child"),
		textResponse("the answer of the parent"),
	}}
	reg := tools.NewRegistry()
	sched := &Scheduler{skipped: map[string]bool{}}
	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: fixedManager{decision: permission.Allow},
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: Reviews code\ntools: [loop_create, loop_list, loop_delete, loop_mark_done]\n---\n\nYou review code.\n"),
		Scheduler: sched,
	})
	for _, tool := range []tools.Tool{
		tools.NewTask(loop),
		tools.NewLoopCreate(sched, ValidateCron),
		tools.NewLoopList(sched),
		tools.NewLoopDelete(sched),
		tools.NewLoopMarkDone(sched),
	} {
		if err := reg.Register(tool); err != nil {
			t.Fatalf("register %s: %v", tool.Name(), err)
		}
	}

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.requestCount() < 2 {
		t.Fatalf("the provider was called %d times, want at least 2", prov.requestCount())
	}
	child := prov.request(1)
	for _, name := range []string{"loop_create", "loop_list", "loop_delete", "loop_mark_done"} {
		if hasTool(child, name) {
			t.Errorf("the child is offered %q, want the schedule tools filtered out", name)
		}
	}
}

// blockingProvider blocks the first call until the test releases it.
type blockingProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *blockingProvider) Name() string { return "blocking" }

func (p *blockingProvider) Complete(ctx context.Context, _ provider.Request) (*provider.Response, error) {
	p.once.Do(func() { close(p.started) })
	select {
	case <-p.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return finalResponse("done"), nil
}

func (p *blockingProvider) ContextWindow(string) int { return 1000 }

// gatedProvider blocks only its first call and records every request.
type gatedProvider struct {
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	reqs    []provider.Request
	calls   int
}

func (p *gatedProvider) Name() string { return "gated" }

func (p *gatedProvider) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	if call == 1 {
		close(p.started)
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return finalResponse("ok"), nil
}

func (p *gatedProvider) ContextWindow(string) int { return 1000 }

func (p *gatedProvider) requests() []provider.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]provider.Request(nil), p.reqs...)
}

// noteSink is an event sink that keeps the remarks of the session.
type noteSink struct {
	mu      sync.Mutex
	notices []string
}

func (s *noteSink) TextDelta(string)                                 {}
func (s *noteSink) ToolCallStarted(string, string)                   {}
func (s *noteSink) ToolCallDelta(string, string)                     {}
func (s *noteSink) ToolCallCompleted(string, string, map[string]any) {}
func (s *noteSink) ToolResult(string, string, string, bool)          {}
func (s *noteSink) TokenUsage(provider.Usage)                        {}

func (s *noteSink) Notice(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notices = append(s.notices, text)
}

func (s *noteSink) noticeTexts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.notices...)
}

// toolResultsText concatenates the tool results the provider was handed.
func toolResultsText(prov *scriptedProvider) string {
	var b strings.Builder
	for _, req := range prov.requests {
		for _, msg := range req.Messages {
			if msg.Role != provider.RoleTool {
				continue
			}
			for _, content := range msg.Content {
				b.WriteString(content.Text)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}
