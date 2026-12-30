package agent

// Background agents: the handle manager that spawns a child
// without blocking the parent, steers and waits on it, and lists
// or closes the session's handles; plus the Loop facade over it.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// The states of a background agent handle.
const (
	// agentStateWorking is a child that runs with no question pending.
	agentStateWorking = "working"
	// agentStateNeedsInput is a child waiting for the user to answer an
	// approval prompt.
	agentStateNeedsInput = "needs-input"
	// agentStateDone is a child that returned its result.
	agentStateDone = "done"
	// agentStateFailed is a child that failed or was canceled.
	agentStateFailed = "failed"
)

// maxAgentActivities is how many activity lines a handle keeps. The oldest
// lines are dropped: the dashboard peeks at what the child is doing now,
// and a list that grows without bound is a leak of the session.
const maxAgentActivities = 50

// maxBackgroundAgents is the cap on background agents running at once. It
// mirrors the cap on background shell jobs (32): the table is a convenience,
// not a queue, and a session that starts more than this has forgotten them.
const maxBackgroundAgents = 32

// HandleView is the snapshot of one background agent handle.
type HandleView struct {
	// ID is the handle the model and the user use to reach the agent.
	ID string

	// Agent is the name of the subagent definition.
	Agent string

	// Brief is the first line of the brief.
	Brief string

	// State is one of working, needs-input, done or failed.
	State string

	// StartedAt is when the agent was spawned.
	StartedAt time.Time

	// Activities are the last tool calls of the child, oldest first.
	Activities []string

	// Result is the final result of the child, set when it finished.
	Result string

	// Err is the failure of the child, set when it failed.
	Err string
}

// agentHandle is one background agent of a session.
type agentHandle struct {
	id        string
	agent     string
	brief     string
	startedAt time.Time

	mu               sync.Mutex
	state            string
	result           string
	err              error
	activities       []string
	waitingApprovals int
	child            *Loop
	cancel           context.CancelFunc
	done             chan struct{}
}

// stateLocked returns the state of the handle. The caller holds h.mu.
func (h *agentHandle) stateLocked() string {
	if h.state != "" {
		return h.state
	}
	if h.waitingApprovals > 0 {
		return agentStateNeedsInput
	}
	return agentStateWorking
}

// addActivity records one line of activity, dropping the oldest line when
// the cap is reached.
func (h *agentHandle) addActivity(line string) {
	if line == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.activities) >= maxAgentActivities {
		copy(h.activities, h.activities[1:])
		h.activities = h.activities[:len(h.activities)-1]
	}
	h.activities = append(h.activities, line)
}

// beginApproval records that the child is waiting for an answer.
func (h *agentHandle) beginApproval() {
	h.mu.Lock()
	h.waitingApprovals++
	h.mu.Unlock()
}

// endApproval records that the answer arrived.
func (h *agentHandle) endApproval() {
	h.mu.Lock()
	if h.waitingApprovals > 0 {
		h.waitingApprovals--
	}
	h.mu.Unlock()
}

// complete records the terminal state of the handle and releases the waiters.
func (h *agentHandle) complete(result string, err error) {
	h.mu.Lock()
	if err != nil {
		h.state = agentStateFailed
		h.err = err
	} else {
		h.state = agentStateDone
		h.result = result
	}
	close(h.done)
	h.mu.Unlock()
}

// SetSessionContext installs the context the background agents of the
// session derive from.
//
// A background agent outlives the turn that spawned it, so it cannot derive
// from the tool call: it derives from the session, and CloseAll cancels the
// whole family when the session ends.
func (r *SubagentRunner) SetSessionContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	base, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	if r.sessionCancel != nil {
		r.sessionCancel()
	}
	r.sessionCtx = base
	r.sessionCancel = cancel
	r.mu.Unlock()
}

// baseContext is the context a background agent derives from.
//
// The session context wins; without one, the context of the call is the
// fallback, and without that a background context. A test that builds a
// runner without a session context can still spawn an agent.
func (r *SubagentRunner) baseContext(ctx context.Context) context.Context {
	r.mu.Lock()
	base := r.sessionCtx
	r.mu.Unlock()
	if base != nil {
		return base
	}
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// SpawnBackground starts a subagent in the background and returns the
// handle that names it.
//
// The call validates the agent and builds the child before it returns, so
// a spawn that cannot start is an error and not a handle that fails later.
// The child then runs on its own goroutine: the parent keeps working, and
// the result is collected with Wait. The spend of the child is added to the
// spend of the session when it finishes, and its approval prompts go to the
// approver of the session: the user answers them like the prompts of the
// main thread.
func (r *SubagentRunner) SpawnBackground(ctx context.Context, name, brief string) (string, error) {
	def, ok := r.registry.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown agent %q; the agents of this session are: %s",
			name, strings.Join(r.registry.Names(), ", "))
	}

	if strings.TrimSpace(brief) == "" {
		return "", fmt.Errorf("the agent %q was given no brief", name)
	}

	r.mu.Lock()
	active := r.activeBackgroundLocked()
	r.mu.Unlock()
	if active >= maxBackgroundAgents {
		return "", fmt.Errorf(
			"cannot spawn %s: %d background agents are already running (cap %d)",
			name, active, maxBackgroundAgents)
	}

	model, window, err := r.modelFor(def, "")
	if err != nil {
		return "", err
	}

	if err := r.checkSubagentStart(ctx, def, brief); err != nil {
		return "", err
	}

	runCtx, cancel := context.WithCancel(r.baseContext(ctx))

	h := &agentHandle{
		agent:     def.Name,
		brief:     brief,
		startedAt: time.Now(),
		cancel:    cancel,
		done:      make(chan struct{}),
	}

	sink := &handleSink{
		childSink: childSink{name: def.Name, sink: r.sink(), notice: r.notify},
		handle:    h,
	}
	approver := &handleApprover{handle: h, inner: r.approver()}

	child, finish, err := r.newChild(runCtx, def, model, window, sink, approver)
	if err != nil {
		cancel()
		return "", err
	}
	h.mu.Lock()
	h.child = child
	h.mu.Unlock()

	r.mu.Lock()
	r.seq++
	h.id = fmt.Sprintf("agent-%d", r.seq)
	if r.handles == nil {
		r.handles = map[string]*agentHandle{}
	}
	r.handles[h.id] = h
	r.order = append(r.order, h.id)
	r.mu.Unlock()

	if parent := r.sink(); parent != nil {
		parent.SubagentStarted(def.Name)
	}

	r.bgWg.Add(1)
	go func() {
		defer r.bgWg.Done()
		resp, runErr := child.Run(runCtx, brief)
		result, usage, byModel, finalErr := r.completeChild(def, child, finish, resp, runErr)
		if r.usage != nil {
			r.usage(r.qualifiedModel(model), usage, byModel)
		}
		r.fireSubagentStop(runCtx, def, brief, result, finalErr)
		h.complete(result, finalErr)
		if parent := r.sink(); parent != nil {
			if finalErr != nil {
				parent.SubagentFailed(def.Name, finalErr)
			} else {
				parent.SubagentFinished(def.Name, usage)
			}
		}
	}()

	return h.id, nil
}

// activeBackgroundLocked counts the handles whose background agent has not
// finished. The caller holds r.mu.
func (r *SubagentRunner) activeBackgroundLocked() int {
	active := 0
	for _, h := range r.handles {
		select {
		case <-h.done:
		default:
			active++
		}
	}
	return active
}

// lookupHandle returns the handle named by id.
func (r *SubagentRunner) lookupHandle(handleID string) (*agentHandle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.handles[handleID]
	if !ok {
		return nil, fmt.Errorf("unknown agent handle %q", handleID)
	}
	return h, nil
}

// Steer queues an instruction for a running background agent.
//
// The message reaches the child as a user message before its next model
// call. An unknown or finished handle is an error: a steer to an agent that
// is no longer listening would be silently lost.
func (r *SubagentRunner) Steer(handleID, message string) error {
	h, err := r.lookupHandle(handleID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("the steer message for %s is empty", handleID)
	}

	h.mu.Lock()
	state := h.stateLocked()
	child := h.child
	h.mu.Unlock()

	if state == agentStateDone || state == agentStateFailed {
		return fmt.Errorf("the agent %s is already %s; it cannot be steered", handleID, state)
	}
	if child == nil {
		return fmt.Errorf("the agent %s has no loop to steer", handleID)
	}

	// The child may finish between the state check above and this
	// enqueue: its final drain closes acceptance, and a refused
	// steer must be reported, not silently dropped under a success.
	if !child.EnqueueSteer(message) {
		return fmt.Errorf("the agent %s is already finished; it cannot be steered", handleID)
	}
	h.addActivity("steer: " + limit.FirstLine(message))
	return nil
}

// Wait blocks until a background agent finishes and returns its result.
//
// The wait ends early when ctx is canceled: the child keeps running, and
// the caller learns that the wait was interrupted, not that the child
// failed.
func (r *SubagentRunner) Wait(ctx context.Context, handleID string) (string, error) {
	h, err := r.lookupHandle(handleID)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-h.done:
	case <-ctx.Done():
		return "", fmt.Errorf("waiting for the agent %s: %w", handleID, ctx.Err())
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return "", h.err
	}
	return h.result, nil
}

// Close stops a running background agent or discards a finished one.
//
// A running handle is canceled: its child sees the cancellation and the
// handle becomes failed when the child returns. A finished handle is
// removed from the list, so the dashboard forgets it.
func (r *SubagentRunner) Close(handleID string) error {
	r.mu.Lock()
	h, ok := r.handles[handleID]
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("unknown agent handle %q", handleID)
	}
	h.mu.Lock()
	terminal := h.state == agentStateDone || h.state == agentStateFailed
	h.mu.Unlock()
	if !terminal {
		h.cancel()
		r.mu.Unlock()
		return nil
	}
	delete(r.handles, handleID)
	for i, id := range r.order {
		if id == handleID {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	r.mu.Unlock()
	h.cancel()
	return nil
}

// List returns the background agents of the session, in spawn order.
func (r *SubagentRunner) List() []HandleView {
	r.mu.Lock()
	handles := make([]*agentHandle, 0, len(r.order))
	for _, id := range r.order {
		if h, ok := r.handles[id]; ok {
			handles = append(handles, h)
		}
	}
	r.mu.Unlock()

	views := make([]HandleView, 0, len(handles))
	for _, h := range handles {
		h.mu.Lock()
		view := HandleView{
			ID:         h.id,
			Agent:      h.agent,
			Brief:      limit.FirstLine(h.brief),
			State:      h.stateLocked(),
			StartedAt:  h.startedAt,
			Result:     h.result,
			Activities: append([]string(nil), h.activities...),
		}
		if h.err != nil {
			view.Err = h.err.Error()
			view.Result = ""
		}
		h.mu.Unlock()
		views = append(views, view)
	}
	return views
}

// CloseAll cancels every background agent of the session and the session
// context they derive from.
//
// The session calls it when it closes: an agent that outlived the session
// would keep calling the provider and touching tools that are already
// closed.
func (r *SubagentRunner) CloseAll() {
	r.mu.Lock()
	cancel := r.sessionCancel
	handles := make([]*agentHandle, 0, len(r.handles))
	for _, h := range r.handles {
		handles = append(handles, h)
	}
	r.mu.Unlock()

	for _, h := range handles {
		h.cancel()
	}
	if cancel != nil {
		cancel()
	}
	// The children derive from the canceled context, so they return
	// promptly; waiting here guarantees no child emits a sink event after
	// the session has closed its transcript and its sink.
	r.bgWg.Wait()
}

// handleSink reports what a background agent does to its handle as well as
// to the sink of the session.
type handleSink struct {
	childSink
	handle *agentHandle
}

// ToolCallCompleted implements provider.EventSink.
func (s *handleSink) ToolCallCompleted(id, name string, args map[string]any) {
	s.handle.addActivity(activityOf(name, args))
	s.childSink.ToolCallCompleted(id, name, args)
}

// handleApprover routes the approval prompts of a background child to the
// approver of the session and records that the child is waiting for an
// answer.
type handleApprover struct {
	handle *agentHandle
	inner  permission.Approver
}

// Approve implements permission.Approver.
//
// A session without an approver (a headless run) refuses the call, the same
// way the loop refuses it when the approver is nil.
func (a *handleApprover) Approve(ctx context.Context, call permission.ToolCall) (bool, permission.Scope, error) {
	if a.inner == nil {
		return false, permission.ScopeOnce, nil
	}
	a.handle.beginApproval()
	defer a.handle.endApproval()
	return a.inner.Approve(ctx, call)
}

// SpawnAgent starts a background subagent and returns its handle.
func (l *Loop) SpawnAgent(ctx context.Context, name, brief string) (string, error) {
	if l.runner == nil {
		return "", fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.SpawnBackground(ctx, name, brief)
}

// SteerAgent queues an instruction for a running background agent.
func (l *Loop) SteerAgent(handle, message string) error {
	if l.runner == nil {
		return fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.Steer(handle, message)
}

// WaitAgent waits for a background agent and returns its result.
func (l *Loop) WaitAgent(ctx context.Context, handle string) (string, error) {
	if l.runner == nil {
		return "", fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.Wait(ctx, handle)
}

// CloseAgent cancels a running background agent or discards a finished one.
func (l *Loop) CloseAgent(handle string) error {
	if l.runner == nil {
		return fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.Close(handle)
}

// AgentHandles returns the background agents of the session.
func (l *Loop) AgentHandles() []HandleView {
	if l.runner == nil {
		return nil
	}
	return l.runner.List()
}

// AgentInfos returns the background agents as the agent_list tool and the
// dashboard read them.
func (l *Loop) AgentInfos() []tools.AgentInfo {
	views := l.AgentHandles()
	if len(views) == 0 {
		return nil
	}
	infos := make([]tools.AgentInfo, 0, len(views))
	for _, view := range views {
		infos = append(infos, tools.AgentInfo{
			ID:         view.ID,
			Agent:      view.Agent,
			Brief:      view.Brief,
			State:      view.State,
			Activities: append([]string(nil), view.Activities...),
			Result:     view.Result,
			Err:        view.Err,
		})
	}
	return infos
}

// CloseAgents cancels every background agent of the session.
func (l *Loop) CloseAgents() {
	if l.runner != nil {
		l.runner.CloseAll()
	}
}
