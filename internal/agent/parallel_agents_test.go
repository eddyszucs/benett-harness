package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// gateProvider blocks its first call until the gate opens or the context is
// canceled, then answers with a fixed text. It is safe for a background
// child goroutine.
type gateProvider struct {
	mu       sync.Mutex
	requests []provider.Request
	started  chan struct{}
	gate     chan struct{}
	reply    string
	usage    provider.Usage
}

func newGateProvider(reply string) *gateProvider {
	return &gateProvider{
		started: make(chan struct{}, 4),
		gate:    make(chan struct{}),
		reply:   reply,
	}
}

func (p *gateProvider) Name() string { return "gate" }

func (p *gateProvider) ContextWindow(string) int { return 1000 }

func (p *gateProvider) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()

	select {
	case p.started <- struct{}{}:
	default:
	}
	select {
	case <-p.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	resp := textResponse(p.reply)
	resp.Usage = p.usage
	return resp, nil
}

// parallelScriptedProvider answers each call from a script in order and records the
// requests. It is safe for a background child goroutine.
type parallelScriptedProvider struct {
	mu        sync.Mutex
	responses []*provider.Response
	index     int
	requests  []provider.Request
}

func (p *parallelScriptedProvider) Name() string { return "scripted" }

func (p *parallelScriptedProvider) ContextWindow(string) int { return 1000 }

func (p *parallelScriptedProvider) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, req)
	if p.index >= len(p.responses) {
		return nil, errors.New("scripted provider: no scripted response left")
	}
	resp := p.responses[p.index]
	p.index++
	return resp, nil
}

func (p *parallelScriptedProvider) request(i int) provider.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests[i]
}

func (p *parallelScriptedProvider) requestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

// gatedTool blocks until release is closed or the call is canceled.
type gatedTool struct {
	name    string
	entered chan struct{}
	release chan struct{}
}

func newGatedTool(name string) *gatedTool {
	return &gatedTool{
		name:    name,
		entered: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
}

func (t *gatedTool) Name() string        { return t.name }
func (t *gatedTool) Description() string { return "a gated fake tool" }
func (t *gatedTool) Schema() map[string]any {
	return map[string]any{"type": "object"}
}

func (t *gatedTool) Run(ctx context.Context, _ map[string]any) (string, error) {
	select {
	case t.entered <- struct{}{}:
	default:
	}
	select {
	case <-t.release:
		return "tool output", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// blockingApprover records that it was asked and waits for the release.
type blockingApprover struct {
	entered chan struct{}
	release chan struct{}
}

func (a *blockingApprover) Approve(ctx context.Context, _ permission.ToolCall) (bool, permission.Scope, error) {
	select {
	case a.entered <- struct{}{}:
	default:
	}
	select {
	case <-a.release:
		return true, permission.ScopeOnce, nil
	case <-ctx.Done():
		return false, permission.ScopeOnce, ctx.Err()
	}
}

// agentLoop builds a loop with background agent tools registered on it.
func agentLoop(t *testing.T, prov provider.Provider, reg *tools.Registry, policy permission.Manager) *Loop {
	t.Helper()

	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: policy,
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n"),
	})
	for _, tool := range []tools.Tool{
		tools.NewAgentSpawn(loop),
		tools.NewAgentSteer(loop),
		tools.NewAgentWait(loop),
		tools.NewAgentClose(loop),
		tools.NewAgentList(loop),
	} {
		if err := reg.Register(tool); err != nil {
			t.Fatalf("register %s: %v", tool.Name(), err)
		}
	}
	return loop
}

// waitForAgentState polls the handles until the named state is visible.
func waitForAgentState(t *testing.T, loop *Loop, handleID, state string) HandleView {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	var last HandleView
	for {
		for _, view := range loop.AgentHandles() {
			if view.ID != handleID {
				continue
			}
			last = view
			if view.State == state {
				return view
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent %s is %q, want %q (last view %+v)", handleID, last.State, state, last)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSpawnBackgroundReturnsWhileTheChildIsBlocked(t *testing.T) {
	prov := newGateProvider("the background answer")
	prov.usage = provider.Usage{InputTokens: 10, OutputTokens: 5}
	loop := agentLoop(t, prov, tools.NewRegistry(), fixedManager{decision: permission.Allow})

	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code\nsecond line")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	if handle != "agent-1" {
		t.Errorf("handle = %q, want %q", handle, "agent-1")
	}

	// The spawn returned while the child is still blocked in the provider.
	select {
	case <-prov.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never reached the provider")
	}

	views := loop.AgentHandles()
	if len(views) != 1 {
		t.Fatalf("the handles = %+v, want one", views)
	}
	view := views[0]
	if view.State != "working" {
		t.Errorf("the state = %q, want working", view.State)
	}
	if view.Brief != "review the code" {
		t.Errorf("the brief = %q, want its first line", view.Brief)
	}
	if view.Agent != "reviewer" {
		t.Errorf("the agent = %q, want reviewer", view.Agent)
	}
	if view.ID != handle {
		t.Errorf("the id = %q, want %q", view.ID, handle)
	}

	// Wait blocks until the child finishes.
	waited := make(chan error, 1)
	var result string
	go func() {
		var waitErr error
		result, waitErr = loop.WaitAgent(context.Background(), handle)
		waited <- waitErr
	}()

	select {
	case err := <-waited:
		t.Fatalf("Wait returned before the child finished (err = %v)", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(prov.gate)

	select {
	case err := <-waited:
		if err != nil {
			t.Fatalf("WaitAgent: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not return after the child finished")
	}
	if result != "the background answer" {
		t.Errorf("the result = %q, want the background answer", result)
	}

	view = waitForAgentState(t, loop, handle, "done")
	if view.Result != "the background answer" {
		t.Errorf("the result in the list = %q, want the background answer", view.Result)
	}

	// The spend of the child is counted once.
	usage := loop.Usage()
	if usage.InputTokens != 10 || usage.OutputTokens != 5 {
		t.Errorf("the usage = %+v, want 10 in and 5 out", usage)
	}
}

func TestBackgroundAgentSteerReachesTheNextTurn(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{
		toolResponse("call-1", "hold"),
		textResponse("done after the steer"),
	}}
	tool := newGatedTool("hold")
	reg := tools.NewRegistry(tool)
	loop := agentLoop(t, prov, reg, fixedManager{decision: permission.Allow})

	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}

	select {
	case <-tool.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never called the tool")
	}

	if err := loop.SteerAgent(handle, "also check the migration"); err != nil {
		t.Fatalf("SteerAgent: %v", err)
	}

	// The first request was sent before the steer arrived.
	first := prov.request(0)
	if strings.Contains(first.Messages[len(first.Messages)-1].Text(), "also check the migration") {
		t.Error("the first request already contains the steer, want it in the next turn")
	}

	close(tool.release)

	result, err := loop.WaitAgent(context.Background(), handle)
	if err != nil {
		t.Fatalf("WaitAgent: %v", err)
	}
	if result != "done after the steer" {
		t.Errorf("the result = %q, want done after the steer", result)
	}

	if prov.requestCount() < 2 {
		t.Fatalf("the provider was called %d times, want at least 2", prov.requestCount())
	}
	second := prov.request(1)
	found := false
	for _, message := range second.Messages {
		if message.Role == provider.RoleUser && strings.Contains(message.Text(), "also check the migration") {
			found = true
		}
	}
	if !found {
		t.Errorf("the second request does not carry the steer: %+v", second.Messages)
	}

	view := waitForAgentState(t, loop, handle, "done")
	hasSteerActivity := false
	for _, activity := range view.Activities {
		if strings.Contains(activity, "steer: also check the migration") {
			hasSteerActivity = true
		}
	}
	if !hasSteerActivity {
		t.Errorf("the activities = %v, want the steer recorded", view.Activities)
	}
}

func TestBackgroundAgentActivitiesAreRecordedWithACap(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{
		toolResponse("call-1", "hold"),
		textResponse("done"),
	}}
	tool := newGatedTool("hold")
	reg := tools.NewRegistry(tool)
	loop := agentLoop(t, prov, reg, fixedManager{decision: permission.Allow})

	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	select {
	case <-tool.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never called the tool")
	}

	// The tool call of the child is recorded as an activity.
	view := waitForAgentState(t, loop, handle, "working")
	if len(view.Activities) == 0 || view.Activities[len(view.Activities)-1] != "hold a.go" {
		t.Errorf("the activities = %v, want the tool call recorded", view.Activities)
	}

	// The list keeps a bounded number of activity lines: the oldest go.
	h, err := loop.runner.lookupHandle(handle)
	if err != nil {
		t.Fatalf("lookupHandle: %v", err)
	}
	for i := 0; i < maxAgentActivities+10; i++ {
		h.addActivity(fmt.Sprintf("activity-%02d", i))
	}

	close(tool.release)
	if _, err := loop.WaitAgent(context.Background(), handle); err != nil {
		t.Fatalf("WaitAgent: %v", err)
	}

	view = waitForAgentState(t, loop, handle, "done")
	if len(view.Activities) != maxAgentActivities {
		t.Errorf("the activities = %d lines, want %d", len(view.Activities), maxAgentActivities)
	}
	if got := view.Activities[len(view.Activities)-1]; got != "activity-59" {
		t.Errorf("the last activity = %q, want activity-59", got)
	}
	for _, activity := range view.Activities {
		if activity == "hold a.go" || activity == "activity-00" {
			t.Errorf("the activity %q survived the cap, want the oldest dropped", activity)
		}
	}
}

func TestBackgroundAgentReportsNeedsInputWhileApprovalIsPending(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{
		toolResponse("call-1", "guarded"),
		textResponse("done"),
	}}
	reg := tools.NewRegistry(&fakeTool{name: "guarded"})
	loop := agentLoop(t, prov, reg, fixedManager{decision: permission.Prompt})
	approver := &blockingApprover{entered: make(chan struct{}, 4), release: make(chan struct{})}
	loop.SetApprover(approver)

	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}

	select {
	case <-approver.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never asked the approver")
	}

	waitForAgentState(t, loop, handle, "needs-input")

	close(approver.release)

	if _, err := loop.WaitAgent(context.Background(), handle); err != nil {
		t.Fatalf("WaitAgent: %v", err)
	}
	waitForAgentState(t, loop, handle, "done")
}

func TestBackgroundAgentSteerOfUnknownOrFinishedHandleFails(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{textResponse("done")}}
	loop := agentLoop(t, prov, tools.NewRegistry(), fixedManager{decision: permission.Allow})

	if err := loop.SteerAgent("agent-99", "go on"); err == nil {
		t.Fatal("SteerAgent accepted an unknown handle")
	}

	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	if _, err := loop.WaitAgent(context.Background(), handle); err != nil {
		t.Fatalf("WaitAgent: %v", err)
	}

	if err := loop.SteerAgent(handle, "go on"); err == nil {
		t.Fatal("SteerAgent accepted a finished handle")
	} else if !strings.Contains(err.Error(), "done") {
		t.Errorf("the error = %q, want it to name the state", err)
	}

	if _, err := loop.WaitAgent(context.Background(), "agent-99"); err == nil {
		t.Fatal("WaitAgent accepted an unknown handle")
	}
	if err := loop.CloseAgent("agent-99"); err == nil {
		t.Fatal("CloseAgent accepted an unknown handle")
	}
}

func TestBackgroundAgentCloseCancelsAndDiscards(t *testing.T) {
	prov := newGateProvider("never")
	loop := agentLoop(t, prov, tools.NewRegistry(), fixedManager{decision: permission.Allow})

	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	select {
	case <-prov.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never reached the provider")
	}

	// Closing a running handle cancels its child.
	if err := loop.CloseAgent(handle); err != nil {
		t.Fatalf("CloseAgent: %v", err)
	}

	_, err = loop.WaitAgent(context.Background(), handle)
	if err == nil {
		t.Fatal("WaitAgent returned no error for a canceled agent")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error = %v, want it to wrap context.Canceled", err)
	}
	waitForAgentState(t, loop, handle, "failed")

	// Closing a finished handle discards it.
	if err := loop.CloseAgent(handle); err != nil {
		t.Fatalf("second CloseAgent: %v", err)
	}
	if views := loop.AgentHandles(); len(views) != 0 {
		t.Errorf("the handles = %+v, want none after close", views)
	}
}

func TestCloseAgentsCancelsEveryChild(t *testing.T) {
	prov := newGateProvider("never")
	loop := agentLoop(t, prov, tools.NewRegistry(), fixedManager{decision: permission.Allow})

	first, err := loop.SpawnAgent(context.Background(), "reviewer", "first")
	if err != nil {
		t.Fatalf("SpawnAgent first: %v", err)
	}
	second, err := loop.SpawnAgent(context.Background(), "reviewer", "second")
	if err != nil {
		t.Fatalf("SpawnAgent second: %v", err)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-prov.started:
		case <-time.After(2 * time.Second):
			t.Fatal("a child never reached the provider")
		}
	}

	loop.CloseAgents()

	for _, handle := range []string{first, second} {
		_, err := loop.WaitAgent(context.Background(), handle)
		if err == nil {
			t.Errorf("WaitAgent(%s) returned no error after CloseAgents", handle)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("WaitAgent(%s) = %v, want context.Canceled", handle, err)
		}
	}
}

// delayedCancelProvider blocks until its context is canceled and then waits
// briefly before returning, so a canceled child is still finishing after
// the cancel call returns.
type delayedCancelProvider struct {
	started chan struct{}
	once    sync.Once
}

func (p *delayedCancelProvider) Name() string { return "delayed-cancel" }

func (p *delayedCancelProvider) ContextWindow(string) int { return 1000 }

func (p *delayedCancelProvider) Complete(ctx context.Context, _ provider.Request) (*provider.Response, error) {
	p.once.Do(func() { close(p.started) })
	<-ctx.Done()
	time.Sleep(25 * time.Millisecond)
	return nil, ctx.Err()
}

func TestBackgroundAgentCapIsEnforced(t *testing.T) {
	prov := newGateProvider("never")
	loop := agentLoop(t, prov, tools.NewRegistry(), fixedManager{decision: permission.Allow})
	defer loop.CloseAgents()

	for i := 0; i < maxBackgroundAgents; i++ {
		if _, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code"); err != nil {
			t.Fatalf("SpawnAgent %d: %v", i+1, err)
		}
	}
	_, err := loop.SpawnAgent(context.Background(), "reviewer", "one too many")
	if err == nil {
		t.Fatal("SpawnAgent accepted an agent over the background cap")
	}
	if !strings.Contains(err.Error(), "background agents") || !strings.Contains(err.Error(), "32") {
		t.Errorf("error = %q, want it to name the background agent cap", err)
	}
}

func TestCloseAgentsWaitsForBackgroundChildrenToStop(t *testing.T) {
	prov := &delayedCancelProvider{started: make(chan struct{})}
	loop := agentLoop(t, prov, tools.NewRegistry(), fixedManager{decision: permission.Allow})
	sink := &recordingSubagentSink{}
	loop.SetSink(sink)

	if _, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code"); err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	select {
	case <-prov.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never reached the provider")
	}

	loop.CloseAgents()

	// CloseAll waits for the goroutine, so the failure event has already
	// reached the sink by the time it returns.
	if len(sink.failed) != 1 {
		t.Errorf("the sink recorded %d failures after CloseAgents, want 1: CloseAll returned before the child finished", len(sink.failed))
	}
}

func TestSessionContextCancelsBackgroundAgents(t *testing.T) {
	prov := newGateProvider("never")
	loop := agentLoop(t, prov, tools.NewRegistry(), fixedManager{decision: permission.Allow})

	sessionCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop.StartSession(sessionCtx)

	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "review the code")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	select {
	case <-prov.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never reached the provider")
	}

	cancel()

	_, err = loop.WaitAgent(context.Background(), handle)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("WaitAgent = %v, want context.Canceled after the session context ended", err)
	}
}

func TestBackgroundSpawnValidatesTheAgentAndBrief(t *testing.T) {
	loop := agentLoop(t, &parallelScriptedProvider{}, tools.NewRegistry(), fixedManager{decision: permission.Allow})

	if _, err := loop.SpawnAgent(context.Background(), "scout", "find it"); err == nil {
		t.Fatal("SpawnAgent accepted an unknown agent")
	} else if !strings.Contains(err.Error(), "reviewer") {
		t.Errorf("the error = %q, want it to list the agents of the session", err)
	}
	if _, err := loop.SpawnAgent(context.Background(), "reviewer", "  "); err == nil {
		t.Fatal("SpawnAgent accepted an empty brief")
	}
}

func TestBackgroundChildrenDoNotReceiveTheAgentTools(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("the answer of the child"),
		textResponse("the answer of the parent"),
	}}
	reg := tools.NewRegistry()
	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: fixedManager{decision: permission.Allow},
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: Reviews code\ntools: [agent_spawn, agent_wait, agent_list]\n---\n\nYou review code.\n"),
	})
	for _, tool := range []tools.Tool{
		tools.NewTask(loop),
		tools.NewAgentSpawn(loop),
		tools.NewAgentSteer(loop),
		tools.NewAgentWait(loop),
		tools.NewAgentClose(loop),
		tools.NewAgentList(loop),
	} {
		if err := reg.Register(tool); err != nil {
			t.Fatalf("register %s: %v", tool.Name(), err)
		}
	}

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) < 2 {
		t.Fatalf("the provider was called %d times, want at least 2", len(prov.requests))
	}
	child := prov.requests[1]
	for _, name := range []string{"agent_spawn", "agent_steer", "agent_wait", "agent_close", "agent_list"} {
		if hasTool(child, name) {
			t.Errorf("the child is offered %q, want the background agent tools filtered out", name)
		}
	}
	if !strings.Contains(systemText(child), "You review code.") {
		t.Errorf("the child system prompt = %q, want the definition", systemText(child))
	}
}

func TestLoopSteerIsDeliveredOnlyAfterTheFirstTurn(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
		Permission: fixedManager{decision: permission.Allow},
	})

	loop.EnqueueSteer("steer before the first turn")

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.requestCount() != 2 {
		t.Fatalf("the provider was called %d times, want 2", prov.requestCount())
	}

	first := prov.request(0)
	if containsUserText(first, "steer before the first turn") {
		t.Error("the first request carries the steer, want it drained only after the turn")
	}
	second := prov.request(1)
	if !containsUserText(second, "steer before the first turn") {
		t.Error("the second request does not carry the steer")
	}

	// The steer is a user message of the conversation.
	found := false
	for _, message := range loop.Messages() {
		if message.Role == provider.RoleUser && message.Text() == "steer before the first turn" {
			found = true
		}
	}
	if !found {
		t.Errorf("the conversation = %+v, want the steer as a user message", loop.Messages())
	}
}

// TestLoopSteerSurvivesARunWithoutToolCalls checks the leftover
// drain: a steer queued for a run whose model answers at once (no
// tool round ever drains it) is delivered into the conversation as
// the run ends, so the next run's first call carries it instead of
// the queue stranding it unseen.
func TestLoopSteerSurvivesARunWithoutToolCalls(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("first answer"),
		textResponse("second answer"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
		Permission: fixedManager{decision: permission.Allow},
	})

	loop.EnqueueSteer("steer for later")
	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if containsUserText(prov.requests[0], "steer for later") {
		t.Fatal("the first request carries the steer, want it delivered only after the turn")
	}
	found := false
	for _, message := range loop.Messages() {
		if message.Role == provider.RoleUser && message.Text() == "steer for later" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the conversation = %+v, want the steer delivered at run end", loop.Messages())
	}

	if _, err := loop.Run(context.Background(), "again"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if !containsUserText(prov.requests[1], "steer for later") {
		t.Error("the second request does not carry the delivered steer")
	}
}

// steerProbeProvider enqueues a steer from inside its first
// Complete call and records whether the queue accepted it.
type steerProbeProvider struct {
	loop     *Loop
	accepted bool
	calls    int
}

func (p *steerProbeProvider) Name() string { return "steer-probe" }

func (p *steerProbeProvider) ContextWindow(string) int { return 100000 }

func (p *steerProbeProvider) Complete(_ context.Context, _ provider.Request) (*provider.Response, error) {
	p.calls++
	if p.calls == 1 {
		p.accepted = p.loop.EnqueueSteer("mid-run steer")
	}
	return textResponse("done"), nil
}

// TestLoopSteerAcceptanceClosesAtRunEnd pins the atomicity: a steer
// offered mid-run is accepted and delivered, one offered after the
// run's final drain is refused, and the next run accepts again.
func TestLoopSteerAcceptanceClosesAtRunEnd(t *testing.T) {
	prov := &steerProbeProvider{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
	})
	prov.loop = loop

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !prov.accepted {
		t.Error("the mid-run steer was not accepted")
	}
	found := false
	for _, message := range loop.Messages() {
		if message.Role == provider.RoleUser && message.Text() == "mid-run steer" {
			found = true
		}
	}
	if !found {
		t.Errorf("the conversation = %+v, want the mid-run steer delivered at run end", loop.Messages())
	}
	if loop.EnqueueSteer("too late") {
		t.Error("a steer offered after the run ended was accepted")
	}

	prov.calls = 0
	prov.accepted = false
	if _, err := loop.Run(context.Background(), "again"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if !prov.accepted {
		t.Error("the second run did not accept a mid-run steer again")
	}
}

// TestLoopSteerGateClosesOnEarlyRunReturn checks the gate on the
// paths that never reach the turn loop: a run that fails in
// preparePrompt (here: no provider) still closes acceptance on the
// way out, and a steer accepted before that run is delivered into
// the conversation rather than stranded in the queue.
func TestLoopSteerGateClosesOnEarlyRunReturn(t *testing.T) {
	loop := New(Options{
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
	})
	if !loop.EnqueueSteer("queued before the failed run") {
		t.Fatal("the pre-run steer was not accepted on a fresh loop")
	}
	if _, err := loop.Run(context.Background(), "do it"); err == nil {
		t.Fatal("Run without a provider succeeded, want the prepare error")
	}
	if loop.EnqueueSteer("too late") {
		t.Error("a steer offered after the failed run was accepted")
	}
	found := false
	for _, message := range loop.Messages() {
		if message.Role == provider.RoleUser && message.Text() == "queued before the failed run" {
			found = true
		}
	}
	if !found {
		t.Errorf("the conversation = %+v, want the accepted steer delivered on the early return", loop.Messages())
	}
}

func TestLoopSteerQueueIsBounded(t *testing.T) {
	prov := &parallelScriptedProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
		Permission: fixedManager{decision: permission.Allow},
	})

	loop.EnqueueSteer("   ")
	loop.EnqueueSteer("")
	for i := 0; i <= maxSteerQueue; i++ {
		loop.EnqueueSteer(padSteer(i))
	}

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	second := prov.request(1)

	var steers []string
	for _, message := range second.Messages {
		if message.Role == provider.RoleUser && strings.HasPrefix(message.Text(), "steer-") {
			steers = append(steers, message.Text())
		}
	}
	if len(steers) != maxSteerQueue {
		t.Fatalf("the delivered steers = %d, want %d", len(steers), maxSteerQueue)
	}
	if steers[0] != padSteer(1) {
		t.Errorf("the first delivered steer = %q, want the oldest kept (%q)", steers[0], padSteer(1))
	}
	if steers[len(steers)-1] != padSteer(maxSteerQueue) {
		t.Errorf("the last delivered steer = %q, want %q", steers[len(steers)-1], padSteer(maxSteerQueue))
	}
}

func padSteer(i int) string {
	if i < 10 {
		return "steer-0" + string(rune('0'+i))
	}
	return "steer-" + string(rune('0'+i/10)) + string(rune('0'+i%10))
}

func containsUserText(req provider.Request, text string) bool {
	for _, message := range req.Messages {
		if message.Role == provider.RoleUser && strings.Contains(message.Text(), text) {
			return true
		}
	}
	return false
}
