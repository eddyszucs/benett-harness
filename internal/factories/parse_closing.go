package factories

// The closing steps of a factory: each step's verify predicate or
// attest flag, the path specs predicates scope to, and the lint
// helpers over step numbers.

import (
	"fmt"
)

// parseClosing reads the closing steps.
func parseClosing(value any, fail func(rule, message string), warn func(rule, message string)) []ClosingStep {
	if value == nil {
		fail("closing-required", "metadata.openfactories/closing must be a non-empty array")
		return nil
	}
	entries, ok := value.([]any)
	if !ok || len(entries) == 0 {
		fail("closing-required", "metadata.openfactories/closing must be a non-empty array")
		return nil
	}

	var closing []ClosingStep
	seenSteps := map[int]bool{}
	seenIDs := map[string]bool{}

	for i, entry := range entries {
		where := fmt.Sprintf("closing[%d]", i)
		record, ok := entry.(map[string]any)
		if !ok {
			fail("closing-shape", where+" must be an object")
			continue
		}

		step, ok := asInt(record["step"])
		if !ok || step < 1 {
			fail("closing-step", where+".step must be a positive integer")
			continue
		}
		if seenSteps[step] {
			fail("closing-step", fmt.Sprintf("%s.step %d is duplicated", where, step))
			continue
		}
		seenSteps[step] = true

		id, ok := asStringOK(record["id"])
		switch {
		case !ok:
			fail("closing-id", where+".id is required")
		case seenIDs[id]:
			fail("closing-id", fmt.Sprintf("%s.id %q is duplicated", where, id))
		default:
			seenIDs[id] = true
		}

		verifyRaw, hasVerify := record["verify"]
		attestRaw, hasAttest := record["attest"]
		if !hasVerify && !hasAttest {
			fail("closing-evidence", where+" needs verify or attest")
		}
		if hasAttest {
			if value, ok := attestRaw.(bool); !ok || !value {
				fail("closing-attest", where+".attest must be true")
			}
		}
		if hasVerify && hasAttest {
			warn("closing-both", where+" sets both verify and attest; verify wins")
		}

		closingStep := ClosingStep{Step: step, ID: id}
		if closingStep.ID == "" {
			closingStep.ID = fmt.Sprintf("step-%d", step)
		}
		if hasVerify {
			predicate, ok := parsePredicate(verifyRaw, where+".verify", fail)
			if ok {
				closingStep.Verify = &predicate
			}
		}
		if hasAttest {
			if value, ok := attestRaw.(bool); ok && value {
				closingStep.Attest = true
			}
		}
		if closingStep.Verify == nil && !closingStep.Attest {
			continue
		}
		closing = append(closing, closingStep)
	}

	sortClosing(closing)
	return closing
}

// parsePathSpec reads a path spec.
func parsePathSpec(value any) (*PathSpec, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	include, includeOK := stringArray(record["include"])
	exclude, excludeOK := stringArray(record["exclude"])
	if !includeOK && record["include"] != nil {
		return nil, false
	}
	if !excludeOK && record["exclude"] != nil {
		return nil, false
	}
	if include == nil && exclude == nil {
		return nil, false
	}
	return &PathSpec{Include: include, Exclude: exclude}, true
}

// lintDuplicates reports a repeated step number.
func lintDuplicates(findings *[]LintFinding, steps []StepInfo, where string) {
	seen := map[int]bool{}
	for _, step := range steps {
		if seen[step.Number] {
			*findings = append(*findings, LintFinding{
				Level:   LevelError,
				Rule:    "step-duplicate",
				Message: fmt.Sprintf("%s repeats step %d", where, step.Number),
			})
		}
		seen[step.Number] = true
	}
}

// sortClosing orders the closing steps by their number.
func sortClosing(closing []ClosingStep) {
	for i := 1; i < len(closing); i++ {
		for j := i; j > 0 && closing[j-1].Step > closing[j].Step; j-- {
			closing[j-1], closing[j] = closing[j], closing[j-1]
		}
	}
}

// hasErrors reports whether a finding of level error is in the list.
func hasErrors(findings []LintFinding) bool {
	for _, finding := range findings {
		if finding.Level == LevelError {
			return true
		}
	}
	return false
}
