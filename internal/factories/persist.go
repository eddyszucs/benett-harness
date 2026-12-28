package factories

import (
	"fmt"
	"os"
	"path/filepath"
)

// persist writes the ledger when the session has a store.
//
// A session that cannot write its ledger is still a session: the failure is
// a warning, not a stopped run, because the state lives in memory and the
// model did nothing wrong.
func (e *Engine) persist() {
	if e.opts.StateDir == "" || e.ledger == nil {
		return
	}
	if err := e.store.SaveLedger(e.ledger); err != nil {
		e.warnings = append(e.warnings, err)
	}
}

// approvals returns the approvals of this project.
func (e *Engine) approvals() map[string]string {
	if e.trust == nil {
		return map[string]string{}
	}
	return e.trust[e.projectKey]
}

// closeSession marks the engine closed.
//
// The ledger is written one last time: a session that ends keeps the record
// of the factories it ran, which is what /factory report reads.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.opts.StateDir == "" {
		return nil
	}
	return e.store.SaveLedger(e.ledger)
}

// ExportTrace writes the trace of the session as JSONL.
func (e *Engine) ExportTrace(target string) (string, error) {
	if e == nil {
		return "", fmt.Errorf("the session has no factory")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exportTraceLocked(target)
}

// exportTraceLocked is ExportTrace without the lock.
func (e *Engine) exportTraceLocked(target string) (string, error) {
	events := e.trace.Events()
	sessionID := e.ledger.SessionID
	workDir := e.opts.WorkDir

	if len(events) == 0 {
		return "No trace in this session yet; there is nothing to export.", nil
	}

	if target == "" {
		target = filepath.Join(workDir, ".benett", "factories", ".traces", sessionID+".jsonl")
	} else if !filepath.IsAbs(target) {
		target = filepath.Join(workDir, target)
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(target), err)
	}
	if err := os.WriteFile(target, []byte(TraceToJSONL(events)), 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", target, err)
	}

	return "Wrote " + itoa(len(events)) + " redacted trace events to " + target + ".\n" +
		"Move it to <factory-id>/tests/<name>.jsonl to make it a replay fixture, then run /factory check.", nil
}

// Report renders the cross-session scoreboard.
func (e *Engine) Report(asJSON bool) string {
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reportLocked(asJSON)
}

// reportLocked is Report without the lock.
func (e *Engine) reportLocked(asJSON bool) string {
	var ledgers []*Ledger
	if e.opts.StateDir != "" {
		persisted, warnings := e.store.Ledgers()
		e.warnings = append(e.warnings, warnings...)
		ledgers = persisted
	}
	// The live ledger is the truth for this session and replaces the
	// stored copy of the same id.
	present := false
	for i, ledger := range ledgers {
		if ledger.SessionID == e.ledger.SessionID {
			ledgers[i] = e.ledger
			present = true
			break
		}
	}
	if !present {
		ledgers = append(ledgers, e.ledger)
	}

	return RenderReport(BuildReport(ledgers), asJSON)
}

// Lint reports the findings of the library.
func (e *Engine) Lint() []LintFinding {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.registry.Lint()
}

// Trust returns the approval of a factory of the project.
func (e *Engine) Trust(factoryID string) string {
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.approvals()[factoryID]
}
