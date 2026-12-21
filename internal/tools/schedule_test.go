package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fakeScheduleController records the calls of the schedule tools.
type fakeScheduleController struct {
	specs     []ScheduleSpec
	infos     []ScheduleInfo
	deleted   []string
	done      []string
	createErr error
	deleteErr error
	doneErr   error
}

func (c *fakeScheduleController) CreateSchedule(spec ScheduleSpec) (ScheduleInfo, error) {
	if c.createErr != nil {
		return ScheduleInfo{}, c.createErr
	}
	c.specs = append(c.specs, spec)
	return ScheduleInfo{
		ID:      "1",
		Kind:    spec.Kind,
		Prompt:  spec.Prompt,
		Next:    time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
		MaxRuns: DefaultScheduleMaxRuns,
	}, nil
}

func (c *fakeScheduleController) ListSchedules() []ScheduleInfo {
	return c.infos
}

func (c *fakeScheduleController) DeleteSchedule(id string) error {
	if c.deleteErr != nil {
		return c.deleteErr
	}
	c.deleted = append(c.deleted, id)
	return nil
}

func (c *fakeScheduleController) MarkScheduleDone(id string) error {
	if c.doneErr != nil {
		return c.doneErr
	}
	c.done = append(c.done, id)
	return nil
}

// testCronValidator is a stand-in for the agent's parser: it names the
// minute field of "61 * * * *" and accepts everything else.
func testCronValidator(expr string) error {
	if expr == "61 * * * *" {
		return fmt.Errorf("cron: the minute field %q: the value 61 is outside 0-59", expr)
	}
	return nil
}

func TestLoopCreateValidatesItsArguments(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "an unknown kind",
			args: map[string]any{"kind": "hourly", "prompt": "x"},
			want: "unknown kind",
		},
		{
			name: "a missing kind",
			args: map[string]any{"prompt": "x"},
			want: "missing required argument",
		},
		{
			name: "a blank prompt",
			args: map[string]any{"kind": "selfpaced", "prompt": "   "},
			want: "prompt",
		},
		{
			name: "an interval without its value",
			args: map[string]any{"kind": "interval", "prompt": "x"},
			want: "missing required argument",
		},
		{
			name: "an interval that is not a duration",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "soon"},
			want: "interval",
		},
		{
			name: "an interval below the floor",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "2s"},
			want: "too short",
		},
		{
			name: "a cron without its expression",
			args: map[string]any{"kind": "cron", "prompt": "x"},
			want: "missing required argument",
		},
		{
			name: "an invalid cron",
			args: map[string]any{"kind": "cron", "prompt": "x", "cron": "61 * * * *"},
			want: "minute",
		},
		{
			name: "a one-shot without its time",
			args: map[string]any{"kind": "once", "prompt": "x"},
			want: "missing required argument",
		},
		{
			name: "a one-shot with a bad time",
			args: map[string]any{"kind": "once", "prompt": "x", "at": "tomorrow"},
			want: "RFC3339",
		},
		{
			name: "a one-shot in the past",
			args: map[string]any{"kind": "once", "prompt": "x", "at": "2001-01-01T00:00:00Z"},
			want: "in the past",
		},
		{
			name: "max runs that is not a number",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "5m", "max_runs": "two"},
			want: "expected an integer",
		},
		{
			name: "max runs below one",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "5m", "max_runs": 0},
			want: "max_runs",
		},
		{
			name: "max runs above the cap",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "5m", "max_runs": 1001},
			want: "max_runs",
		},
		{
			name: "an expiry that is not a duration",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "5m", "expires_in": "later"},
			want: "expires_in",
		},
		{
			name: "an expiry that is not positive",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "5m", "expires_in": "-1h"},
			want: "positive",
		},
		{
			name: "an expiry above thirty days",
			args: map[string]any{"kind": "interval", "prompt": "x", "interval": "5m", "expires_in": "721h"},
			want: "30 days",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			controller := &fakeScheduleController{}
			tool := NewLoopCreate(controller, testCronValidator)
			tool.now = func() time.Time { return now }

			out, err := tool.Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("the call was accepted, got %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not contain %q", err, tc.want)
			}
			if len(controller.specs) != 0 {
				t.Errorf("a refused call created %d loops", len(controller.specs))
			}
		})
	}
}

func TestLoopCreateBuildsTheSpec(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	at := now.Add(2 * time.Hour)

	cases := []struct {
		name string
		args map[string]any
		want func(ScheduleSpec) error
	}{
		{
			name: "interval",
			args: map[string]any{"kind": "interval", "prompt": "check", "interval": "5m", "max_runs": 10, "expires_in": "2h"},
			want: func(spec ScheduleSpec) error {
				if spec.Kind != "interval" || spec.Interval != 5*time.Minute {
					return fmt.Errorf("kind/interval = %q/%v", spec.Kind, spec.Interval)
				}
				if spec.MaxRuns != 10 || spec.ExpiresIn != 2*time.Hour {
					return fmt.Errorf("max_runs/expires_in = %d/%v", spec.MaxRuns, spec.ExpiresIn)
				}
				return nil
			},
		},
		{
			name: "cron",
			args: map[string]any{"kind": "cron", "prompt": "morning", "cron": "0 9 * * 1-5"},
			want: func(spec ScheduleSpec) error {
				if spec.Cron != "0 9 * * 1-5" {
					return fmt.Errorf("cron = %q", spec.Cron)
				}
				return nil
			},
		},
		{
			name: "once",
			args: map[string]any{"kind": "once", "prompt": "stretch", "at": at.Format(time.RFC3339)},
			want: func(spec ScheduleSpec) error {
				if !spec.At.Equal(at) {
					return fmt.Errorf("at = %s, want %s", spec.At, at)
				}
				return nil
			},
		},
		{
			name: "selfpaced",
			args: map[string]any{"kind": "selfpaced", "prompt": "wait for CI"},
			want: func(spec ScheduleSpec) error {
				if spec.Kind != "selfpaced" || spec.Prompt != "wait for CI" {
					return fmt.Errorf("spec = %+v", spec)
				}
				return nil
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			controller := &fakeScheduleController{}
			tool := NewLoopCreate(controller, testCronValidator)
			tool.now = func() time.Time { return now }

			out, err := tool.Run(context.Background(), tc.args)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(controller.specs) != 1 {
				t.Fatalf("created %d loops, want 1", len(controller.specs))
			}
			if err := tc.want(controller.specs[0]); err != nil {
				t.Error(err)
			}
			want := "created loop 1 (" + controller.specs[0].Kind + ", next 2026-12-21T12:00:00Z)"
			if out != want {
				t.Errorf("output = %q, want %q", out, want)
			}
		})
	}
}

func TestLoopListRendersTheLoops(t *testing.T) {
	controller := &fakeScheduleController{}
	tool := NewLoopList(controller)

	out, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "no scheduled loops" {
		t.Errorf("empty list output = %q, want %q", out, "no scheduled loops")
	}

	next := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	controller.infos = []ScheduleInfo{
		{ID: "1", Kind: "interval", Prompt: "check the deploy\nmore detail", Next: next, Runs: 2, MaxRuns: 100},
		{ID: "2", Kind: "once", Prompt: "stretch", Next: next.Add(time.Hour), Runs: 0, MaxRuns: 1},
	}
	out, err = tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "1 interval next=2026-12-21T12:00:00Z runs=2/100 check the deploy\n" +
		"2 once next=2026-12-21T13:00:00Z runs=0/1 stretch"
	if out != want {
		t.Errorf("list output =\n%s\nwant\n%s", out, want)
	}
}

func TestLoopDeleteAndMarkDone(t *testing.T) {
	controller := &fakeScheduleController{}

	out, err := NewLoopDelete(controller).Run(context.Background(), map[string]any{"id": "7"})
	if err != nil {
		t.Fatalf("loop_delete: %v", err)
	}
	if out != "deleted 7" {
		t.Errorf("delete output = %q, want %q", out, "deleted 7")
	}
	if len(controller.deleted) != 1 || controller.deleted[0] != "7" {
		t.Errorf("deleted = %v, want [7]", controller.deleted)
	}

	out, err = NewLoopMarkDone(controller).Run(context.Background(), map[string]any{"id": "8"})
	if err != nil {
		t.Fatalf("loop_mark_done: %v", err)
	}
	if out != "loop 8 marked done" {
		t.Errorf("mark done output = %q, want %q", out, "loop 8 marked done")
	}
	if len(controller.done) != 1 || controller.done[0] != "8" {
		t.Errorf("done = %v, want [8]", controller.done)
	}

	t.Run("the controller error is reported", func(t *testing.T) {
		failing := &fakeScheduleController{
			deleteErr: fmt.Errorf("unknown loop %q", "9"),
			doneErr:   fmt.Errorf("unknown loop %q", "9"),
		}
		if _, err := NewLoopDelete(failing).Run(context.Background(), map[string]any{"id": "9"}); err == nil ||
			!strings.Contains(err.Error(), "unknown loop") {
			t.Errorf("loop_delete error = %v, want the unknown loop error", err)
		}
		if _, err := NewLoopMarkDone(failing).Run(context.Background(), map[string]any{"id": "9"}); err == nil ||
			!strings.Contains(err.Error(), "unknown loop") {
			t.Errorf("loop_mark_done error = %v, want the unknown loop error", err)
		}
	})

	t.Run("a missing id is refused", func(t *testing.T) {
		if _, err := NewLoopDelete(controller).Run(context.Background(), map[string]any{}); err == nil {
			t.Error("loop_delete accepted a call without an id")
		}
		if _, err := NewLoopMarkDone(controller).Run(context.Background(), map[string]any{}); err == nil {
			t.Error("loop_mark_done accepted a call without an id")
		}
	})

	t.Run("a controller that cannot be reached refuses", func(t *testing.T) {
		if _, err := NewLoopList(nil).Run(context.Background(), map[string]any{}); err == nil {
			t.Error("loop_list accepted a session without a scheduler")
		}
		if _, err := NewLoopCreate(nil, nil).Run(context.Background(), map[string]any{
			"kind": "selfpaced", "prompt": "x",
		}); err == nil {
			t.Error("loop_create accepted a session without a scheduler")
		}
		if _, err := NewLoopDelete(nil).Run(context.Background(), map[string]any{"id": "1"}); err == nil {
			t.Error("loop_delete accepted a session without a scheduler")
		}
		if _, err := NewLoopMarkDone(nil).Run(context.Background(), map[string]any{"id": "1"}); err == nil {
			t.Error("loop_mark_done accepted a session without a scheduler")
		}
	})
}
