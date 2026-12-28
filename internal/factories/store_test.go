package factories

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

func TestTheStoreWritesAndReadsALedger(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	ledger := NewLedger("20261213-100000-abcd")
	run := activateForTest(t, ledger, testFactory(t), ModeExplicit, time.Now())
	RecordStep(run, 1, StepDone, "branch", time.Now())
	AddCandidate(ledger, &Candidate{ID: "coding", Scope: "code-style", Mode: ModeState, Rule: "state", Evidence: "x", At: time.Now()})

	if err := store.SaveLedger(ledger); err != nil {
		t.Fatalf("SaveLedger: %v", err)
	}

	loaded, ok, err := store.LoadLedger(ledger.SessionID)
	if err != nil || !ok {
		t.Fatalf("LoadLedger: %v, %v", ok, err)
	}
	if loaded.SessionID != ledger.SessionID || len(loaded.Runs) != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded.Runs["coding"].Steps[1].Status != StepDone {
		t.Errorf("the step did not survive: %+v", loaded.Runs["coding"].Steps)
	}
	if loaded.Runs["coding"].Factory.Body == "" {
		t.Error("the snapshot of the body did not survive")
	}
	if len(loaded.Candidates) != 1 {
		t.Errorf("candidates = %+v", loaded.Candidates)
	}
}

func TestTheStoreSkipsABrokenLedger(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	ledger := NewLedger("good")
	activateForTest(t, ledger, testFactory(t), ModeExplicit, time.Now())
	if err := store.SaveLedger(ledger); err != nil {
		t.Fatalf("SaveLedger: %v", err)
	}
	broken := filepath.Join(dir, ledgerDir, "broken.json")
	if err := os.WriteFile(broken, []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	ledgers, warnings := store.Ledgers()
	if len(ledgers) != 1 {
		t.Fatalf("ledgers = %d, want 1", len(ledgers))
	}
	if len(warnings) != 1 {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestTheTrustStoreKeysProjectsByTheirCanonicalPath(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	project := t.TempDir()
	key := workspace.DirectoryKey(project)
	if err := store.SaveTrust(map[string]map[string]string{
		key: {"coding": "hash"},
	}); err != nil {
		t.Fatalf("SaveTrust: %v", err)
	}

	loaded, err := store.LoadTrust()
	if err != nil {
		t.Fatalf("LoadTrust: %v", err)
	}
	if loaded[key]["coding"] != "hash" {
		t.Fatalf("loaded = %+v", loaded)
	}

	// The same directory spelled with a trailing separator is the same
	// project.
	spelled := project + string(filepath.Separator)
	if workspace.DirectoryKey(spelled) != key {
		t.Errorf("DirectoryKey(%q) = %q, want %q", spelled, workspace.DirectoryKey(spelled), key)
	}
}

func TestTheTrustStoreKeepsNothingWhenItCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, approvalFile), []byte("not json"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	store := NewStore(dir)
	trust, err := store.LoadTrust()
	if err == nil {
		t.Fatal("a broken trust store was read")
	}
	if len(trust) != 0 {
		t.Errorf("trust = %+v, want nothing", trust)
	}
	if !strings.Contains(err.Error(), "parse") {
		t.Errorf("error = %v", err)
	}
}

func TestTheReportGroupsByIdAndHash(t *testing.T) {
	first := NewLedger("one")
	run := activateForTest(t, first, testFactory(t), ModeExplicit, time.Now())
	SkipStep(run, 6, "not needed", time.Now())
	RecordStep(run, 7, StepAttested, "shown", time.Now())
	CloseRun(run, OutcomeComplete)

	second := NewLedger("two")
	other := activateForTest(t, second, testFactory(t), ModeIntent, time.Now())
	CloseRun(other, OutcomeIncomplete)

	report := BuildReport([]*Ledger{first, second})
	if report.Sessions != 2 || report.Runs != 2 {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Groups) != 1 {
		t.Fatalf("groups = %+v", report.Groups)
	}
	group := report.Groups[0]
	if group.Activations != 2 || group.Closed != 2 {
		t.Errorf("group = %+v", group)
	}
	if group.Modes[string(ModeExplicit)] != 1 || group.Modes[string(ModeIntent)] != 1 {
		t.Errorf("modes = %+v", group.Modes)
	}
	if group.Outcomes[string(OutcomeComplete)] != 1 || group.Outcomes[string(OutcomeIncomplete)] != 1 {
		t.Errorf("outcomes = %+v", group.Outcomes)
	}
	if group.Evidence.Skipped != 1 || group.Evidence.Attested != 1 {
		t.Errorf("evidence = %+v", group.Evidence)
	}
	if len(group.Missing) != 2 {
		t.Errorf("missing = %+v, want both closing steps of the incomplete run", group.Missing)
	}

	text := RenderReport(report, false)
	if !strings.Contains(text, "coding @") || !strings.Contains(text, "honesty:") {
		t.Errorf("report text = %q", text)
	}
	if json := RenderReport(report, true); !strings.HasPrefix(json, "{") {
		t.Errorf("json = %q", json)
	}
}
