package factories

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// /factory report reads every persisted ledger and groups the runs by the
// factory and the content hash that produced them.
//
// It answers the question a playbook has to answer: does the job actually
// reach its end? The attested share is reported next to the observed one
// because a factory whose closing steps are all attested checks nothing by
// itself, and a report that hides the difference would turn a self-report
// into a measurement.

// EvidenceCounts counts how the closing steps of the reported runs closed.
type EvidenceCounts struct {
	Observed   int `json:"observed"`
	Attested   int `json:"attested"`
	Skipped    int `json:"skipped"`
	Unrecorded int `json:"unrecorded"`
}

// ReportGroup is one factory and content hash across the sessions.
type ReportGroup struct {
	ID          string         `json:"id"`
	Hash        string         `json:"hash"`
	Activations int            `json:"activations"`
	Modes       map[string]int `json:"modes"`
	Outcomes    map[string]int `json:"outcomes"`
	Closed      int            `json:"closed"`
	Reminders   int            `json:"reminders"`
	Injections  int            `json:"injections"`
	Missing     []MissingCount `json:"missing"`
	Evidence    EvidenceCounts `json:"evidence"`
}

// MissingCount is one closing step and how often it stayed open.
type MissingCount struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

// Report is the cross-session scoreboard.
type Report struct {
	Sessions int           `json:"sessions"`
	Runs     int           `json:"runs"`
	Groups   []ReportGroup `json:"groups"`
}

// BuildReport groups the ledgers it is given.
func BuildReport(ledgers []*Ledger) Report {
	groups := map[string]*ReportGroup{}
	var sessions, runs int

	for _, ledger := range ledgers {
		if ledger == nil || len(ledger.Runs) == 0 {
			continue
		}
		sessions++
		for _, run := range ledger.Runs {
			runs++
			key := run.Factory.ID + "\x00" + run.Factory.Hash
			group, ok := groups[key]
			if !ok {
				group = &ReportGroup{
					ID:       run.Factory.ID,
					Hash:     run.Factory.Hash,
					Modes:    map[string]int{},
					Outcomes: map[string]int{},
				}
				groups[key] = group
			}

			group.Activations++
			group.Modes[string(run.Mode)]++

			outcome := string(run.State)
			if run.State == RunClosed {
				outcome = string(run.Outcome)
			}
			group.Outcomes[outcome]++
			if run.State == RunClosed {
				group.Closed++
			}
			group.Reminders += run.Reminders
			group.Injections += run.Injections
			addEvidence(group, run)
		}
	}

	out := Report{Sessions: sessions, Runs: runs}
	for _, group := range groups {
		sort.SliceStable(group.Missing, func(i, j int) bool {
			if group.Missing[i].Count != group.Missing[j].Count {
				return group.Missing[i].Count > group.Missing[j].Count
			}
			return group.Missing[i].ID < group.Missing[j].ID
		})
		out.Groups = append(out.Groups, *group)
	}
	sort.SliceStable(out.Groups, func(i, j int) bool {
		if out.Groups[i].Activations != out.Groups[j].Activations {
			return out.Groups[i].Activations > out.Groups[j].Activations
		}
		if out.Groups[i].ID != out.Groups[j].ID {
			return out.Groups[i].ID < out.Groups[j].ID
		}
		return out.Groups[i].Hash < out.Groups[j].Hash
	})
	return out
}

// addEvidence counts the evidence of the closing steps of a run.
func addEvidence(group *ReportGroup, run *Run) {
	if run.State != RunClosed || (run.Outcome != OutcomeComplete && run.Outcome != OutcomeIncomplete) {
		return
	}
	for _, step := range run.Factory.Closing {
		state, ok := run.Steps[step.Step]
		switch {
		case ok && state.EvidenceKind == EvidenceObserved:
			group.Evidence.Observed++
		case ok && state.EvidenceKind == EvidenceAttested:
			group.Evidence.Attested++
		case ok && state.EvidenceKind == EvidenceSkipped:
			group.Evidence.Skipped++
		default:
			group.Evidence.Unrecorded++
		}
	}
	if run.Outcome != OutcomeIncomplete {
		return
	}
	for _, step := range MissingClosing(run) {
		found := false
		for i := range group.Missing {
			if group.Missing[i].ID != step.ID {
				continue
			}
			group.Missing[i].Count++
			found = true
			break
		}
		if !found {
			group.Missing = append(group.Missing, MissingCount{ID: step.ID, Count: 1})
		}
	}
}

// RenderReport renders the scoreboard.
func RenderReport(report Report, asJSON bool) string {
	if asJSON {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return "Cannot render the report: " + err.Error()
		}
		return string(data)
	}

	lines := []string{"Factories report: " + itoa(report.Sessions) + " session(s), " + itoa(report.Runs) + " factory run(s)"}
	if len(report.Groups) == 0 {
		lines = append(lines, "", "No persisted ledger found. Run a factory for a turn, then try again.")
		return strings.Join(lines, "\n")
	}

	for _, group := range report.Groups {
		lines = append(lines, "", group.ID+" @ "+shortHash(group.Hash))
		lines = append(lines, "  activations: "+itoa(group.Activations)+
			" (explicit "+itoa(group.Modes[string(ModeExplicit)])+
			", intent "+itoa(group.Modes[string(ModeIntent)])+
			", state "+itoa(group.Modes[string(ModeState)])+")")
		lines = append(lines, "  outcomes: "+outcomeSummary(group))
		if len(group.Missing) > 0 {
			top := make([]string, 0, 3)
			for i, entry := range group.Missing {
				if i == 3 {
					break
				}
				top = append(top, entry.ID+" ("+itoa(entry.Count)+")")
			}
			lines = append(lines, "  most missed closing step: "+strings.Join(top, ", "))
		} else {
			lines = append(lines, "  most missed closing step: none recorded")
		}
		lines = append(lines, "  reminders: "+itoa(group.Reminders)+" ("+ratio(group.Reminders, group.Activations)+"/run)"+
			"; injections: "+itoa(group.Injections)+" ("+ratio(group.Injections, group.Activations)+"/run)")

		evidence := group.Evidence
		closeEvidence := evidence.Observed + evidence.Attested
		lines = append(lines, "  closing evidence: observed "+itoa(evidence.Observed)+
			", attested "+itoa(evidence.Attested)+
			", skipped "+itoa(evidence.Skipped)+
			", unrecorded "+itoa(evidence.Unrecorded)+
			" ("+percent(evidence.Attested, closeEvidence)+" attested of observed+attested)")
		if evidence.Observed == 0 && evidence.Attested > 0 {
			lines = append(lines, "  honesty: every recorded closing step was attested; this factory checks nothing by itself")
		}
	}

	lines = append(lines, "",
		"A high attested share is not a pass: it means the factory trusts the model's own report.",
		"Add verify predicates where a command can prove the step.")
	return strings.Join(lines, "\n")
}

// outcomeSummary renders the outcomes of a group in a stable order.
func outcomeSummary(group ReportGroup) string {
	order := []string{
		string(OutcomeComplete), string(OutcomeIncomplete), string(OutcomeSuperseded),
		string(OutcomeAbandoned), string(OutcomeInterrupted),
		string(RunPending), string(RunActive), string(RunPaused),
	}
	seen := map[string]bool{}
	var parts []string
	for _, key := range order {
		count := group.Outcomes[key]
		if count == 0 {
			continue
		}
		seen[key] = true
		part := key + " " + itoa(count)
		if key != string(RunPending) && key != string(RunActive) && key != string(RunPaused) && group.Closed > 0 {
			part += " (" + percent(count, group.Closed) + ")"
		}
		parts = append(parts, part)
	}
	for key, count := range group.Outcomes {
		if seen[key] || count == 0 {
			continue
		}
		parts = append(parts, key+" "+itoa(count))
	}
	return strings.Join(parts, ", ")
}

// percent renders a share.
func percent(value, total int) string {
	if total == 0 {
		return "-"
	}
	return strconv.Itoa((value*100+total/2)/total) + "%"
}

// ratio renders a per-run average with two decimals.
func ratio(value, total int) string {
	if total == 0 {
		return "-"
	}
	return strconv.FormatFloat(float64(value)/float64(total), 'f', 2, 64)
}

// shortHash renders the first ten characters of a hash.
func shortHash(hash string) string {
	if len(hash) <= 10 {
		return hash
	}
	return hash[:10]
}
