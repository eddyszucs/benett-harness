package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// fakeScheduleDriver records what the scheduler fired and said.
type fakeScheduleDriver struct {
	mu       sync.Mutex
	busyFlag bool
	fired    []string
	notices  []string
	err      error
}

func (d *fakeScheduleDriver) fireScheduled(_ context.Context, prompt string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fired = append(d.fired, prompt)
	return d.err
}

func (d *fakeScheduleDriver) busy() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.busyFlag
}

func (d *fakeScheduleDriver) notice(text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notices = append(d.notices, text)
}

func (d *fakeScheduleDriver) setBusy(busy bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.busyFlag = busy
}

func (d *fakeScheduleDriver) firedPrompts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.fired...)
}

func (d *fakeScheduleDriver) noticeTexts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.notices...)
}

// testScheduler returns a scheduler over a fake driver and a clock the test
// moves by hand.
func testScheduler(t *testing.T, now *time.Time, driver *fakeScheduleDriver) *Scheduler {
	t.Helper()
	s := &Scheduler{
		driver:  driver,
		skipped: map[string]bool{},
		now:     func() time.Time { return *now },
	}
	return s
}

// hasNotice reports whether one of the notices carries want.
func hasNotice(notices []string, want string) bool {
	for _, notice := range notices {
		if strings.Contains(notice, want) {
			return true
		}
	}
	return false
}

// createAt creates a job through the controller API and fails the test on
// error.
func createAt(t *testing.T, s *Scheduler, spec tools.ScheduleSpec) tools.ScheduleInfo {
	t.Helper()
	info, err := s.CreateSchedule(spec)
	if err != nil {
		t.Fatalf("CreateSchedule(%+v): %v", spec, err)
	}
	return info
}

// findJob returns the listed job with the given id.
func findJob(s *Scheduler, id string) (tools.ScheduleInfo, bool) {
	for _, info := range s.ListSchedules() {
		if info.ID == id {
			return info, true
		}
	}
	return tools.ScheduleInfo{}, false
}

func TestSchedulerFiresAnIntervalJobAnchored(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &now, driver)

	info := createAt(t, s, tools.ScheduleSpec{Kind: "interval", Prompt: "check the deploy", Interval: 5 * time.Minute})
	if info.ID != "1" {
		t.Fatalf("id = %q, want 1", info.ID)
	}
	if !info.Next.Equal(now.Add(5 * time.Minute)) {
		t.Errorf("next = %s, want %s", info.Next, now.Add(5*time.Minute))
	}

	// Not due yet: nothing fires.
	now = now.Add(4*time.Minute + 59*time.Second)
	s.tick()
	s.Stop()
	if got := driver.firedPrompts(); len(got) != 0 {
		t.Fatalf("fired %v before the interval elapsed", got)
	}

	// Due: it fires once with the scheduled prefix.
	now = now.Add(time.Second)
	s.tick()
	s.Stop()

	fired := driver.firedPrompts()
	if len(fired) != 1 || fired[0] != "[scheduled 1] check the deploy" {
		t.Fatalf("fired = %v, want one [scheduled 1] prompt", fired)
	}
	job, ok := findJob(s, "1")
	if !ok {
		t.Fatal("the interval loop disappeared after firing")
	}
	if job.Runs != 1 {
		t.Errorf("runs = %d, want 1", job.Runs)
	}
	if want := now.Add(5 * time.Minute); !job.Next.Equal(want) {
		t.Errorf("next = %s, want %s (anchored to the slot that fired)", job.Next, want)
	}

	// A second fire advances the run count and the slot again.
	now = now.Add(5 * time.Minute)
	s.tick()
	s.Stop()
	job, _ = findJob(s, "1")
	if job.Runs != 2 {
		t.Errorf("runs = %d, want 2", job.Runs)
	}
}

func TestSchedulerFiresAOneShotAndDeletesIt(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &now, driver)

	at := now.Add(time.Minute)
	info := createAt(t, s, tools.ScheduleSpec{Kind: "once", Prompt: "stretch", At: at})
	if !info.Next.Equal(at) {
		t.Errorf("next = %s, want %s", info.Next, at)
	}
	if info.MaxRuns != 1 {
		t.Errorf("max runs = %d, want 1 for a one-shot", info.MaxRuns)
	}

	now = at
	s.tick()
	s.Stop()

	if fired := driver.firedPrompts(); len(fired) != 1 || fired[0] != "[scheduled 1] stretch" {
		t.Fatalf("fired = %v, want the one-shot prompt", fired)
	}
	if _, ok := findJob(s, "1"); ok {
		t.Error("the one-shot loop still exists after firing")
	}
}

func TestSchedulerStopsAfterMaxRuns(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &now, driver)

	createAt(t, s, tools.ScheduleSpec{
		Kind:     "interval",
		Prompt:   "poll",
		Interval: 5 * time.Second,
		MaxRuns:  2,
	})

	now = now.Add(5 * time.Second)
	s.tick()
	s.Stop()
	if job, ok := findJob(s, "1"); !ok || job.Runs != 1 {
		t.Fatalf("after the first run: job = %+v, exists = %v, want runs 1", job, ok)
	}

	now = now.Add(5 * time.Second)
	s.tick()
	s.Stop()

	if _, ok := findJob(s, "1"); ok {
		t.Error("the loop still exists after its last run")
	}
	if got := driver.firedPrompts(); len(got) != 2 {
		t.Errorf("fired %d times, want 2", len(got))
	}
	if !hasNotice(driver.noticeTexts(), "loop 1 finished after 2 runs") {
		t.Errorf("notices = %v, want the finished notice", driver.noticeTexts())
	}
}

func TestSchedulerDropsAnExpiredJob(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &now, driver)

	createAt(t, s, tools.ScheduleSpec{Kind: "interval", Prompt: "poll", Interval: 5 * time.Minute})

	now = now.Add(31 * 24 * time.Hour)
	s.tick()
	s.Stop()

	if _, ok := findJob(s, "1"); ok {
		t.Error("the expired loop still exists")
	}
	if got := driver.firedPrompts(); len(got) != 0 {
		t.Errorf("an expired loop fired: %v", got)
	}
	if !hasNotice(driver.noticeTexts(), "scheduled 1 expired") {
		t.Errorf("notices = %v, want the expiry notice", driver.noticeTexts())
	}
}

func TestSchedulerSkipsWhenTheLoopIsBusy(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{busyFlag: true}
	s := testScheduler(t, &now, driver)

	createAt(t, s, tools.ScheduleSpec{Kind: "interval", Prompt: "poll", Interval: 5 * time.Minute})

	now = now.Add(5 * time.Minute)
	s.tick()
	s.Stop()

	if got := driver.firedPrompts(); len(got) != 0 {
		t.Fatalf("fired %v while the loop was busy", got)
	}
	job, ok := findJob(s, "1")
	if !ok {
		t.Fatal("the skipped loop was deleted")
	}
	if job.Runs != 0 {
		t.Errorf("runs = %d, want 0: a skipped fire is not a run", job.Runs)
	}
	if want := now.Add(5 * time.Minute); !job.Next.Equal(want) {
		t.Errorf("next = %s, want %s: the skipped slot moves on", job.Next, want)
	}
	if !hasNotice(driver.noticeTexts(), "scheduled 1 skipped: session busy") {
		t.Errorf("notices = %v, want the busy notice", driver.noticeTexts())
	}

	// Still busy and due again: the skip is reported once per streak.
	now = now.Add(5 * time.Minute)
	s.tick()
	s.Stop()
	count := 0
	for _, notice := range driver.noticeTexts() {
		if strings.Contains(notice, "scheduled 1 skipped: session busy") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("the busy notice appeared %d times, want once per skip streak", count)
	}

	// Free again: the next slot fires.
	driver.setBusy(false)
	now = now.Add(5 * time.Minute)
	s.tick()
	s.Stop()
	if got := driver.firedPrompts(); len(got) != 1 {
		t.Fatalf("fired %v after the loop became free, want the loop", got)
	}
	if job, _ := findJob(s, "1"); job.Runs != 1 {
		t.Errorf("runs = %d, want 1", job.Runs)
	}
}

func TestSchedulerDropsASkippedOneShot(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{busyFlag: true}
	s := testScheduler(t, &now, driver)

	at := now.Add(time.Minute)
	createAt(t, s, tools.ScheduleSpec{Kind: "once", Prompt: "stretch", At: at})

	now = at
	s.tick()
	s.Stop()

	if _, ok := findJob(s, "1"); ok {
		t.Error("a one-shot skipped while busy was kept: skipped fires are lost, not queued")
	}
	if !hasNotice(driver.noticeTexts(), "scheduled 1 skipped: session busy") {
		t.Errorf("notices = %v, want the busy notice", driver.noticeTexts())
	}
}

func TestSchedulerSelfPacedRefiresAfterTheDelayAndStopsOnMarkDone(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &now, driver)

	info := createAt(t, s, tools.ScheduleSpec{Kind: "selfpaced", Prompt: "wait for CI"})
	if info.Runs != 0 || info.MaxRuns != tools.DefaultScheduleMaxRuns {
		t.Errorf("info = %+v, want 0 runs and the default cap", info)
	}
	if want := now.Add(selfPacedRefireDelay); !info.Next.Equal(want) {
		t.Errorf("next = %s, want %s", info.Next, want)
	}

	now = now.Add(selfPacedRefireDelay - time.Second)
	s.tick()
	s.Stop()
	if got := driver.firedPrompts(); len(got) != 0 {
		t.Fatalf("fired %v before the delay", got)
	}

	now = now.Add(time.Second)
	s.tick()
	s.Stop()
	if got := driver.firedPrompts(); len(got) != 1 {
		t.Fatalf("fired %v, want once", got)
	}
	job, _ := findJob(s, "1")
	if want := now.Add(selfPacedRefireDelay); !job.Next.Equal(want) {
		t.Errorf("next after the run = %s, want %s (the delay from the completion)", job.Next, want)
	}

	if err := s.MarkScheduleDone("1"); err != nil {
		t.Fatalf("MarkScheduleDone: %v", err)
	}
	if _, ok := findJob(s, "1"); ok {
		t.Fatal("the loop still exists after MarkScheduleDone")
	}

	now = now.Add(5 * selfPacedRefireDelay)
	s.tick()
	s.Stop()
	if got := driver.firedPrompts(); len(got) != 1 {
		t.Errorf("fired %v after mark done, want the earlier run only", got)
	}
}

func TestSchedulerPersistenceRoundTrip(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "schedules", "session-1.json")
	now := t0
	driver := &fakeScheduleDriver{}
	s := &Scheduler{PersistPath: path, driver: driver, skipped: map[string]bool{}, now: func() time.Time { return now }}

	createAt(t, s, tools.ScheduleSpec{Kind: "interval", Prompt: "every five", Interval: 5 * time.Minute})
	createAt(t, s, tools.ScheduleSpec{Kind: "cron", Prompt: "morning", Cron: "0 9 * * *"})
	createAt(t, s, tools.ScheduleSpec{Kind: "once", Prompt: "reminder", At: t0.Add(time.Hour)})
	createAt(t, s, tools.ScheduleSpec{Kind: "selfpaced", Prompt: "until done"})
	createAt(t, s, tools.ScheduleSpec{Kind: "interval", Prompt: "short lived", Interval: 5 * time.Minute, ExpiresIn: 2 * time.Hour})

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the saved schedules: %v", err)
	}
	// Windows does not carry POSIX permissions: the mode of a file is
	// 0666 whatever mode it was created with.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("mode of the schedule file = %v, want 0600", perm)
		}
	}

	// The session is closed for three hours: the once reminder passed
	// while away, the short-lived loop expired, and the others survive
	// with their next run computed from the new now.
	now = t0.Add(3 * time.Hour)
	driver2 := &fakeScheduleDriver{}
	s2 := &Scheduler{PersistPath: path, driver: driver2, now: func() time.Time { return now }}
	s2.Start(context.Background())
	s2.Stop()

	infos := s2.ListSchedules()
	if len(infos) != 3 {
		t.Fatalf("loaded %d loops, want 3: %+v", len(infos), infos)
	}
	notices := driver2.noticeTexts()
	if !hasNotice(notices, "dropped 1 expired loop") {
		t.Errorf("notices = %v, want the expired loop counted", notices)
	}
	if !hasNotice(notices, "dropped 1 one-shot reminder that passed while the session was closed") {
		t.Errorf("notices = %v, want the stale reminder counted", notices)
	}

	interval, ok := findJob(s2, "1")
	if !ok {
		t.Fatal("the interval loop did not survive")
	}
	if want := now.Add(5 * time.Minute); !interval.Next.Equal(want) {
		t.Errorf("interval next = %s, want %s (anchored past now)", interval.Next, want)
	}
	if _, ok := findJob(s2, "3"); ok {
		t.Error("the stale one-shot reminder survived the load")
	}
	cron, ok := findJob(s2, "2")
	if !ok {
		t.Fatal("the cron loop did not survive")
	}
	wantCron := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	for !wantCron.After(now) {
		wantCron = wantCron.Add(24 * time.Hour)
	}
	if !cron.Next.Equal(wantCron) {
		t.Errorf("cron next = %s, want %s", cron.Next, wantCron)
	}
	self, ok := findJob(s2, "4")
	if !ok {
		t.Fatal("the self-paced loop did not survive")
	}
	if want := now.Add(selfPacedRefireDelay); !self.Next.Equal(want) {
		t.Errorf("self-paced next = %s, want %s", self.Next, want)
	}

	// The id sequence continues after the loaded ids.
	next := createAt(t, s2, tools.ScheduleSpec{Kind: "interval", Prompt: "after resume", Interval: time.Minute})
	if next.ID != "6" {
		t.Errorf("the id after resume = %q, want 6", next.ID)
	}
}

func TestSchedulerCapsTheJobsOfASession(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &now, driver)

	for i := 0; i < maxScheduleJobs; i++ {
		if _, err := s.CreateSchedule(tools.ScheduleSpec{
			Kind:     "interval",
			Prompt:   fmt.Sprintf("ping %d", i),
			Interval: time.Minute,
		}); err != nil {
			t.Fatalf("create loop %d: %v", i+1, err)
		}
	}
	_, err := s.CreateSchedule(tools.ScheduleSpec{Kind: "interval", Prompt: "one too many", Interval: time.Minute})
	if err == nil {
		t.Fatal("the 101st loop was accepted")
	}
	if !strings.Contains(err.Error(), "100") {
		t.Errorf("the error %q does not name the cap", err)
	}
}

func TestSchedulerCreateValidation(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	fixed := now
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &fixed, driver)

	cases := []struct {
		name string
		spec tools.ScheduleSpec
		want string
	}{
		{
			name: "an unknown kind",
			spec: tools.ScheduleSpec{Kind: "hourly", Prompt: "x"},
			want: "unknown kind",
		},
		{
			name: "no prompt",
			spec: tools.ScheduleSpec{Kind: "interval", Prompt: "  ", Interval: time.Minute},
			want: "prompt",
		},
		{
			name: "an interval below the floor",
			spec: tools.ScheduleSpec{Kind: "interval", Prompt: "x", Interval: time.Second},
			want: "too short",
		},
		{
			name: "an invalid cron",
			spec: tools.ScheduleSpec{Kind: "cron", Prompt: "x", Cron: "61 * * * *"},
			want: "minute",
		},
		{
			name: "a one-shot without a time",
			spec: tools.ScheduleSpec{Kind: "once", Prompt: "x"},
			want: "needs the time",
		},
		{
			name: "a one-shot in the past",
			spec: tools.ScheduleSpec{Kind: "once", Prompt: "x", At: now.Add(-time.Minute)},
			want: "past",
		},
		{
			name: "a one-shot beyond the expiry",
			spec: tools.ScheduleSpec{Kind: "once", Prompt: "x", At: now.Add(31 * 24 * time.Hour)},
			want: "after the expiry",
		},
		{
			name: "max runs below one",
			spec: tools.ScheduleSpec{Kind: "interval", Prompt: "x", Interval: time.Minute, MaxRuns: -1},
			want: "max_runs",
		},
		{
			name: "max runs above the cap",
			spec: tools.ScheduleSpec{Kind: "interval", Prompt: "x", Interval: time.Minute, MaxRuns: 1001},
			want: "max_runs",
		},
		{
			name: "an expiry above the cap",
			spec: tools.ScheduleSpec{Kind: "interval", Prompt: "x", Interval: time.Minute, ExpiresIn: 31 * 24 * time.Hour},
			want: "expires_in",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.CreateSchedule(tc.spec)
			if err == nil {
				t.Fatalf("the spec %+v was accepted", tc.spec)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
	if len(s.ListSchedules()) != 0 {
		t.Errorf("a refused spec still created %d loops", len(s.ListSchedules()))
	}
}

func TestSchedulerStopIsIdempotentAndEndsTheTicker(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := testScheduler(t, &now, driver)

	s.Start(context.Background())
	if !s.Running() {
		t.Fatal("the scheduler is not running after Start")
	}

	done := make(chan struct{})
	go func() {
		s.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop did not return: the tick goroutine is still running")
	}
	if s.Running() {
		t.Error("the scheduler still reports running after Stop")
	}
	s.Stop() // idempotent
}

func TestSchedulerLoadDropsTamperedJobs(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "schedules.json")
	base := func(id string) *Job {
		return &Job{
			ID:        id,
			Kind:      JobKindInterval,
			Prompt:    "poll",
			Interval:  5 * time.Minute,
			Next:      now.Add(5 * time.Minute),
			MaxRuns:   100,
			ExpiresAt: now.Add(time.Hour),
			CreatedAt: now,
		}
	}
	hugeRuns := base("1")
	hugeRuns.MaxRuns = tools.MaxScheduleMaxRuns + 1
	tinyInterval := base("2")
	tinyInterval.Interval = time.Nanosecond
	farExpiry := base("3")
	farExpiry.ExpiresAt = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	negativeRuns := base("4")
	negativeRuns.Runs = -1
	noExpiry := base("5")
	noExpiry.ExpiresAt = time.Time{}

	data, err := json.MarshalIndent(scheduleFile{
		Seq:  5,
		Jobs: []*Job{hugeRuns, tinyInterval, farExpiry, negativeRuns, noExpiry},
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal the tampered schedules: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write the tampered schedules: %v", err)
	}

	driver := &fakeScheduleDriver{}
	s := &Scheduler{PersistPath: path, driver: driver, now: func() time.Time { return now }}
	s.Start(context.Background())
	s.Stop()

	if infos := s.ListSchedules(); len(infos) != 0 {
		t.Errorf("loaded %d tampered loops, want none: %+v", len(infos), infos)
	}
	if !hasNotice(driver.noticeTexts(), "dropped 5 unreadable loops") {
		t.Errorf("notices = %v, want the 5 broken loops counted", driver.noticeTexts())
	}
}

func TestSchedulerLoadAdvancesAnOldIntervalArithmetically(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "schedules.json")
	oldNext := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

	data, err := json.MarshalIndent(scheduleFile{
		Seq: 1,
		Jobs: []*Job{{
			ID:        "1",
			Kind:      JobKindInterval,
			Prompt:    "old loop",
			Interval:  tools.MinScheduleInterval,
			Next:      oldNext,
			MaxRuns:   10,
			ExpiresAt: now.Add(time.Hour),
			CreatedAt: oldNext,
		}},
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal the old schedules: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write the old schedules: %v", err)
	}

	driver := &fakeScheduleDriver{}
	s := &Scheduler{PersistPath: path, driver: driver, now: func() time.Time { return now }}
	start := time.Now()
	s.Start(context.Background())
	s.Stop()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("loading an old interval took %s, want it to complete instantly", elapsed)
	}

	job, ok := findJob(s, "1")
	if !ok {
		t.Fatal("the interval loop did not load")
	}
	if !job.Next.After(now) || job.Next.After(now.Add(tools.MinScheduleInterval)) {
		t.Errorf("next = %s, want it in (now, now+interval]", job.Next)
	}
}

func TestSchedulerLoadKeepsAFileItCannotReadOutOfTheWay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	driver := &fakeScheduleDriver{}
	s := &Scheduler{PersistPath: path, driver: driver, now: func() time.Time { return now }}

	s.Start(context.Background())
	s.Stop()

	if len(s.ListSchedules()) != 0 {
		t.Errorf("a broken file loaded %d loops", len(s.ListSchedules()))
	}
	if !hasNotice(driver.noticeTexts(), "could not read the saved loops") {
		t.Errorf("notices = %v, want the unreadable-file notice", driver.noticeTexts())
	}
}
