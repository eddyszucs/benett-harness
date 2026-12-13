package factories

import (
	"strings"
	"testing"
)

func boolPtr(value bool) *bool { return &value }
func intPtr(value int) *int    { return &value }

func TestExplainIntentMatchesAPhrase(t *testing.T) {
	rules := []IntentRule{{Phrases: []string{"fix the bug", "add a feature"}}}

	match := MatchIntent(rules, "Please FIX THE BUG in the parser")
	if match == nil {
		t.Fatal("the phrase did not match, and the match is case-insensitive")
	}
	if !strings.Contains(match.Detail, "fix the bug") {
		t.Errorf("detail = %q", match.Detail)
	}
	if MatchIntent(rules, "write a haiku") != nil {
		t.Error("an unrelated prompt matched")
	}
}

func TestExplainIntentSuppressesANegatedMatch(t *testing.T) {
	rules := []IntentRule{{Phrases: []string{"push"}}}

	explanation := ExplainIntent(rules, "don't push yet, just review the diff")
	if explanation.Match != nil {
		t.Fatalf("the negated phrase matched: %+v", explanation.Match)
	}
	if len(explanation.Suppressions) == 0 || explanation.Suppressions[0].Reason != "negation" {
		t.Fatalf("the negation was not recorded: %+v", explanation.Suppressions)
	}

	if MatchIntent(rules, "review, then push") == nil {
		t.Error("a phrase after a clause boundary is not negated")
	}
	if MatchIntent(rules, "do not push") != nil {
		t.Error("'do not' did not suppress the phrase")
	}
	if MatchIntent([]IntentRule{{Phrases: []string{"push"}, NegationWindow: boolPtr(false)}}, "don't push") == nil {
		t.Error("negationWindow: false did not turn the window off")
	}
}

func TestExplainIntentHonoursExcludeAndSuppress(t *testing.T) {
	excluded := []IntentRule{{
		Phrases: []string{"release"},
		Exclude: []string{`(?i)\bdraft\b`},
	}}
	explanation := ExplainIntent(excluded, "prepare a draft release")
	if explanation.Match != nil {
		t.Fatal("the exclude rule did not suppress the match")
	}
	if len(explanation.Suppressions) != 1 || explanation.Suppressions[0].Reason != "exclude" {
		t.Fatalf("suppressions = %+v", explanation.Suppressions)
	}

	suppressed := []IntentRule{{
		Phrases:  []string{"commit"},
		Suppress: []string{"never commit"},
	}}
	if MatchIntent(suppressed, "never commit anything") != nil {
		t.Error("the suppress phrase did not suppress the rule")
	}
}

func TestExplainIntentRequiresEverySignalForAll(t *testing.T) {
	rules := []IntentRule{{
		Phrases: []string{"fix", "bug"},
		Match:   "all",
	}}
	if MatchIntent(rules, "fix the typo") != nil {
		t.Error("match: all matched on one phrase")
	}
	if MatchIntent(rules, "fix the bug") == nil {
		t.Error("match: all did not match on both phrases")
	}

	any := []IntentRule{{Phrases: []string{"fix", "bug"}, Match: "any"}}
	if MatchIntent(any, "fix the typo") == nil {
		t.Error("match: any did not match on one phrase")
	}
}

func TestExplainIntentMatchesARegularExpression(t *testing.T) {
	rules := []IntentRule{{Regex: `(?i)\b(commit|push)\b`}}
	if MatchIntent(rules, "please commit this") == nil {
		t.Error("the regex did not match")
	}
	if MatchIntent(rules, "please explain") != nil {
		t.Error("the regex matched an unrelated prompt")
	}
}

func TestExplainIntentSuppressesARegularExpressionBeforeANegation(t *testing.T) {
	rules := []IntentRule{{Regex: `(?i)\bpush\b`}}
	explanation := ExplainIntent(rules, "don't push yet")
	if explanation.Match != nil {
		t.Fatalf("a negated regex matched: %+v", explanation.Match)
	}
	if len(explanation.Suppressions) == 0 {
		t.Fatal("the negation of the regex was not recorded")
	}
}
