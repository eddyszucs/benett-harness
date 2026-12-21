// The scheduled loops of a session as the interface shows and manages them.
//
// The /loops modal reads the jobs of the scheduler and /loop schedules or
// cancels one. The interface may not import the scheduler's job type, only
// the loop it was handed, so the views are converted here.

package app

import (
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// loopViews converts the scheduled loops of a session for the modal.
func loopViews(infos []tools.ScheduleInfo) []tui.LoopView {
	views := make([]tui.LoopView, 0, len(infos))
	for _, info := range infos {
		views = append(views, tui.LoopView{
			ID:        info.ID,
			Kind:      info.Kind,
			Prompt:    info.Prompt,
			Next:      info.Next,
			Runs:      info.Runs,
			MaxRuns:   info.MaxRuns,
			ExpiresAt: info.ExpiresAt,
		})
	}
	return views
}

// sessionLoopWiring returns the functions that let the interface list,
// schedule and cancel the loops of a session.
func sessionLoopWiring(scheduler *agent.Scheduler) (
	list func() []tui.LoopView,
	create func(spec tui.LoopSpec) (string, error),
	remove func(id string) error,
) {
	list = func() []tui.LoopView {
		if scheduler == nil {
			return nil
		}
		return loopViews(scheduler.ListSchedules())
	}
	create = func(spec tui.LoopSpec) (string, error) {
		if scheduler == nil {
			return "", fmt.Errorf("scheduled loops are not available in this session")
		}
		info, err := scheduler.CreateSchedule(tools.ScheduleSpec{
			Kind:     spec.Kind,
			Prompt:   spec.Prompt,
			Interval: spec.Interval,
			Cron:     spec.Cron,
			At:       spec.At,
		})
		if err != nil {
			return "", err
		}
		return info.ID, nil
	}
	remove = func(id string) error {
		if scheduler == nil {
			return fmt.Errorf("scheduled loops are not available in this session")
		}
		return scheduler.DeleteSchedule(id)
	}
	return list, create, remove
}
