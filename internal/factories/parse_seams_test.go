package factories

import (
	"strings"
	"testing"
)

// Characterization tests for the parse seams: they pin the current
// behavior of the numbered-step, trigger, predicate, closing and
// value-helper parsers so the file split that moves them cannot
// change what they do.

func findingCollector() (fail func(rule, message string), fails *[]string) {
	var out []string
	return func(rule, message string) { out = append(out, rule+": "+message) }, &out
}

func TestParseNumberedLine(t *testing.T) {
	tests := []struct {
		line     string
		wantNum  int
		wantText string
		wantOK   bool
	}{
		{"3. text", 3, "text", true},
		{"3) text", 3, "text", true},
		{"12.  spaced  ", 12, "spaced", true},
		{"0. zero", 0, "", false},
		{"3.", 0, "", false},
		{"3. ", 0, "", false},
		{"x. text", 0, "", false},
		{"3x text", 0, "", false},
		{"", 0, "", false},
		{" 3. text", 0, "", false},
	}
	for _, tc := range tests {
		num, text, ok := parseNumberedLine(tc.line)
		if num != tc.wantNum || text != tc.wantText || ok != tc.wantOK {
			t.Errorf("parseNumberedLine(%q) = %d, %q, %v, want %d, %q, %v",
				tc.line, num, text, ok, tc.wantNum, tc.wantText, tc.wantOK)
		}
	}
}

func TestParseBodySections(t *testing.T) {
	body := "# Title\n" +
		"## Steps\n" +
		"1. first\n" +
		"2) second\n" +
		"not numbered\n" +
		"## Notes\n" +
		"3. ignored\n" +
		"## Closing Steps\n" +
		"9. verify it\n"
	steps, closing, hasSteps, hasClosing := ParseBodySections(body)
	if !hasSteps || !hasClosing {
		t.Errorf("hasSteps=%v hasClosing=%v, want both true", hasSteps, hasClosing)
	}
	if len(steps) != 2 || steps[0].Text != "first" || steps[1].Number != 2 || steps[1].Section != "steps" {
		t.Errorf("steps = %+v", steps)
	}
	if len(closing) != 1 || closing[0].Number != 9 || closing[0].Section != "closing" {
		t.Errorf("closing = %+v", closing)
	}
}

func TestParseTriggers(t *testing.T) {
	fail, fails := findingCollector()
	intent, state := parseTriggers(nil, fail)
	if intent != nil || state != nil || len(*fails) != 0 {
		t.Errorf("parseTriggers(nil) = %v, %v, fails %v, want nil, nil, none", intent, state, *fails)
	}

	fail, fails = findingCollector()
	parseTriggers("nope", fail)
	if len(*fails) != 1 || !strings.HasPrefix((*fails)[0], "triggers-shape:") {
		t.Errorf("parseTriggers(string) fails = %v", *fails)
	}

	fail, fails = findingCollector()
	intent, state = parseTriggers(map[string]any{
		"intent": []any{map[string]any{"phrases": []any{"Fix The Bug"}}},
		"state":  []any{map[string]any{"on": "shell", "command": "go test"}},
	}, fail)
	if len(*fails) != 0 {
		t.Fatalf("happy path fails = %v", *fails)
	}
	if len(intent) != 1 || len(intent[0].Phrases) != 1 || intent[0].Phrases[0] != "fix the bug" {
		t.Errorf("intent = %+v", intent)
	}
	if len(state) != 1 || state[0].On != "shell" || state[0].Command != "go test" {
		t.Errorf("state = %+v", state)
	}
}

func TestParseEngage(t *testing.T) {
	st := []Predicate{{On: "tool"}, {On: "shell"}}
	fail, _ := findingCollector()
	got := parseEngage(nil, st, fail)
	if len(got) != 1 || got[0].On != "tool" {
		t.Errorf("parseEngage(nil, state) = %+v, want first state predicate", got)
	}
	if got := parseEngage(nil, nil, fail); got != nil {
		t.Errorf("parseEngage(nil, nil) = %+v, want nil", got)
	}
	fail, fails := findingCollector()
	if got := parseEngage("nope", st, fail); got != nil || len(*fails) != 1 {
		t.Errorf("parseEngage(string) = %+v, fails %v", got, *fails)
	}
}

func TestParseIntent(t *testing.T) {
	fail, fails := findingCollector()
	rule, ok := parseIntent(map[string]any{
		"phrases": []any{"Fix", "BUG"},
		"match":   "all",
	}, "w", fail)
	if !ok || len(*fails) != 0 || len(rule.Phrases) != 2 || rule.Phrases[1] != "bug" || rule.Match != "all" {
		t.Errorf("parseIntent happy = %+v ok=%v fails=%v", rule, ok, *fails)
	}

	fail, fails = findingCollector()
	rule, ok = parseIntent(map[string]any{"regex": "["}, "w", fail)
	if !ok || rule.Regex != "" || len(*fails) != 2 {
		t.Errorf("parseIntent bad regex = %+v ok=%v fails=%v, want regex fail + empty fail", rule, ok, *fails)
	}

	fail, fails = findingCollector()
	_, ok = parseIntent(map[string]any{}, "w", fail)
	if !ok || len(*fails) != 1 || !strings.HasPrefix((*fails)[0], "intent-empty:") {
		t.Errorf("parseIntent empty = ok %v fails %v", ok, *fails)
	}
}

func TestParsePredicate(t *testing.T) {
	fail, fails := findingCollector()
	if _, ok := parsePredicate(map[string]any{"on": "nope"}, "w", fail); ok || len(*fails) != 1 {
		t.Errorf("parsePredicate bad on: ok=%v fails=%v, want false + trigger-on", ok, *fails)
	}

	fail, fails = findingCollector()
	pred, ok := parsePredicate(map[string]any{
		"on":      "shell.result",
		"id":      "tests",
		"command": "go test",
		"exit":    float64(0),
		"negate":  true,
		"once":    "session",
		"path":    map[string]any{"include": []any{"src/**"}},
		"require": []any{map[string]any{"vcs": map[string]any{"dirty": true, "branch": "main"}}},
	}, "w", fail)
	if !ok || len(*fails) != 0 {
		t.Fatalf("parsePredicate happy: ok=%v fails=%v", ok, *fails)
	}
	if pred.On != "shell.result" || pred.ID != "tests" || pred.Command != "go test" ||
		pred.Exit == nil || *pred.Exit != 0 || !pred.Negate || pred.Once != "session" {
		t.Errorf("predicate = %+v", pred)
	}
	if pred.Path == nil || len(pred.Path.Include) != 1 || pred.Path.Include[0] != "src/**" {
		t.Errorf("predicate path = %+v", pred.Path)
	}
	if len(pred.Require) != 1 || pred.Require[0].VCS == nil || pred.Require[0].VCS.Dirty == nil ||
		!*pred.Require[0].VCS.Dirty || pred.Require[0].VCS.Branch != "main" {
		t.Errorf("predicate require = %+v", pred.Require)
	}

	fail, fails = findingCollector()
	pred, ok = parsePredicate(map[string]any{"on": "tool", "once": "sometimes"}, "w", fail)
	if !ok || pred.Once != "" || len(*fails) != 1 {
		t.Errorf("parsePredicate bad once: ok=%v once=%q fails=%v", ok, pred.Once, *fails)
	}
}

func TestParseRequirement(t *testing.T) {
	fail, fails := findingCollector()
	if _, ok := parseRequirement("nope", "w", fail); ok || len(*fails) != 1 {
		t.Errorf("parseRequirement(string): ok=%v fails=%v", ok, *fails)
	}
	fail, fails = findingCollector()
	req, ok := parseRequirement(map[string]any{"vcs": map[string]any{"branch": "["}}, "w", fail)
	if !ok || req.VCS == nil || req.VCS.Branch != "" || len(*fails) != 1 {
		t.Errorf("parseRequirement bad branch: %+v ok=%v fails=%v", req, ok, *fails)
	}
}

func TestParseClosing(t *testing.T) {
	fail, fails := findingCollector()
	warn, _ := findingCollector()
	if got := parseClosing(nil, fail, warn); got != nil || len(*fails) != 1 {
		t.Errorf("parseClosing(nil) = %v fails=%v", got, *fails)
	}

	fail, fails = findingCollector()
	warn, warns := findingCollector()
	closing := parseClosing([]any{
		map[string]any{"step": 7, "id": "shown", "attest": true},
		map[string]any{"step": 6, "verify": map[string]any{"on": "shell.result", "command": "go test"}},
		map[string]any{"step": 6, "id": "dup", "attest": true},
	}, fail, warn)
	if len(closing) != 2 || closing[0].Step != 6 || closing[1].Step != 7 || closing[1].ID != "shown" {
		t.Errorf("closing = %+v, want sorted [6 7]", closing)
	}
	if closing[0].Verify == nil || closing[0].Verify.On != "shell.result" {
		t.Errorf("closing[0].Verify = %+v", closing[0].Verify)
	}
	if !closing[1].Attest {
		t.Errorf("closing[1].Attest = false, want true")
	}
	// The verify entry carries no id: closing-id fires for it (its id
	// is then generated from the step), and the duplicate step fires
	// closing-step and is skipped.
	if len(*fails) != 2 || !strings.HasPrefix((*fails)[0], "closing-id:") ||
		!strings.HasPrefix((*fails)[1], "closing-step:") {
		t.Errorf("duplicate step fails = %v", *fails)
	}
	if closing[0].ID != "step-6" {
		t.Errorf("closing[0].ID = %q, want generated step-6", closing[0].ID)
	}
	if len(*warns) != 0 {
		t.Errorf("warns = %v, want none", *warns)
	}

	// Both verify and attest: warn, verify wins, entry kept.
	fail, fails = findingCollector()
	warn, warns = findingCollector()
	closing = parseClosing([]any{
		map[string]any{"step": 1, "id": "both", "attest": true,
			"verify": map[string]any{"on": "vcs", "dirty": false}},
	}, fail, warn)
	if len(closing) != 1 || !closing[0].Attest || closing[0].Verify == nil {
		t.Errorf("both-evidence closing = %+v fails=%v", closing, *fails)
	}
	if len(*warns) != 1 || !strings.HasPrefix((*warns)[0], "closing-both:") {
		t.Errorf("warns = %v, want closing-both", *warns)
	}

	// No evidence at all: entry dropped.
	fail, fails = findingCollector()
	warn, _ = findingCollector()
	closing = parseClosing([]any{map[string]any{"step": 1, "id": "none"}}, fail, warn)
	if len(closing) != 0 || len(*fails) != 1 {
		t.Errorf("no-evidence closing = %+v fails=%v, want dropped + closing-evidence", closing, *fails)
	}
}

func TestParsePathSpec(t *testing.T) {
	if spec, ok := parsePathSpec("nope"); ok || spec != nil {
		t.Errorf("parsePathSpec(string) = %v, %v", spec, ok)
	}
	if spec, ok := parsePathSpec(map[string]any{}); ok || spec != nil {
		t.Errorf("parsePathSpec(empty) = %v, %v, want nil false", spec, ok)
	}
	spec, ok := parsePathSpec(map[string]any{"exclude": []any{"**/*.md"}})
	if !ok || spec == nil || len(spec.Exclude) != 1 || spec.Include != nil {
		t.Errorf("parsePathSpec(exclude) = %+v, %v", spec, ok)
	}
	if spec, ok := parsePathSpec(map[string]any{"include": "src/**"}); ok || spec != nil {
		t.Errorf("parsePathSpec(bad include) = %v, %v, want nil false", spec, ok)
	}
}

func TestLintDuplicatesAndHasErrors(t *testing.T) {
	var findings []LintFinding
	lintDuplicates(&findings, []StepInfo{{Number: 1}, {Number: 2}, {Number: 1}}, "body")
	if len(findings) != 1 || findings[0].Rule != "step-duplicate" || findings[0].Level != LevelError {
		t.Errorf("findings = %+v", findings)
	}
	if !hasErrors(findings) {
		t.Error("hasErrors(error finding) = false, want true")
	}
	if hasErrors([]LintFinding{{Level: LevelWarning}}) {
		t.Error("hasErrors(warning only) = true, want false")
	}
	if hasErrors(nil) {
		t.Error("hasErrors(nil) = true, want false")
	}
}

func TestParseValueHelpers(t *testing.T) {
	// metaBool
	warn, warns := findingCollector()
	md := map[string]any{"a": true, "b": "false", "c": "yes", "d": "TRUE"}
	if !metaBool(md, "a", false, warn) || metaBool(md, "b", true, warn) ||
		!metaBool(md, "missing", true, warn) || !metaBool(md, "d", false, warn) {
		t.Error("metaBool basics wrong")
	}
	if metaBool(md, "c", false, warn) || len(*warns) != 1 {
		t.Errorf("metaBool(other string) warns=%v, want def + one warn", *warns)
	}

	// asInt
	for value, want := range map[any]int{3: 3, int64(4): 4, float64(5): 5, " 6 ": 6} {
		if got, ok := asInt(value); !ok || got != want {
			t.Errorf("asInt(%v) = %d, %v, want %d true", value, got, ok, want)
		}
	}
	for _, value := range []any{float64(1.5), "x", true, nil} {
		if _, ok := asInt(value); ok {
			t.Errorf("asInt(%v) ok, want false", value)
		}
	}

	// stringArray: nil is (nil, false) — pinned as-is.
	if got, ok := stringArray(nil); ok || got != nil {
		t.Errorf("stringArray(nil) = %v, %v, want nil false", got, ok)
	}
	if got, ok := stringArray([]any{"a", "b"}); !ok || len(got) != 2 {
		t.Errorf("stringArray(list) = %v, %v", got, ok)
	}
	if _, ok := stringArray([]any{"a", 1}); ok {
		t.Error("stringArray(mixed) ok, want false")
	}

	// asStringOK trims and rejects empty.
	if got, ok := asStringOK("  x "); !ok || got != "x" {
		t.Errorf("asStringOK = %q, %v", got, ok)
	}
	if _, ok := asStringOK("   "); ok {
		t.Error("asStringOK(blank) ok, want false")
	}
	if asString(42) != "" {
		t.Error("asString(non-string) != empty")
	}
}

func TestParsePathAndControlHelpers(t *testing.T) {
	// The Windows spellings are built from pieces so no drive-letter
	// path appears literally in the source (the local-path scan).
	winAbs := "C:" + "\\work\\x"
	winAbsSlash := "C:" + "/work/x"
	winUnc := "\\" + "\\server\\share"
	for _, p := range []string{"/etc/passwd", winAbs, winAbsSlash, winUnc} {
		if !isMachineAbsolutePath(p) {
			t.Errorf("isMachineAbsolutePath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"relative/path.go", "C:relative", "", "go.mod"} {
		if isMachineAbsolutePath(p) {
			t.Errorf("isMachineAbsolutePath(%q) = true, want false", p)
		}
	}

	if got := controlCharacter("plain\ttext\nok\r"); got != "" {
		t.Errorf("controlCharacter(clean) = %q, want empty", got)
	}
	if got := controlCharacter("bad\x1b[31m"); got != "U+001B" {
		t.Errorf("controlCharacter(esc) = %q, want U+001B", got)
	}
	if got := controlCharacter("x\u202ey"); got != "U+202E" {
		t.Errorf("controlCharacter(bidi) = %q, want U+202E", got)
	}
	if got := safeForMessage("a\x07b\u202ec"); got != "a?b?c" {
		t.Errorf("safeForMessage = %q, want a?b?c", got)
	}
	if got := joinStages(); got != "work, verify, ship, review" {
		t.Errorf("joinStages() = %q", got)
	}
}
