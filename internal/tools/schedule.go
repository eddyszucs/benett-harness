// The schedule tools: the tools that let the model create, list, delete and
// finish the scheduled and looped prompts of the session.
//
// A scheduled loop re-enters the loop later with the same prompt. The tools
// only change the schedule: the firings themselves run through the same
// permission checks and the same approver as every other turn, so an
// unattended scheduled prompt can never approve a write on its own.
//
// The caps are the contract: an interval of at least five seconds, a
// hundred runs by default and a thousand at most, an expiry of thirty days
// by default and at most. A loop is a token-burning machine with the user's
// credentials attached, and the caps are what separate a helpful watcher
// from a surprise bill.
//
// The depth limit is one: a subagent never receives these tools.

package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/limit"
)

// The bounds of a scheduled loop.
const (
	// MinScheduleInterval is the shortest interval a loop accepts.
	MinScheduleInterval = 5 * time.Second

	// DefaultScheduleMaxRuns is how many times a loop runs when max_runs
	// is not given.
	DefaultScheduleMaxRuns = 100

	// MaxScheduleMaxRuns is the largest max_runs a loop accepts.
	MaxScheduleMaxRuns = 1000

	// DefaultScheduleExpiry is how long a loop lives when expires_in is
	// not given.
	DefaultScheduleExpiry = 30 * 24 * time.Hour

	// MaxScheduleExpiry is the longest life a loop accepts.
	MaxScheduleExpiry = 30 * 24 * time.Hour
)

// ScheduleSpec is a scheduled loop the model or the user asked for.
type ScheduleSpec struct {
	// Kind is one of interval, once, cron or selfpaced.
	Kind string

	// Prompt is the prompt the loop re-enters with.
	Prompt string

	// Interval is the fixed spacing of an interval loop.
	Interval time.Duration

	// Cron is the five-field expression of a cron loop.
	Cron string

	// At is the time of a one-shot reminder.
	At time.Time

	// MaxRuns caps the firings. Zero means DefaultScheduleMaxRuns.
	MaxRuns int

	// ExpiresIn is how long the loop lives. Zero means
	// DefaultScheduleExpiry.
	ExpiresIn time.Duration
}

// ScheduleInfo is one scheduled loop as the loop_list tool reads it.
type ScheduleInfo struct {
	// ID is the identifier of the loop, the same one the scheduler
	// reports in its notices and the prefix of a fired prompt.
	ID string

	// Kind is one of interval, once, cron or selfpaced.
	Kind string

	// Prompt is the prompt the loop re-enters with.
	Prompt string

	// Interval is the fixed spacing of an interval loop.
	Interval time.Duration

	// Cron is the expression of a cron loop.
	Cron string

	// At is the time of a one-shot reminder.
	At time.Time

	// Next is when the loop fires next.
	Next time.Time

	// Runs is how many times the loop has fired.
	Runs int

	// MaxRuns is the cap on the firings.
	MaxRuns int

	// ExpiresAt is when the loop expires and is dropped.
	ExpiresAt time.Time
}

// ScheduleController manages the scheduled loops of a session.
//
// The interface lives here, in the package that consumes it: the tools
// package asks about the schedules and does not know how one is run.
type ScheduleController interface {
	// CreateSchedule validates and adds a scheduled loop.
	CreateSchedule(spec ScheduleSpec) (ScheduleInfo, error)

	// ListSchedules returns the scheduled loops of the session, in
	// creation order.
	ListSchedules() []ScheduleInfo

	// DeleteSchedule drops a scheduled loop.
	DeleteSchedule(id string) error

	// MarkScheduleDone drops a scheduled loop because the work it
	// watched is finished.
	MarkScheduleDone(id string) error
}

// LoopCreate adds a scheduled loop.
type LoopCreate struct {
	schedules ScheduleController

	// cron validates a cron expression and names the bad field. It is
	// nil in a session that did not wire it, and then only the field
	// count is checked and the controller validates the expression again.
	cron func(expr string) error

	// now is the clock the "at must be in the future" check reads. Nil
	// means time.Now.
	now func() time.Time
}

var _ Tool = (*LoopCreate)(nil)

// NewLoopCreate returns a loop_create tool. cron may be nil.
func NewLoopCreate(schedules ScheduleController, cron func(expr string) error) *LoopCreate {
	return &LoopCreate{schedules: schedules, cron: cron}
}

// Name returns the tool name the model calls.
func (t *LoopCreate) Name() string { return "loop_create" }

// Policy implements PolicyProvider.
//
// No PlanAllowed: planting scheduled work is a persistent mutation, so
// plan mode refuses it like every other write. loop_list stays
// plan-safe because it only reads.
func (t *LoopCreate) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *LoopCreate) Description() string {
	return "Schedule a prompt to re-enter this session later. kind is interval (repeat every interval, at least 5s), " +
		"cron (repeat on a five-field cron expression: minute hour day-of-month month day-of-week), " +
		"once (fire once at at, RFC3339), or selfpaced (repeat until you stop it with loop_mark_done, at least 10s apart). " +
		"Every scheduled run goes through the normal permission checks: a tool that needs approval still needs approval. " +
		"A loop runs at most max_runs times (default 100, at most 1000) and expires after expires_in (default and maximum 30 days). " +
		"List loops with loop_list, cancel one with loop_delete, and finish a self-paced loop with loop_mark_done."
}

// Schema returns the JSON Schema of the arguments.
func (t *LoopCreate) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind": map[string]any{
				"type":        "string",
				"description": "How the loop fires: interval, once, cron or selfpaced.",
				"enum":        []string{"interval", "once", "cron", "selfpaced"},
			},
			"prompt": map[string]any{
				"type":        "string",
				"description": "The prompt the loop sends to the session each time it fires.",
			},
			"interval": map[string]any{
				"type":        "string",
				"description": "Fixed spacing as a Go duration string, e.g. \"5m\" or \"1h\". Required for kind=interval, at least 5s.",
			},
			"cron": map[string]any{
				"type":        "string",
				"description": "Five-field cron expression (minute hour day-of-month month day-of-week), e.g. \"0 9 * * 1-5\". Required for kind=cron.",
			},
			"at": map[string]any{
				"type":        "string",
				"description": "When a one-shot reminder fires, as an RFC3339 time in the future, e.g. \"2026-12-21T15:04:05Z\". Required for kind=once.",
			},
			"max_runs": map[string]any{
				"type":        "integer",
				"description": "How many times the loop may fire, 1..1000. Default 100.",
			},
			"expires_in": map[string]any{
				"type":        "string",
				"description": "How long the loop lives as a Go duration string, e.g. \"2h\". Default 30 days, maximum 30 days (720h).",
			},
		},
		"required": []string{"kind", "prompt"},
	}
}

// Run validates the arguments and adds the loop.
func (t *LoopCreate) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "loop_create"); err != nil {
		return "", err
	}
	if t.schedules == nil {
		return "", fmt.Errorf("loop_create: scheduling is not available in this session")
	}

	kind, err := requireString("loop_create", args, "kind")
	if err != nil {
		return "", err
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "interval", "once", "cron", "selfpaced":
	default:
		return "", fmt.Errorf(
			"loop_create: kind: unknown kind %q (want interval, once, cron or selfpaced)", kind)
	}

	prompt, err := requireString("loop_create", args, "prompt")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("loop_create: prompt: must not be empty")
	}

	spec := ScheduleSpec{Kind: kind, Prompt: prompt}

	switch kind {
	case "interval":
		raw, err := requireString("loop_create", args, "interval")
		if err != nil {
			return "", err
		}
		interval, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil {
			return "", fmt.Errorf("loop_create: interval %q: %w", raw, err)
		}
		if interval < MinScheduleInterval {
			return "", fmt.Errorf(
				"loop_create: interval %s is too short: the minimum is %s", interval, MinScheduleInterval)
		}
		spec.Interval = interval

	case "cron":
		expr, err := requireString("loop_create", args, "cron")
		if err != nil {
			return "", err
		}
		expr = strings.TrimSpace(expr)
		if err := t.validateCron(expr); err != nil {
			return "", fmt.Errorf("loop_create: %w", err)
		}
		spec.Cron = expr

	case "once":
		raw, err := requireString("loop_create", args, "at")
		if err != nil {
			return "", err
		}
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
		if err != nil {
			return "", fmt.Errorf(
				"loop_create: at %q: want an RFC3339 time such as 2026-12-21T15:04:05Z", raw)
		}
		if !at.After(t.clock()) {
			return "", fmt.Errorf(
				"loop_create: at %s is in the past; a reminder must be in the future",
				at.Format(time.RFC3339))
		}
		spec.At = at
	}

	if maxRuns, has, err := optionalInt("loop_create", args, "max_runs"); err != nil {
		return "", err
	} else if has {
		if maxRuns < 1 || maxRuns > MaxScheduleMaxRuns {
			return "", fmt.Errorf(
				"loop_create: max_runs must be between 1 and %d, got %d", MaxScheduleMaxRuns, maxRuns)
		}
		spec.MaxRuns = maxRuns
	}

	rawExpiry, err := optionalString("loop_create", args, "expires_in", "")
	if err != nil {
		return "", err
	}
	if rawExpiry != "" {
		expiry, err := time.ParseDuration(strings.TrimSpace(rawExpiry))
		if err != nil {
			return "", fmt.Errorf("loop_create: expires_in %q: %w", rawExpiry, err)
		}
		if expiry <= 0 {
			return "", fmt.Errorf("loop_create: expires_in must be positive, got %s", expiry)
		}
		if expiry > MaxScheduleExpiry {
			return "", fmt.Errorf(
				"loop_create: expires_in %s exceeds the maximum of %s (30 days)", expiry, MaxScheduleExpiry)
		}
		spec.ExpiresIn = expiry
	}

	info, err := t.schedules.CreateSchedule(spec)
	if err != nil {
		return "", fmt.Errorf("loop_create: %w", err)
	}
	return fmt.Sprintf("created loop %s (%s, next %s)",
		info.ID, info.Kind, info.Next.UTC().Format(time.RFC3339)), nil
}

// validateCron checks a cron expression with the injected parser.
func (t *LoopCreate) validateCron(expr string) error {
	if t.cron != nil {
		return t.cron(expr)
	}
	if count := len(strings.Fields(expr)); count != 5 {
		return fmt.Errorf(
			"cron %q: want 5 fields (minute hour day-of-month month day-of-week), got %d", expr, count)
	}
	return nil
}

// clock returns the time the tool reads.
func (t *LoopCreate) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// LoopList lists the scheduled loops of the session.
type LoopList struct {
	schedules ScheduleController
}

var _ Tool = (*LoopList)(nil)

// NewLoopList returns a loop_list tool.
func NewLoopList(schedules ScheduleController) *LoopList {
	return &LoopList{schedules: schedules}
}

// Name returns the tool name the model calls.
func (t *LoopList) Name() string { return "loop_list" }

// Policy implements PolicyProvider.
func (t *LoopList) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		PlanAllowed:  true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *LoopList) Description() string {
	return "List the scheduled loops of this session: one line per loop with its id, kind, next run, " +
		"runs so far and cap, and the first line of its prompt. A loop that fired the last time is gone."
}

// Schema returns the JSON Schema of the arguments.
func (t *LoopList) Schema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}

// Run lists the loops.
func (t *LoopList) Run(ctx context.Context, _ map[string]any) (string, error) {
	if err := checkContext(ctx, "loop_list"); err != nil {
		return "", err
	}
	if t.schedules == nil {
		return "", fmt.Errorf("loop_list: scheduling is not available in this session")
	}

	infos := t.schedules.ListSchedules()
	if len(infos) == 0 {
		return "no scheduled loops", nil
	}
	lines := make([]string, 0, len(infos))
	for _, info := range infos {
		lines = append(lines, strings.Join([]string{
			info.ID,
			info.Kind,
			"next=" + info.Next.UTC().Format(time.RFC3339),
			fmt.Sprintf("runs=%d/%d", info.Runs, info.MaxRuns),
			limit.FirstLine(info.Prompt),
		}, " "))
	}
	return strings.Join(lines, "\n"), nil
}

// LoopDelete cancels a scheduled loop.
type LoopDelete struct {
	schedules ScheduleController
}

var _ Tool = (*LoopDelete)(nil)

// NewLoopDelete returns a loop_delete tool.
func NewLoopDelete(schedules ScheduleController) *LoopDelete {
	return &LoopDelete{schedules: schedules}
}

// Name returns the tool name the model calls.
func (t *LoopDelete) Name() string { return "loop_delete" }

// Policy implements PolicyProvider.
//
// No PlanAllowed: canceling scheduled work mutates the persisted
// schedule, so plan mode refuses it.
func (t *LoopDelete) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *LoopDelete) Description() string {
	return "Cancel a scheduled loop, whatever its kind. The id comes from loop_create or loop_list; " +
		"an unknown id is an error."
}

// Schema returns the JSON Schema of the arguments.
func (t *LoopDelete) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{
				"type":        "string",
				"description": "The id of the scheduled loop, as loop_create returned it.",
			},
		},
		"required": []string{"id"},
	}
}

// Run cancels the loop.
func (t *LoopDelete) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "loop_delete"); err != nil {
		return "", err
	}
	if t.schedules == nil {
		return "", fmt.Errorf("loop_delete: scheduling is not available in this session")
	}
	id, err := requireString("loop_delete", args, "id")
	if err != nil {
		return "", err
	}
	if err := t.schedules.DeleteSchedule(strings.TrimSpace(id)); err != nil {
		return "", fmt.Errorf("loop_delete: %w", err)
	}
	return fmt.Sprintf("deleted %s", strings.TrimSpace(id)), nil
}

// LoopMarkDone ends a self-paced loop because its work is finished.
type LoopMarkDone struct {
	schedules ScheduleController
}

var _ Tool = (*LoopMarkDone)(nil)

// NewLoopMarkDone returns a loop_mark_done tool.
func NewLoopMarkDone(schedules ScheduleController) *LoopMarkDone {
	return &LoopMarkDone{schedules: schedules}
}

// Name returns the tool name the model calls.
func (t *LoopMarkDone) Name() string { return "loop_mark_done" }

// Policy implements PolicyProvider.
//
// No PlanAllowed: ending a scheduled loop mutates the persisted
// schedule, so plan mode refuses it.
func (t *LoopMarkDone) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *LoopMarkDone) Description() string {
	return "Mark a scheduled loop done and remove it: call it when the condition a self-paced loop was " +
		"watching is met, or to end any loop early. The id comes from loop_create or loop_list."
}

// Schema returns the JSON Schema of the arguments.
func (t *LoopMarkDone) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{
				"type":        "string",
				"description": "The id of the scheduled loop, as loop_create returned it.",
			},
		},
		"required": []string{"id"},
	}
}

// Run marks the loop done.
func (t *LoopMarkDone) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "loop_mark_done"); err != nil {
		return "", err
	}
	if t.schedules == nil {
		return "", fmt.Errorf("loop_mark_done: scheduling is not available in this session")
	}
	id, err := requireString("loop_mark_done", args, "id")
	if err != nil {
		return "", err
	}
	if err := t.schedules.MarkScheduleDone(strings.TrimSpace(id)); err != nil {
		return "", fmt.Errorf("loop_mark_done: %w", err)
	}
	return fmt.Sprintf("loop %s marked done", strings.TrimSpace(id)), nil
}
