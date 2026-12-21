// The scheduler: the prompts that re-enter the session on their own.
//
// A scheduled loop is a prompt of the session that fires again later: on a
// fixed interval, on a cron expression, once at a given time, or
// self-paced until the work it watches is finished. The scheduler owns the
// jobs of one session, the tick that finds the due ones, and the file the
// jobs are saved to so a resumed session keeps its loops.
//
// The scheduler is deliberately small and boring. One goroutine ticks every
// 250ms and asks whether anything is due; a due job is handed to the loop
// through the same Run every other turn goes through, so the permission
// checks, the approver, the hooks and the transcript are the ones of the
// session. When the loop is busy the fire is skipped, not queued: a loop
// that piles up missed runs turns a slow turn into a bill.
//
// Three hard caps separate a helpful watcher from a surprise bill: max_runs
// (default 100, at most 1000), an expiry (default and maximum 30 days), and
// the busy skip. A job whose expiry passes is dropped on the next tick.
// One-shot reminders whose time passed while the session was closed are
// dropped when the jobs are loaded: firing a stale reminder on resume is
// wrong.
//
// The scheduler owns its persistence: app sets PersistPath to a file of the
// user directory keyed by the session id, and every mutation writes the
// whole job list to it atomically. The scheduler never runs while the
// session is closed: loops only fire while benett is open.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// The timing of the scheduler.
const (
	// scheduleTick is how often the scheduler looks for due jobs.
	scheduleTick = 250 * time.Millisecond

	// selfPacedRefireDelay is the floor between two runs of a self-paced
	// loop: the loop chooses when it is done, not a fixed interval, but a
	// loop that finishes in a second must not spin for free.
	selfPacedRefireDelay = 10 * time.Second

	// maxScheduleJobs is how many loops one session may hold. The cap is
	// a convenience, not a queue: a session that schedules more than this
	// has forgotten what it asked for.
	maxScheduleJobs = 100
)

// JobKind is the way a scheduled loop decides when to run again.
type JobKind string

// The kinds of a scheduled loop.
const (
	// JobKindInterval repeats on a fixed interval.
	JobKindInterval JobKind = "interval"

	// JobKindOnce fires once at a given time and is gone.
	JobKindOnce JobKind = "once"

	// JobKindCron repeats on a five-field cron expression.
	JobKindCron JobKind = "cron"

	// JobKindSelfPaced repeats every selfPacedRefireDelay until the loop
	// is marked done.
	JobKindSelfPaced JobKind = "selfpaced"
)

// Job is one scheduled prompt of a session.
type Job struct {
	ID        string        `json:"id"`
	Kind      JobKind       `json:"kind"`
	Prompt    string        `json:"prompt"`
	Interval  time.Duration `json:"interval,omitempty"`
	Cron      string        `json:"cron,omitempty"`
	At        time.Time     `json:"at,omitempty"`
	Next      time.Time     `json:"next"`
	Runs      int           `json:"runs"`
	MaxRuns   int           `json:"max_runs"`
	ExpiresAt time.Time     `json:"expires_at"`
	CreatedAt time.Time     `json:"created_at"`
	SelfPaced bool          `json:"self_paced,omitempty"`
}

// scheduleFile is the document saved to PersistPath.
type scheduleFile struct {
	Seq  int    `json:"seq"`
	Jobs []*Job `json:"jobs"`
}

// errLoopBusy is returned by Run when a request is already in flight on the
// loop. Only one turn at a time runs on the conversation, and the caller
// that loses the race reads this error instead of interleaving two turns.
var errLoopBusy = errors.New("loop busy: a request is already running in this session")

// scheduleDriver is what a fired job runs on: the loop of the session.
//
// The interface is unexported and the loop implements it directly. A test
// injects its own driver to drive the scheduler without a provider.
type scheduleDriver interface {
	// fireScheduled runs one scheduled prompt through the loop.
	fireScheduled(ctx context.Context, prompt string) error

	// busy reports whether a turn is in flight on the loop.
	busy() bool

	// notice shows a remark of the session to the user.
	notice(text string)
}

// Scheduler runs the scheduled and looped prompts of a session.
type Scheduler struct {
	// PersistPath is the file the jobs are saved to. Empty means the
	// jobs live in memory only, which is what a test wants.
	PersistPath string

	mu     sync.Mutex
	jobs   map[string]*Job
	order  []string
	seq    int
	loop   *Loop
	driver scheduleDriver
	ctx    context.Context
	cancel context.CancelFunc
	now    func() time.Time
	wg     sync.WaitGroup

	// started reports that a tick goroutine is armed; stopped reports
	// that the session ended the scheduler.
	started bool

	// firing is the job whose scheduled run is in flight.
	firing *Job

	// skipped remembers the jobs a busy skip was already reported for, so
	// a loop that keeps missing its slot says so once per streak and not
	// four times a second.
	skipped map[string]bool
}

// NewScheduler returns a scheduler that saves its jobs to persistPath.
func NewScheduler(persistPath string) *Scheduler {
	return &Scheduler{PersistPath: persistPath}
}

// attach binds the scheduler to the loop it fires into.
func (s *Scheduler) attach(l *Loop) {
	s.mu.Lock()
	s.loop = l
	s.mu.Unlock()
}

// nowTime returns the clock of the scheduler.
func (s *Scheduler) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// resolveDriver returns what fires the jobs.
func (s *Scheduler) resolveDriver() scheduleDriver {
	if s.driver != nil {
		return s.driver
	}
	if s.loop != nil {
		return s.loop
	}
	return nil
}

// Start loads the saved jobs and starts the tick goroutine.
//
// The loop calls it from StartSession, so the scheduler lives exactly as
// long as the session. A scheduler that is already started is paused first:
// the old context is canceled and the new one takes over.
func (s *Scheduler) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	base, cancel := context.WithCancel(ctx)

	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	if s.jobs == nil {
		s.jobs = map[string]*Job{}
	}
	if s.skipped == nil {
		s.skipped = map[string]bool{}
	}
	s.ctx = base
	s.cancel = cancel
	s.started = true
	notices := s.loadLocked(s.nowTime())
	s.mu.Unlock()

	s.emit(notices)
	s.wg.Add(1)
	go s.loopTicker(base)
}

// Stop ends the tick goroutine and waits for a scheduled run in flight to
// return. It is idempotent.
//
// The session calls it on close: a loop that outlived the session would
// keep calling the provider for a transcript that is already closed.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.started = false
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// Running reports whether the tick goroutine of the scheduler is armed.
func (s *Scheduler) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started && s.cancel != nil
}

// loopTicker ticks the scheduler until its context is canceled.
func (s *Scheduler) loopTicker(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(scheduleTick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick()
		}
	}
}

// emit shows remarks of the scheduler through the loop.
func (s *Scheduler) emit(notices []string) {
	if len(notices) == 0 {
		return
	}
	driver := s.resolveDriver()
	if driver == nil {
		return
	}
	for _, text := range notices {
		driver.notice(text)
	}
}

// tick finds the jobs that are due and fires one of them.
//
// Expired jobs are dropped first, whatever their state. A due job fires
// only when the loop is free; a due job that finds the loop busy is skipped
// and its next slot computed: skipped fires are lost, not queued. At most
// one job starts per tick, so two loops that fall due together do not race
// each other.
func (s *Scheduler) tick() {
	driver := s.resolveDriver()
	if driver == nil {
		return
	}
	now := s.nowTime()

	s.mu.Lock()
	var notices []string
	dirty := false

	// Expiry is a hard cap: a job is dropped when its time is up, due or
	// not.
	for _, id := range append([]string(nil), s.order...) {
		job := s.jobs[id]
		if job == nil {
			continue
		}
		if !job.ExpiresAt.IsZero() && now.After(job.ExpiresAt) {
			s.removeLocked(id)
			notices = append(notices, fmt.Sprintf("scheduled %s expired", id))
			dirty = true
		}
	}

	var fire *Job
	for _, id := range append([]string(nil), s.order...) {
		job := s.jobs[id]
		if job == nil || job == s.firing {
			continue
		}
		if job.Next.After(now) {
			continue
		}

		if driver.busy() {
			// The loop is busy with a user turn or with another loop.
			// The fire is skipped, not queued.
			if !s.advanceLocked(job, now) {
				if job.Kind == JobKindOnce {
					notices = append(notices, fmt.Sprintf("scheduled %s skipped: session busy", id))
				} else {
					notices = append(notices, fmt.Sprintf("scheduled %s dropped: no next run", id))
				}
				s.removeLocked(id)
			} else if !s.skipped[id] {
				s.skipped[id] = true
				notices = append(notices, fmt.Sprintf("scheduled %s skipped: session busy", id))
			}
			dirty = true
			continue
		}

		fire = job
		break
	}

	var ctx context.Context
	if fire != nil {
		// The slot is consumed before the run starts: a run that takes
		// longer than its interval does not pile up missed slots.
		switch fire.Kind {
		case JobKindInterval, JobKindCron:
			if !s.advanceLocked(fire, now) {
				notices = append(notices, fmt.Sprintf("scheduled %s dropped: no next run", fire.ID))
				s.removeLocked(fire.ID)
				fire = nil
			}
		case JobKindSelfPaced:
			fire.Next = now.Add(selfPacedRefireDelay)
		case JobKindOnce:
			// Next stays at At until the run completes; the in-flight
			// pointer keeps the job from being picked again.
		}

		if fire != nil {
			s.firing = fire
			delete(s.skipped, fire.ID)
			ctx = s.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			notices = append(notices, fmt.Sprintf(
				"scheduled %s running: %s", fire.ID, firstLine(fire.Prompt)))
			s.wg.Add(1)
			dirty = true
		}
	}

	if dirty {
		if err := s.saveLocked(); err != nil {
			notices = append(notices, "scheduled: could not save the loops: "+err.Error())
		}
	}
	s.mu.Unlock()

	for _, text := range notices {
		driver.notice(text)
	}
	if fire != nil {
		go s.run(ctx, driver, fire)
	}
}

// run fires one job and settles its state when the run returns.
func (s *Scheduler) run(ctx context.Context, driver scheduleDriver, job *Job) {
	defer s.wg.Done()

	prompt := fmt.Sprintf("[scheduled %s] %s", job.ID, job.Prompt)
	err := driver.fireScheduled(ctx, prompt)
	now := s.nowTime()

	s.mu.Lock()
	if s.firing == job {
		s.firing = nil
	}

	current, ok := s.jobs[job.ID]
	if !ok || current != job {
		// The loop was deleted or marked done while it ran: nothing to
		// settle, and the job must not be resurrected.
		s.mu.Unlock()
		return
	}

	var notices []string
	switch {
	case errors.Is(err, errLoopBusy):
		// The fire lost the race against a user turn: skipped, like a
		// busy tick.
		notices = append(notices, fmt.Sprintf("scheduled %s skipped: session busy", job.ID))
		if job.Kind == JobKindOnce {
			s.removeLocked(job.ID)
		}
	case job.Kind == JobKindOnce:
		job.Runs++
		s.removeLocked(job.ID)
	case job.MaxRuns > 0 && job.Runs+1 >= job.MaxRuns:
		job.Runs++
		s.removeLocked(job.ID)
		notices = append(notices, fmt.Sprintf("loop %s finished after %d %s",
			job.ID, job.Runs, pluralWord(job.Runs, "run", "runs")))
	default:
		job.Runs++
		switch job.Kind {
		case JobKindInterval:
			// The stride stays anchored to the slot that fired.
			job.Next = nextIntervalAfter(job.Next, job.Interval, now)
		case JobKindCron:
			next, err := NextCron(job.Cron, now)
			if err != nil {
				s.removeLocked(job.ID)
				notices = append(notices, fmt.Sprintf("scheduled %s dropped: %v", job.ID, err))
			} else {
				job.Next = next
			}
		case JobKindSelfPaced:
			job.Next = now.Add(selfPacedRefireDelay)
		}
	}
	delete(s.skipped, job.ID)

	if err := s.saveLocked(); err != nil {
		notices = append(notices, "scheduled: could not save the loops: "+err.Error())
	}
	s.mu.Unlock()

	for _, text := range notices {
		driver.notice(text)
	}
}

// nextIntervalAfter returns the first anchored slot of an interval job after
// now. The step count is computed with arithmetic rather than a loop, so an
// old Next with a small interval cannot spin on startup.
func nextIntervalAfter(next time.Time, interval time.Duration, now time.Time) time.Time {
	if interval <= 0 || next.After(now) {
		return next
	}
	steps := int64(now.Sub(next)/interval) + 1
	if steps < 1 {
		steps = 1
	}
	// For real timestamps the product is the gap plus at most one interval;
	// clamp anyway so a saturated Sub cannot overflow the multiplication.
	const maxDuration = time.Duration(1<<63 - 1)
	if steps > int64(maxDuration/interval) {
		steps = int64(maxDuration / interval)
	}
	return next.Add(time.Duration(steps) * interval)
}

// advanceLocked moves the next run of a job past now. It returns false when
// the job has no next run and must be dropped.
func (s *Scheduler) advanceLocked(job *Job, now time.Time) bool {
	switch job.Kind {
	case JobKindInterval:
		if job.Interval <= 0 {
			return false
		}
		job.Next = nextIntervalAfter(job.Next, job.Interval, now)
		return true
	case JobKindCron:
		next, err := NextCron(job.Cron, now)
		if err != nil {
			return false
		}
		job.Next = next
		return true
	case JobKindSelfPaced:
		job.Next = now.Add(selfPacedRefireDelay)
		return true
	default:
		return false
	}
}

// removeLocked deletes a job from the map and the order.
func (s *Scheduler) removeLocked(id string) {
	delete(s.jobs, id)
	delete(s.skipped, id)
	for i, existing := range s.order {
		if existing == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

// CreateSchedule validates the spec and adds a loop. It implements
// tools.ScheduleController.
func (s *Scheduler) CreateSchedule(spec tools.ScheduleSpec) (tools.ScheduleInfo, error) {
	now := s.nowTime()
	job, err := s.buildJob(spec, now)
	if err != nil {
		return tools.ScheduleInfo{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = map[string]*Job{}
	}
	if s.skipped == nil {
		s.skipped = map[string]bool{}
	}
	if len(s.jobs) >= maxScheduleJobs {
		return tools.ScheduleInfo{}, fmt.Errorf(
			"%d loops are already scheduled; delete one before creating another", maxScheduleJobs)
	}

	s.seq++
	job.ID = strconv.Itoa(s.seq)
	s.jobs[job.ID] = job
	s.order = append(s.order, job.ID)
	if err := s.saveLocked(); err != nil {
		s.removeLocked(job.ID)
		return tools.ScheduleInfo{}, fmt.Errorf("save the scheduled loops: %w", err)
	}
	return jobInfo(job), nil
}

// buildJob validates a spec and computes the job of its first run.
func (s *Scheduler) buildJob(spec tools.ScheduleSpec, now time.Time) (*Job, error) {
	kind := JobKind(strings.ToLower(strings.TrimSpace(spec.Kind)))
	if strings.TrimSpace(spec.Prompt) == "" {
		return nil, fmt.Errorf("the loop needs a prompt")
	}

	maxRuns := spec.MaxRuns
	if maxRuns == 0 {
		maxRuns = tools.DefaultScheduleMaxRuns
	}
	if maxRuns < 1 || maxRuns > tools.MaxScheduleMaxRuns {
		return nil, fmt.Errorf(
			"max_runs must be between 1 and %d, got %d", tools.MaxScheduleMaxRuns, maxRuns)
	}

	expiresIn := spec.ExpiresIn
	if expiresIn == 0 {
		expiresIn = tools.DefaultScheduleExpiry
	}
	if expiresIn < 0 {
		return nil, fmt.Errorf("expires_in must be positive, got %s", expiresIn)
	}
	if expiresIn > tools.MaxScheduleExpiry {
		return nil, fmt.Errorf(
			"expires_in %s exceeds the maximum of %s (30 days)", expiresIn, tools.MaxScheduleExpiry)
	}
	expiresAt := now.Add(expiresIn)

	job := &Job{
		Kind:      kind,
		Prompt:    spec.Prompt,
		MaxRuns:   maxRuns,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}

	switch kind {
	case JobKindInterval:
		if spec.Interval < tools.MinScheduleInterval {
			return nil, fmt.Errorf(
				"interval %s is too short: the minimum is %s", spec.Interval, tools.MinScheduleInterval)
		}
		job.Interval = spec.Interval
		job.Next = now.Add(spec.Interval)

	case JobKindCron:
		if err := ValidateCron(spec.Cron); err != nil {
			return nil, err
		}
		next, err := NextCron(spec.Cron, now)
		if err != nil {
			return nil, err
		}
		job.Cron = spec.Cron
		job.Next = next

	case JobKindOnce:
		if spec.At.IsZero() {
			return nil, fmt.Errorf("a one-shot loop needs the time it fires")
		}
		if !spec.At.After(now) {
			return nil, fmt.Errorf(
				"the one-shot time %s is in the past; a reminder must be in the future",
				spec.At.Format(time.RFC3339))
		}
		if spec.At.After(expiresAt) {
			return nil, fmt.Errorf(
				"the one-shot time %s is after the expiry of the loop (%s); a reminder must be within the next %s",
				spec.At.Format(time.RFC3339), expiresAt.Format(time.RFC3339), tools.DefaultScheduleExpiry)
		}
		job.At = spec.At
		job.Next = spec.At
		// A one-shot fires once: a cap of its own would be a second
		// promise of the same thing.
		job.MaxRuns = 1

	case JobKindSelfPaced:
		job.SelfPaced = true
		job.Next = now.Add(selfPacedRefireDelay)

	default:
		return nil, fmt.Errorf(
			"unknown kind %q: want interval, once, cron or selfpaced", spec.Kind)
	}

	return job, nil
}

// ListSchedules returns the loops of the session in creation order. It
// implements tools.ScheduleController.
func (s *Scheduler) ListSchedules() []tools.ScheduleInfo {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]tools.ScheduleInfo, 0, len(s.order))
	for _, id := range s.order {
		if job := s.jobs[id]; job != nil {
			out = append(out, jobInfo(job))
		}
	}
	return out
}

// DeleteSchedule drops a loop. It implements tools.ScheduleController.
func (s *Scheduler) DeleteSchedule(id string) error {
	return s.deleteJob(id)
}

// MarkScheduleDone drops a loop because the work it watched is done. It
// implements tools.ScheduleController.
func (s *Scheduler) MarkScheduleDone(id string) error {
	return s.deleteJob(id)
}

// deleteJob removes a loop and saves the list.
func (s *Scheduler) deleteJob(id string) error {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.jobs[id]; !ok {
		return fmt.Errorf("unknown loop %q", id)
	}
	s.removeLocked(id)
	if err := s.saveLocked(); err != nil {
		return fmt.Errorf("save the scheduled loops: %w", err)
	}
	return nil
}

// jobInfo converts a job to the view the tools and the interface read.
func jobInfo(job *Job) tools.ScheduleInfo {
	return tools.ScheduleInfo{
		ID:        job.ID,
		Kind:      string(job.Kind),
		Prompt:    job.Prompt,
		Interval:  job.Interval,
		Cron:      job.Cron,
		At:        job.At,
		Next:      job.Next,
		Runs:      job.Runs,
		MaxRuns:   job.MaxRuns,
		ExpiresAt: job.ExpiresAt,
	}
}

// saveLocked writes the job list to PersistPath atomically. The caller
// holds s.mu.
func (s *Scheduler) saveLocked() error {
	if s.PersistPath == "" {
		return nil
	}

	file := scheduleFile{Seq: s.seq, Jobs: make([]*Job, 0, len(s.order))}
	for _, id := range s.order {
		if job := s.jobs[id]; job != nil {
			file.Jobs = append(file.Jobs, job)
		}
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the scheduled loops: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.PersistPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	// Write beside the target and rename: a session that dies while the
	// loops are written keeps the loops it had, never half a file.
	temp := s.PersistPath + ".tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", temp, err)
	}
	if err := os.Rename(temp, s.PersistPath); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("write %s: %w", s.PersistPath, err)
	}
	return nil
}

// loadLocked reads the saved jobs and keeps the ones still in force. The
// caller holds s.mu.
//
// An expired job and a one-shot whose time passed while the session was
// closed are dropped with a notice; an interval or cron job is kept with
// its next run computed from now, so a resumed session continues the loop
// instead of firing a burst of missed slots. A file that cannot be read is
// a notice, not a failed session: the loops are a convenience.
func (s *Scheduler) loadLocked(now time.Time) []string {
	if s.PersistPath == "" {
		return nil
	}
	data, err := os.ReadFile(s.PersistPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return []string{"scheduled: could not read the saved loops: " + err.Error()}
	}
	var file scheduleFile
	if err := json.Unmarshal(data, &file); err != nil {
		return []string{"scheduled: could not read the saved loops: " + err.Error()}
	}

	var expired, missed, broken int
	changed := false

	for _, job := range file.Jobs {
		if job == nil || strings.TrimSpace(job.ID) == "" {
			continue
		}
		if _, dup := s.jobs[job.ID]; dup {
			continue
		}
		if !validJobKind(job.Kind) || strings.TrimSpace(job.Prompt) == "" ||
			job.MaxRuns < 1 || job.MaxRuns > tools.MaxScheduleMaxRuns || job.Runs < 0 {
			broken++
			changed = true
			continue
		}
		// buildJob always sets an expiry no later than now+MaxScheduleExpiry;
		// a saved job with no expiry or one beyond that window is broken.
		if job.ExpiresAt.IsZero() || job.ExpiresAt.After(now.Add(tools.MaxScheduleExpiry)) {
			broken++
			changed = true
			continue
		}
		if now.After(job.ExpiresAt) {
			expired++
			changed = true
			continue
		}
		if job.MaxRuns > 0 && job.Runs >= job.MaxRuns {
			expired++
			changed = true
			continue
		}

		switch job.Kind {
		case JobKindOnce:
			if !job.At.After(now) {
				// A reminder whose time passed while the session was
				// closed is stale: firing it on resume is wrong.
				missed++
				changed = true
				continue
			}
			job.Next = job.At
		case JobKindInterval:
			if job.Interval < tools.MinScheduleInterval {
				broken++
				changed = true
				continue
			}
			if job.Next.IsZero() {
				job.Next = now.Add(job.Interval)
			} else {
				job.Next = nextIntervalAfter(job.Next, job.Interval, now)
			}
			changed = true
		case JobKindCron:
			if err := ValidateCron(job.Cron); err != nil {
				broken++
				changed = true
				continue
			}
			next, err := NextCron(job.Cron, now)
			if err != nil {
				broken++
				changed = true
				continue
			}
			job.Next = next
			changed = true
		case JobKindSelfPaced:
			if !job.Next.After(now) {
				job.Next = now.Add(selfPacedRefireDelay)
				changed = true
			}
		}

		s.jobs[job.ID] = job
		s.order = append(s.order, job.ID)
		if seq, err := strconv.Atoi(job.ID); err == nil && seq > s.seq {
			s.seq = seq
		}
	}
	if file.Seq > s.seq {
		s.seq = file.Seq
	}

	if changed {
		if err := s.saveLocked(); err != nil {
			return []string{
				loadNotice(expired, missed, broken),
				"scheduled: could not save the loops: " + err.Error(),
			}
		}
	}
	if notice := loadNotice(expired, missed, broken); notice != "" {
		return []string{notice}
	}
	return nil
}

// loadNotice renders what the load dropped, or "" when nothing was dropped.
func loadNotice(expired, missed, broken int) string {
	parts := make([]string, 0, 3)
	if expired > 0 {
		parts = append(parts, fmt.Sprintf(
			"dropped %d expired %s", expired, pluralWord(expired, "loop", "loops")))
	}
	if missed > 0 {
		parts = append(parts, fmt.Sprintf(
			"dropped %d one-shot %s that passed while the session was closed",
			missed, pluralWord(missed, "reminder", "reminders")))
	}
	if broken > 0 {
		parts = append(parts, fmt.Sprintf(
			"dropped %d unreadable %s", broken, pluralWord(broken, "loop", "loops")))
	}
	if len(parts) == 0 {
		return ""
	}
	return "scheduled: " + strings.Join(parts, "; ")
}

// pluralWord picks the singular or plural form of a word.
func pluralWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// validJobKind reports whether kind is a kind the scheduler understands.
func validJobKind(kind JobKind) bool {
	switch kind {
	case JobKindInterval, JobKindOnce, JobKindCron, JobKindSelfPaced:
		return true
	}
	return false
}

// fireScheduled implements scheduleDriver: it runs a scheduled prompt
// through the same Run as every other turn.
//
// The permission checks, the approver, the hooks and the transcript are the
// ones of the session: a scheduled prompt is a turn of the session and never
// approves a call on its own. A failed run is a remark of the session; the
// scheduler counts it as a run so an always-failing loop still reaches its
// cap.
func (l *Loop) fireScheduled(ctx context.Context, prompt string) error {
	_, err := l.runAs(ctx, prompt, "scheduled")
	if err != nil && !errors.Is(err, errLoopBusy) {
		l.notice("scheduled run failed: " + err.Error())
	}
	return err
}

// busy implements scheduleDriver.
func (l *Loop) busy() bool {
	return l.running.Load()
}

// CloseScheduler stops the scheduler of the session and waits for a
// scheduled run in flight to return.
//
// The session calls it on close, before the background agents are canceled:
// a loop that outlived the session would keep calling the provider for a
// transcript that is already closed.
func (l *Loop) CloseScheduler() {
	if l.scheduler != nil {
		l.scheduler.Stop()
	}
}
