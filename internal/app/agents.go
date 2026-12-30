// The background agents of a session as the interface shows them.
//
// The dashboard of /agents reads the handles of the runner through the loop
// and converts them to the view type of the interface: the interface may
// not import the agent package's runner, only the loop it was handed.

package app

import (
	"context"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// agentViews converts the background agents of a session for the dashboard.
func agentViews(handles []agent.HandleView) []tui.AgentView {
	views := make([]tui.AgentView, 0, len(handles))
	for _, h := range handles {
		views = append(views, tui.AgentView{
			ID:         h.ID,
			Agent:      h.Agent,
			Brief:      h.Brief,
			State:      h.State,
			Activities: append([]string(nil), h.Activities...),
			Result:     h.Result,
			Err:        h.Err,
		})
	}
	return views
}

// Steer queues a prompt the user typed while a run is in flight for
// the loop's next model call, instead of the interface refusing it.
// The loop decides acceptance atomically with its final drain
// (EnqueueSteer reports it): a prompt offered after that drain —
// the interface's running flag lags the loop's, since the finished
// event is delivered asynchronously — is refused here rather than
// displayed as a message the transcript may never carry.
func (s *Session) Steer(text string) bool {
	if s.Loop == nil {
		return false
	}
	return s.Loop.EnqueueSteer(text)
}

// sessionAgentWiring returns the functions that let the interface of a
// session open the agent dashboard, steer and close its agents, and spawn
// one from the /agent command.
func sessionAgentWiring(loop *agent.Loop, ctx context.Context) (
	agents func() []tui.AgentView,
	steer func(handle, message string) error,
	closeAgent func(handle string) error,
	spawnAgent func(agentName, brief string) (string, error),
) {
	agents = func() []tui.AgentView {
		if loop == nil {
			return nil
		}
		return agentViews(loop.AgentHandles())
	}
	steer = func(handle, message string) error {
		if loop == nil {
			return nil
		}
		return loop.SteerAgent(handle, message)
	}
	closeAgent = func(handle string) error {
		if loop == nil {
			return nil
		}
		return loop.CloseAgent(handle)
	}
	spawnAgent = func(agentName, brief string) (string, error) {
		if loop == nil {
			return "", nil
		}
		return loop.SpawnAgent(ctx, agentName, brief)
	}
	return agents, steer, closeAgent, spawnAgent
}
