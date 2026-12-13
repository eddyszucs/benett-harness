package factories

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testClock is a clock that moves forward on every reading, so the order of
// two activations is never a coin flip.
type testClock struct {
	at time.Time
}

func (c *testClock) now() time.Time {
	c.at = c.at.Add(10 * time.Millisecond)
	return c.at
}

// newEngine builds an engine over a temporary project and a temporary user
// library.
func newEngine(t *testing.T, edit func(*Options)) (*Engine, *testClock) {
	t.Helper()

	project := t.TempDir()
	global := t.TempDir()
	state := t.TempDir()

	writeFactoryFile(t, global, "coding", factoryWith(t, "coding", nil))

	clock := &testClock{at: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}
	opts := Options{
		SessionID:  "20261213-100000-abcd",
		WorkDir:    project,
		ProjectDir: filepath.Join(project, ".benett", "factories"),
		GlobalDir:  global,
		StateDir:   state,
		Now:        clock.now,
		Redact:     func(text string) string { return text },
	}
	if edit != nil {
		edit(&opts)
	}

	engine, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if engine == nil {
		t.Fatal("the engine is nil")
	}
	return engine, clock
}

func TestIntentStartsAFactoryAndTheBlockIsInjected(t *testing.T) {
	engine, _ := newEngine(t, nil)

	engine.HandlePrompt("Please fix the bug in the parser", "user")
	if !engine.HasActive() {
		t.Fatal("the prompt did not start a factory")
	}

	block, ok := engine.Injection()
	if !ok {
		t.Fatal("the injection is empty")
	}
	if !strings.Contains(block, `<factory id="coding"`) || !strings.Contains(block, `mode="intent"`) {
		t.Fatalf("the block does not carry the factory:\n%s", block)
	}
	if !strings.Contains(block, "Create or switch to a branch") {
		t.Error("the body is not in the block")
	}

	// The block is rendered again on the next call, in the same order.
	second, ok := engine.Injection()
	if !ok || !strings.Contains(second, `<factory id="coding"`) {
		t.Fatalf("the second call lost the factory:\n%s", second)
	}
}

func TestAPromptThatMatchesNothingStartsNothing(t *testing.T) {
	engine, _ := newEngine(t, nil)
	engine.HandlePrompt("write a haiku about the sea", "user")
	if engine.HasActive() {
		t.Fatal("an unrelated prompt started a factory")
	}
	if block, ok := engine.Injection(); ok {
		t.Fatalf("the block of an idle session is %q", block)
	}
}

func TestTheTextOfAFactoryCommandIsNotMatchedAgain(t *testing.T) {
	engine, _ := newEngine(t, nil)
	engine.HandlePrompt("Yes, run the factory coding job now", "factory")
	if engine.HasActive() {
		t.Fatal("the prompt of a command started a second factory")
	}
}

func TestAStateTriggerStartsAFactoryOnTheFirstEdit(t *testing.T) {
	engine, _ := newEngine(t, nil)
	project := engine.opts.WorkDir

	engine.Observe(Observed{
		Kind: KindTool, Phase: "before", Tool: "write_file", CallID: "call-1",
		Input: map[string]any{"path": filepath.Join(project, "src", "main.go")},
	})
	if !engine.HasActive() {
		t.Fatal("the edit of a source file did not start the factory")
	}

	run := engine.ledger.Runs["coding"]
	if run.Mode != ModeState {
		t.Errorf("mode = %q", run.Mode)
	}
	if !strings.Contains(run.Evidence.Detail, "src/main.go") {
		t.Errorf("the evidence does not name the file: %q", run.Evidence.Detail)
	}

	// The predicate fires once per session: the second edit does not
	// activate a second run, and the evidence stays the first one.
	engine.Observe(Observed{
		Kind: KindTool, Phase: "before", Tool: "write_file", CallID: "call-2",
		Input: map[string]any{"path": filepath.Join(project, "src", "other.go")},
	})
	if len(engine.ledger.Runs) != 1 {
		t.Fatalf("the second edit started a second run: %+v", engine.ledger.Runs)
	}
	if run.Mode != ModeState || run.Factory.ID != "coding" {
		t.Errorf("the run was replaced: %+v", run)
	}
}

func TestATriggerOfATakenScopeIsACandidate(t *testing.T) {
	engine, _ := newEngine(t, func(opts *Options) {
		writeFactoryFile(t, opts.GlobalDir, "publisher", factoryWith(t, "publisher", func(text string) string {
			text = strings.Replace(text, "scope: code-style", "scope: code-style", 1)
			return strings.Replace(text, `- phrases: ["fix the bug", "add a feature", "implement", "refactor"]`,
				`- phrases: ["implement"]`, 1)
		}))
	})

	engine.HandlePrompt("implement the fix", "user")
	live := 0
	for _, run := range engine.ledger.Runs {
		if run.State != RunClosed {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("live runs = %d, want 1", live)
	}
	if len(engine.ledger.Candidates) != 1 {
		t.Fatalf("candidates = %+v", engine.ledger.Candidates)
	}
}

func TestTheStopCheckSendsOneReminderAndThenClosesTheRun(t *testing.T) {
	engine, _ := newEngine(t, nil)

	result, err := engine.Command("/factory coding")
	if err != nil || result.Prompt == "" {
		t.Fatalf("the explicit load: %+v, %v", result, err)
	}

	engine.TurnStart()
	reminder, pending := engine.TurnEnd()
	if !pending {
		t.Fatal("an open closing step produced no reminder")
	}
	if !strings.Contains(reminder, "6 tests-green") || !strings.Contains(reminder, "7 diff-shown") {
		t.Fatalf("the reminder does not name the steps:\n%s", reminder)
	}
	if !strings.Contains(reminder, "(reminder 1 of at most 2)") {
		t.Errorf("the reminder does not count itself:\n%s", reminder)
	}

	// The tests run, and the model attests the diff.
	engine.Observe(Observed{Kind: KindResult, CallID: "shell-1", Command: "go test ./...", Exit: 0, Output: "ok"})
	if _, err := engine.Step("coding", 7, StepAttested, "diff shown"); err != nil {
		t.Fatalf("Step: %v", err)
	}

	engine.TurnStart()
	if _, pending := engine.TurnEnd(); pending {
		t.Fatal("a run whose steps are proven was reminded again")
	}

	run := engine.ledger.Runs["coding"]
	if run.State != RunClosed || run.Outcome != OutcomeComplete {
		t.Fatalf("the run = %+v", run)
	}
	if run.Steps[6].EvidenceKind != EvidenceObserved {
		t.Errorf("step 6 closed on %q, want observed evidence", run.Steps[6].EvidenceKind)
	}
}

func TestTheStopCheckIsSkippedAfterAnInterruptedTurn(t *testing.T) {
	engine, _ := newEngine(t, nil)
	if _, err := engine.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}

	engine.TurnStart()
	engine.TurnInterrupted()
	if _, pending := engine.TurnEnd(); pending {
		t.Fatal("an interrupted turn was reminded")
	}
	if engine.ledger.Interrupted {
		t.Error("the interruption was not consumed")
	}
}

func TestACompactionGivesTheBodyAgain(t *testing.T) {
	engine, _ := newEngine(t, nil)
	if _, err := engine.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	for i := 0; i < 4; i++ {
		engine.Injection()
	}
	block, _ := engine.Injection()
	if strings.Contains(block, "Make the smallest change that does the job.") {
		t.Fatal("the body is still injected after the digest window")
	}

	engine.MarkCompacted()
	block, _ = engine.Injection()
	if !strings.Contains(block, "Make the smallest change that does the job.") {
		t.Fatalf("the compaction did not bring the body back:\n%s", block)
	}
}

func TestTheFactoryToolsReadAndRecordTheRun(t *testing.T) {
	engine, _ := newEngine(t, nil)
	if engine.HasActive() {
		t.Fatal("a tool is offered with no active factory")
	}

	if _, err := engine.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	if !engine.HasActive() {
		t.Fatal("the tool is not offered with an active factory")
	}

	shown, err := engine.Show("")
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if !strings.Contains(shown, "## Closing step checks") || !strings.Contains(shown, "tests-green") {
		t.Errorf("Show = %q", shown)
	}

	brief, err := engine.Brief("coding")
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if !strings.Contains(brief, "Delegation brief for coding") || !strings.Contains(brief, "verify shell.result") {
		t.Errorf("Brief = %q", brief)
	}

	if _, err := engine.Step("", 1, StepDone, "branch created"); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if _, err := engine.Step("coding", 99, StepDone, ""); err == nil {
		t.Error("a step that does not exist was accepted")
	}

	// A second active factory makes the id mandatory.
	if _, err := engine.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	publisher := factoryWith(t, "publisher", func(text string) string {
		return strings.Replace(text, "scope: code-style", "scope: vcs-publish", 1)
	})
	writeFactoryFile(t, engine.opts.GlobalDir, "publisher", publisher)
	engine.reloadRegistry()
	if _, err := engine.Command("/factory publisher"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	if _, err := engine.Step("", 1, StepDone, ""); err == nil || !strings.Contains(err.Error(), "more than one factory") {
		t.Fatalf("a missing id was guessed: %v", err)
	}
}

func TestTheCommandsAnswerFromTheLedger(t *testing.T) {
	engine, _ := newEngine(t, nil)

	list := mustCommand(t, engine, "/factory list")
	if !strings.Contains(list, "coding") || !strings.Contains(list, "global:") {
		t.Errorf("list = %q", list)
	}

	if _, err := engine.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}

	status := mustCommand(t, engine, "/factory status")
	if !strings.Contains(status, "coding") || !strings.Contains(status, "mode=explicit") {
		t.Errorf("status = %q", status)
	}

	why := mustCommand(t, engine, "/factory why")
	if !strings.Contains(why, "injected by explicit") || !strings.Contains(why, "engaged by: explicit load") {
		t.Errorf("why = %q", why)
	}

	check := mustCommand(t, engine, "/factory check")
	if !strings.Contains(check, "Intent matcher dry run") {
		t.Errorf("check = %q", check)
	}

	skip := mustCommand(t, engine, "/factory skip 6 --reason the suite is broken on main")
	if !strings.Contains(skip, "as not required") {
		t.Errorf("skip = %q", skip)
	}

	off := mustCommand(t, engine, "/factory off")
	if !strings.Contains(off, "Closed coding as abandoned") {
		t.Errorf("off = %q", off)
	}
	if engine.ledger.Runs["coding"].Outcome != OutcomeAbandoned {
		t.Error("the run was not abandoned")
	}

	unknown := mustCommand(t, engine, "/factory codign")
	if !strings.Contains(unknown, "Unknown factory") || !strings.Contains(unknown, "Closest: coding") {
		t.Errorf("an unknown id does not suggest the nearest: %q", unknown)
	}
}

func mustCommand(t *testing.T, engine *Engine, command string) string {
	t.Helper()
	result, err := engine.Command(command)
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	if result.Prompt != "" {
		t.Fatalf("%s became a prompt: %q", command, result.Prompt)
	}
	return result.Output
}

func TestAProjectFactoryIsUntrustedUntilItIsApproved(t *testing.T) {
	project := t.TempDir()
	writeFactoryFile(t, filepath.Join(project, ".benett", "factories"), "local",
		factoryWith(t, "local", func(text string) string {
			return strings.Replace(text, "scope: code-style", "scope: local-job", 1)
		}))

	engine, err := New(Options{
		SessionID:      "s1",
		WorkDir:        project,
		ProjectDir:     filepath.Join(project, ".benett", "factories"),
		GlobalDir:      t.TempDir(),
		StateDir:       t.TempDir(),
		TrustedProject: true,
		Log:            func(level, message string) {},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	loaded, err := engine.Command("/factory local")
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if !strings.Contains(loaded.Output, "has not been approved") || !strings.Contains(loaded.Output, "/factory approve local") {
		t.Fatalf("an untrusted factory was loaded: %+v", loaded)
	}
	if engine.HasActive() {
		t.Fatal("an untrusted factory is active")
	}

	// Intent never reaches it either.
	engine.HandlePrompt("fix the bug", "user")
	if engine.HasActive() {
		t.Fatal("an untrusted factory was injected by intent")
	}

	approved := mustCommand(t, engine, "/factory approve local")
	if !strings.Contains(approved, "Approved") {
		t.Fatalf("approve = %q", approved)
	}
	if block, _ := engine.Command("/factory local"); block.Prompt == "" {
		t.Fatalf("an approved factory did not load: %+v", block)
	}

	revoked := mustCommand(t, engine, "/factory revoke local")
	if !strings.Contains(revoked, "Revoked") {
		t.Fatalf("revoke = %q", revoked)
	}
	factory, _ := engine.Registry().Get("local")
	if factory.Trusted {
		t.Error("a revoked factory is still trusted")
	}
}

func TestALedgerSurvivesTheSessionAndTheReportReadsIt(t *testing.T) {
	state := t.TempDir()
	global := t.TempDir()
	writeFactoryFile(t, global, "coding", factoryWith(t, "coding", nil))

	build := func(sessionID string) *Engine {
		engine, err := New(Options{
			SessionID: sessionID,
			WorkDir:   t.TempDir(),
			GlobalDir: global,
			StateDir:  state,
			Log:       func(level, message string) {},
			Redact:    func(text string) string { return text },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		return engine
	}

	first := build("session-one")
	if _, err := first.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	first.Command("/factory skip 6 --reason the suite is broken on main")
	first.Step("coding", 7, StepAttested, "diff shown")
	first.TurnStart()
	first.TurnEnd()
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second := build("session-two")
	if _, err := second.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	second.Close()

	report := second.Report(false)
	if !strings.Contains(report, "coding @") || !strings.Contains(report, "activations: 2") {
		t.Errorf("the report does not read both sessions:\n%s", report)
	}
	if !strings.Contains(report, "complete 1") {
		t.Errorf("the report does not summarize the outcomes:\n%s", report)
	}

	// A resumed session reads its own ledger back.
	resumed := build("session-one")
	status := mustCommand(t, resumed, "/factory status")
	if !strings.Contains(status, "coding") || strings.Contains(status, "No factory is active") {
		t.Fatalf("the ledger of the session did not come back:\n%s", status)
	}
}

func TestTheTraceIsExportedAsAFixture(t *testing.T) {
	engine, _ := newEngine(t, nil)
	if _, err := engine.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	engine.Observe(Observed{Kind: KindTool, Phase: "before", Tool: "read_file", CallID: "c1",
		Input: map[string]any{"path": "src/main.go"}})

	output, err := engine.ExportTrace("")
	if err != nil {
		t.Fatalf("ExportTrace: %v", err)
	}
	if !strings.Contains(output, "Wrote") {
		t.Fatalf("ExportTrace = %q", output)
	}

	path := filepath.Join(engine.opts.WorkDir, ".benett", "factories", ".traces", engine.ledger.SessionID+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the trace: %v", err)
	}
	events, errs := ParseTraceJSONL(string(data))
	if len(errs) > 0 {
		t.Fatalf("the trace does not parse: %v", errs)
	}
	if len(events) == 0 {
		t.Fatal("the trace is empty")
	}
}

func TestADelegatedObservationIsEvidenceWithNoTrigger(t *testing.T) {
	engine, _ := newEngine(t, nil)
	if _, err := engine.Command("/factory coding"); err != nil {
		t.Fatalf("Command: %v", err)
	}
	run := engine.ledger.Runs["coding"]
	RecordStep(run, 7, StepAttested, "shown", time.Now())

	// The child edits a source file: it never starts a factory of its own,
	// and its work counts for the parent's closing check.
	engine.ObserveDelegated(Observed{
		Kind: KindResult, CallID: "child-1", Command: "go test ./...", Exit: 0, Output: "ok",
		ChildSession: "child-session",
	})
	if len(engine.ledger.Runs) != 1 {
		t.Fatalf("a delegated event started a factory: %+v", engine.ledger.Runs)
	}

	engine.TurnStart()
	if _, pending := engine.TurnEnd(); pending {
		t.Fatal("the delegated evidence did not close the parent's step")
	}
	if engine.ledger.Runs["coding"].Outcome != OutcomeComplete {
		t.Errorf("outcome = %q", engine.ledger.Runs["coding"].Outcome)
	}
}

func TestADisabledEngineIsNil(t *testing.T) {
	engine, err := New(Options{Disabled: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if engine != nil {
		t.Fatal("a disabled session has an engine")
	}
	// Every method tolerates the nil engine.
	engine.HandlePrompt("fix", "user")
	engine.TurnStart()
	engine.Observe(Observed{Kind: KindTool})
	if _, ok := engine.Injection(); ok {
		t.Error("a nil engine injected something")
	}
	if engine.HasActive() {
		t.Error("a nil engine has an active factory")
	}
	if err := engine.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}
