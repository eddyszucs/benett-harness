package factories

import (
	"strings"
	"time"
)

// This file renders what the user reads: the library, the status of a
// session, the reason a factory is there, and the steps of a run.
//
// A deterministic trigger that cannot explain itself is indistinguishable
// from a bug, so /factory why renders the mode, the rule, the evidence and
// the moment of every decision, including the ones that did not inject.

// FormatTime renders a moment of the ledger.
func FormatTime(at time.Time) string {
	if at.IsZero() {
		return "-"
	}
	return at.UTC().Format(time.RFC3339)
}

// RenderList renders both libraries.
func RenderList(registry *Registry, projectRoot, globalRoot string) string {
	lines := []string{"Factories libraries", "project: " + projectRoot, "global:  " + globalRoot}
	factories := registry.All()
	if len(factories) == 0 {
		lines = append(lines, "", "No factory found. Run /factory new to write one.")
		return strings.Join(lines, "\n")
	}

	for _, layer := range []Layer{LayerBuiltin, LayerGlobal, LayerProject} {
		var group []*Factory
		for _, factory := range factories {
			if factory.Layer == layer {
				group = append(group, factory)
			}
		}
		if len(group) == 0 {
			continue
		}
		lines = append(lines, "", string(layer)+":")
		for _, factory := range group {
			lines = append(lines, "  "+factory.ID+
				"  scope="+factory.Scope+
				" stage="+string(factory.Stage)+
				" triggers="+triggerSummary(factory)+
				" trust="+trustLabel(factory)+
				" lint="+lintSummary(factory)+
				" "+usableLabel(factory)+collisionLabel(factory))
		}
	}

	lines = append(lines,
		"",
		"There is no CI event in this harness. A CI failure is only detectable from a matching shell result,",
		"or by loading the factory explicitly with /factory <id>.")
	return strings.Join(lines, "\n")
}

// triggerSummary renders how a factory can be reached.
func triggerSummary(factory *Factory) string {
	var modes []string
	if len(factory.Intent) > 0 {
		modes = append(modes, "intent:"+itoa(len(factory.Intent)))
	}
	if len(factory.State) > 0 {
		modes = append(modes, "state:"+itoa(len(factory.State)))
	}
	if len(modes) == 0 {
		return "explicit-only"
	}
	return strings.Join(modes, ",")
}

// trustLabel renders the trust of a factory.
func trustLabel(factory *Factory) string {
	if factory.Layer != LayerProject {
		return "trusted"
	}
	if factory.Trusted {
		return "trusted"
	}
	return "UNTRUSTED"
}

// lintSummary renders the findings of a factory as a count.
func lintSummary(factory *Factory) string {
	var errors, warnings int
	for _, finding := range factory.Lint {
		if finding.Level == LevelError {
			errors++
			continue
		}
		warnings++
	}
	switch {
	case errors == 0 && warnings == 0:
		return "ok"
	case errors > 0 && warnings > 0:
		return itoa(errors) + " error(s), " + itoa(warnings) + " warning(s)"
	case errors > 0:
		return itoa(errors) + " error(s)"
	default:
		return itoa(warnings) + " warning(s)"
	}
}

// usableLabel renders whether a factory may be injected.
func usableLabel(factory *Factory) string {
	if factory.Usable {
		return "usable"
	}
	return "unusable (" + safeForMessage(factory.UnusableReason) + ")"
}

// collisionLabel renders the library a factory replaced.
func collisionLabel(factory *Factory) string {
	if factory.CollisionWith == "" {
		return ""
	}
	return ", replaces " + string(factory.CollisionWith)
}

// RenderStatus renders the runs of a session in injection order.
func RenderStatus(ledger *Ledger, factoryID string) string {
	if ledger == nil {
		return "This session has no factory ledger."
	}

	ordered := ledger.OrderedRuns()
	if factoryID != "" {
		var filtered []*Run
		for _, run := range ordered {
			if run.Factory.ID == factoryID {
				filtered = append(filtered, run)
			}
		}
		ordered = filtered
	}

	lines := []string{}
	if ledger.LastInjection != nil {
		modes := make([]string, 0, len(ledger.LastInjection.Modes))
		for _, entry := range ledger.LastInjection.Modes {
			modes = append(modes, entry.ID+"="+entry.Mode)
		}
		line := "Last injection: " + itoa(ledger.LastInjection.Tokens) + " tokens; " + strings.Join(modes, ", ")
		if len(ledger.LastInjection.Degraded) > 0 {
			line += "; degraded=" + strings.Join(ledger.LastInjection.Degraded, ",")
		}
		lines = append(lines, line, "")
	}

	if factoryID != "" && len(ordered) == 0 {
		return "No run for \"" + factoryID + "\" in this session."
	}

	var live, closed []*Run
	for _, run := range ordered {
		if run.State == RunClosed {
			closed = append(closed, run)
			continue
		}
		live = append(live, run)
	}
	if len(live) == 0 && len(closed) == 0 {
		return strings.Join(append(lines, "No factory is active in this session."), "\n")
	}

	if len(live) > 0 {
		lines = append(lines, "Active factories in injection order:")
		for i, run := range live {
			step := CurrentStepNumber(run)
			total := TotalStepCount(run)
			line := itoa(i+1) + ". " + run.Factory.ID +
				"  scope=" + run.Factory.Scope +
				" stage=" + string(run.Factory.Stage) +
				" state=" + string(run.State) +
				" mode=" + string(run.Mode) +
				" step=" + itoa(step) + "/" + itoa(total) +
				" engaged=" + boolText(run.Engaged)
			if run.EngagedBy != "" {
				line += " (" + run.EngagedBy + ")"
			}
			line += " injections=" + itoa(run.Injections) + " reminders=" + itoa(run.Reminders)
			lines = append(lines, line)
			lines = append(lines, "   evidence: "+run.Evidence.Rule+" — "+run.Evidence.Detail+
				" ("+FormatTime(run.Evidence.At)+")")

			var done []string
			for _, number := range AllStepNumbers(run.Factory) {
				state, ok := run.Steps[number]
				if !ok || state.Status == StepOpen {
					continue
				}
				evidence := ""
				if state.Evidence != "" {
					evidence = " (" + OneLine(state.Evidence, 60) + ")"
				}
				kind := ""
				if state.EvidenceKind != "" {
					kind = "/" + string(state.EvidenceKind)
				}
				done = append(done, itoa(number)+"="+string(state.Status)+kind+evidence)
			}
			if len(done) > 0 {
				lines = append(lines, "   steps: "+strings.Join(done, ", "))
			}
			if open := MissingClosing(run); len(open) > 0 {
				parts := make([]string, 0, len(open))
				for _, step := range open {
					parts = append(parts, itoa(step.Step)+" "+step.ID)
				}
				lines = append(lines, "   closing open: "+strings.Join(parts, ", "))
			}
		}
	}

	if len(closed) > 0 {
		lines = append(lines, "", "Closed in this session:")
		for _, run := range closed {
			line := "  " + run.Factory.ID + ": " + string(run.Outcome) +
				" (injections=" + itoa(run.Injections) + ", reminders=" + itoa(run.Reminders)
			if run.EngagedBy != "" {
				line += ", engagedBy=" + OneLine(run.EngagedBy, 80)
			}
			lines = append(lines, line+")")
		}
	}

	if len(ledger.Candidates) > 0 {
		candidates := ledger.Candidates
		if factoryID != "" {
			candidates = nil
			for _, candidate := range ledger.Candidates {
				if candidate.ID == factoryID {
					candidates = append(candidates, candidate)
				}
			}
		}
		if len(candidates) > 0 {
			lines = append(lines, "", "Candidates (matched but not co-activated):")
			for _, candidate := range candidates {
				lines = append(lines, "  "+candidate.ID+
					" scope="+candidate.Scope+
					" mode="+string(candidate.Mode)+
					" rule="+candidate.Rule+
					" — "+candidate.Evidence+
					" ("+FormatTime(candidate.At)+")")
			}
		}
	}

	return strings.Join(lines, "\n")
}

// RenderWhy explains why each active factory is there.
func RenderWhy(ledger *Ledger, factoryID string) string {
	if ledger == nil {
		return "This session has no factory ledger."
	}

	var runs []*Run
	for _, run := range ledger.OrderedRuns() {
		if run.State == RunClosed {
			continue
		}
		if factoryID != "" && run.Factory.ID != factoryID {
			continue
		}
		runs = append(runs, run)
	}

	var suppressions []IntentSuppression
	for _, entry := range ledger.IntentSuppressions {
		if factoryID != "" && entry.FactoryID != factoryID {
			continue
		}
		suppressions = append(suppressions, entry)
	}

	if len(runs) == 0 && len(suppressions) == 0 {
		if factoryID != "" {
			return "No active run for \"" + factoryID + "\"."
		}
		return "No active factory to explain."
	}

	var lines []string
	for _, run := range runs {
		lines = append(lines,
			run.Factory.ID+": injected by "+string(run.Mode)+", rule "+run.Evidence.Rule,
			"  evidence: "+run.Evidence.Detail,
			"  at: "+FormatTime(run.Evidence.At),
			"  engaged: "+boolText(run.Engaged),
		)
		if run.EngagedBy != "" {
			lines = append(lines, "  engaged by: "+run.EngagedBy)
		}
		lines = append(lines,
			"  injections: "+itoa(run.Injections)+", reminders: "+itoa(run.Reminders)+", state: "+string(run.State),
		)
	}

	var candidates []Candidate
	for _, candidate := range ledger.Candidates {
		if factoryID != "" && candidate.ID != factoryID {
			continue
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) > 0 {
		lines = append(lines, "", "Candidates:")
		for _, candidate := range candidates {
			lines = append(lines, "  "+candidate.ID+" ("+string(candidate.Mode)+", "+candidate.Rule+"): "+candidate.Evidence)
		}
	}

	if len(suppressions) > 0 {
		lines = append(lines, "", "Suppressed intent matches:")
		for _, entry := range suppressions {
			lines = append(lines, "  "+entry.FactoryID+" ("+entry.Rule+"): "+entry.Reason+
				" — "+entry.Detail+" ("+FormatTime(entry.At)+")")
		}
	}

	return strings.Join(lines, "\n")
}

// RenderSteps renders the steps of a run with their state.
func RenderSteps(run *Run) string {
	var lines []string
	for _, step := range run.Factory.Steps {
		status := StepOpen
		if state, ok := run.Steps[step.Number]; ok {
			status = state.Status
		}
		lines = append(lines, itoa(step.Number)+". ["+string(status)+"] "+OneLine(step.Text, 100))
	}
	lines = append(lines, "Closing steps:")
	for _, step := range run.Factory.Closing {
		status := StepOpen
		if state, ok := run.Steps[step.Step]; ok {
			status = state.Status
		}
		line := itoa(step.Step) + ". [" + string(status) + "] " + step.ID
		if step.Text != "" {
			line += " — " + OneLine(step.Text, 100)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// boolText renders a boolean the way the ledger reports it.
func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
