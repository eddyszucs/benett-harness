package factories

import (
	"strings"
	"testing"
)

// Engine lifecycle seams the audit flagged: the nil engine (feature
// off), Enabled/Warnings/Factories accessors, approvals and trust,
// ledger persistence, close idempotence, and the empty-trace export.

func TestNilEngineIsOff(t *testing.T) {
	engine, err := New(Options{Disabled: true})
	if err != nil || engine != nil {
		t.Fatalf("New(Disabled) = %v, %v, want nil, nil", engine, err)
	}
	var nilEngine *Engine
	if nilEngine.Enabled() {
		t.Error("nil engine Enabled, want false")
	}
	if nilEngine.Warnings() != nil || nilEngine.Factories() != nil || nilEngine.Registry() != nil {
		t.Error("nil engine accessors must return nil")
	}
	if nilEngine.HasActive() {
		t.Error("nil engine HasActive, want false")
	}
	if got := nilEngine.Trust("coding"); got != "" {
		t.Errorf("nil engine Trust = %q, want empty", got)
	}
	if err := nilEngine.Close(); err != nil {
		t.Errorf("nil engine Close = %v, want nil", err)
	}
	if _, err := nilEngine.ExportTrace(""); err == nil {
		t.Error("nil engine ExportTrace succeeded, want error")
	}
	if got := nilEngine.Report(false); got != "" {
		t.Errorf("nil engine Report = %q, want empty", got)
	}
}

func TestEngineAccessorsAndApprovals(t *testing.T) {
	engine, _ := newEngine(t, nil)
	if !engine.Enabled() {
		t.Fatal("engine not enabled")
	}
	factories := engine.Factories()
	found := false
	for _, f := range factories {
		if f.ID == "coding" {
			found = true
		}
	}
	if !found {
		t.Errorf("Factories() = %v, want coding present", factories)
	}
	if engine.Trust("coding") != "" {
		t.Errorf("Trust before approval = %q, want empty", engine.Trust("coding"))
	}
	if got := engine.approvals(); len(got) != 0 {
		t.Errorf("approvals before any trust = %v, want empty", got)
	}

	// approvals() is keyed by the canonical project directory.
	engine.trust[engine.projectKey] = map[string]string{"coding": "abc123"}
	if got := engine.Trust("coding"); got != "abc123" {
		t.Errorf("Trust after approval = %q, want abc123", got)
	}
	if got := engine.approvals()["coding"]; got != "abc123" {
		t.Errorf("approvals()[coding] = %q, want abc123", got)
	}
	// A nil trust map reads as no approvals.
	engine.trust = nil
	if got := engine.Trust("coding"); got != "" {
		t.Errorf("Trust with nil map = %q, want empty", got)
	}
}

func TestEnginePersistCloseAndReport(t *testing.T) {
	engine, _ := newEngine(t, nil)
	engine.HandlePrompt("Please fix the bug in the parser", "user")
	if !engine.HasActive() {
		t.Fatal("prompt did not activate the factory")
	}
	engine.persist()

	// The persisted ledger reloads under the same session id.
	loaded, ok, err := engine.store.LoadLedger(engine.ledger.SessionID)
	if err != nil || !ok {
		t.Fatalf("LoadLedger after persist: ok=%v err=%v", ok, err)
	}
	if _, present := loaded.Runs["coding"]; !present {
		t.Errorf("persisted ledger runs = %v, want coding", loaded.Runs)
	}

	// persist with no state dir is a no-op, not a panic.
	noState, _ := newEngine(t, func(o *Options) { o.StateDir = "" })
	noState.persist()

	report := engine.Report(false)
	if !strings.Contains(report, "coding") {
		t.Errorf("Report does not mention the run:\n%s", report)
	}

	if err := engine.Close(); err != nil {
		t.Errorf("Close = %v, want nil", err)
	}
	if err := engine.Close(); err != nil {
		t.Errorf("second Close = %v, want nil (idempotent)", err)
	}
}

func TestEngineExportTraceEmpty(t *testing.T) {
	engine, _ := newEngine(t, nil)
	message, err := engine.ExportTrace("")
	if err != nil {
		t.Fatalf("ExportTrace empty: %v", err)
	}
	if !strings.Contains(message, "No trace in this session yet") {
		t.Errorf("ExportTrace empty message = %q", message)
	}
	// After a prompt the trace has events and exports for real.
	engine.HandlePrompt("Please fix the bug in the parser", "user")
	message, err = engine.ExportTrace("")
	if err != nil {
		t.Fatalf("ExportTrace after prompt: %v", err)
	}
	if !strings.Contains(message, "Wrote") {
		t.Errorf("ExportTrace message = %q, want a Wrote report", message)
	}
}
