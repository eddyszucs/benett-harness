package factories

import (
	"regexp"
	"strings"
)

// This file decides whether the text of a prompt asks for a job.
//
// The decision is deterministic and makes no model call: a rule matches or
// it does not, and /factory why can name the phrase, the offset and the
// negation that produced the answer. Scoring would be a number nobody can
// argue with; a phrase list is a decision the user can read and fix.

// IntentMatch is a rule that matched a prompt.
type IntentMatch struct {
	// Rule is the position of the rule in the factory, e.g. "intent[0]".
	Rule string

	// Detail is what matched, for the explanation.
	Detail string

	// Matched is the text that matched.
	Matched string

	// Offset is where the match starts.
	Offset int
}

// IntentSuppression is a rule that would have matched but was suppressed.
type IntentSuppressionMatch struct {
	Rule    string
	Reason  string
	Detail  string
	Matched string
	Offset  int
}

// IntentExplanation is the answer of the matcher: the first match, and the
// suppressions that explain why a rule did not match.
type IntentExplanation struct {
	Match        *IntentMatch
	Suppressions []IntentSuppressionMatch
}

// signal is one phrase or regex occurrence.
type signal struct {
	matched    bool
	detail     string
	text       string
	offset     int
	suppressed string
}

// negationTokens are the words that negate the phrase after them.
//
// The list is the contractions as they are written without the apostrophe,
// because the window is tokenized with an apostrophe kept: "don't" is one
// token and it is caught by the n't rule, "do not" by the word "not".
var negationTokens = map[string]bool{
	"not": true, "never": true, "without": true,
	"dont": true, "doesnt": true, "didnt": true, "isnt": true,
	"arent": true, "wasnt": true, "werent": true, "wont": true,
	"wouldnt": true, "cant": true, "couldnt": true, "shouldnt": true,
	"mustnt": true, "aint": true,
}

// negationWindowTokens is how many words before a match are examined.
const negationWindowTokens = 5

// negationBoundary splits a text into clauses.
var negationBoundary = regexp.MustCompile(`[.;:,!?\n]`)

// wordPattern finds the words of a clause.
var wordPattern = regexp.MustCompile(`[a-z0-9']+`)

// negatedAt reports whether the match at the offset is preceded by a
// negation.
//
// A clause boundary ends the scope: "don't push yet; push after review"
// matches the second push, and "review, then push" matches at all.
func negatedAt(text string, offset int) bool {
	if offset > len(text) {
		offset = len(text)
	}
	parts := negationBoundary.Split(strings.ToLower(text[:offset]), -1)
	clause := parts[len(parts)-1]

	tokens := wordPattern.FindAllString(clause, -1)
	if len(tokens) > negationWindowTokens {
		tokens = tokens[len(tokens)-negationWindowTokens:]
	}
	for _, token := range tokens {
		if strings.Contains(token, "n't") {
			return true
		}
		if negationTokens[token] {
			return true
		}
	}
	return strings.Contains(strings.Join(tokens, " "), "no need to")
}

// phraseOccurrence looks for a phrase, skipping a negated occurrence.
func phraseOccurrence(phrase, text string, negationWindow bool) signal {
	needle := strings.ToLower(phrase)
	haystack := strings.ToLower(text)
	if needle == "" {
		return signal{detail: "the phrase is empty", offset: -1}
	}

	first := -1
	for from := 0; from <= len(haystack); {
		offset := strings.Index(haystack[from:], needle)
		if offset < 0 {
			break
		}
		offset += from
		if first < 0 {
			first = offset
		}
		if !negationWindow || !negatedAt(text, offset) {
			return signal{
				matched: true,
				detail:  "phrase \"" + phrase + "\" at offset " + itoa(offset),
				text:    phrase,
				offset:  offset,
			}
		}
		from = offset + len(needle)
	}
	if first >= 0 {
		return signal{
			detail:     "phrase \"" + phrase + "\" at offset " + itoa(first) + " is preceded by a negation",
			text:       phrase,
			offset:     first,
			suppressed: "negation",
		}
	}
	return signal{detail: "phrase \"" + phrase + "\" not found", offset: -1}
}

// regexOccurrence looks for a pattern, skipping a negated occurrence.
func regexOccurrence(pattern, text string, negationWindow bool) signal {
	expr, err := regexp.Compile(pattern)
	if err != nil {
		return signal{detail: "invalid regex " + pattern, offset: -1}
	}

	first := -1
	firstText := ""
	for _, match := range expr.FindAllStringIndex(text, -1) {
		offset := match[0]
		if first < 0 {
			first = offset
			firstText = text[match[0]:match[1]]
		}
		if !negationWindow || !negatedAt(text, offset) {
			return signal{
				matched: true,
				detail:  "regex /" + pattern + "/ matched \"" + OneLine(text[match[0]:match[1]], 60) + "\"",
				text:    text[match[0]:match[1]],
				offset:  offset,
			}
		}
	}
	if first >= 0 {
		return signal{
			detail:     "regex /" + pattern + "/ matched \"" + OneLine(firstText, 60) + "\" but it is preceded by a negation",
			text:       firstText,
			offset:     first,
			suppressed: "negation",
		}
	}
	return signal{detail: "regex /" + pattern + "/ did not match", offset: -1}
}

// ExplainIntent matches the intent rules against a text and explains the
// answer.
//
// The rules are tried in order, and the first that matches answers. A rule
// that is excluded or suppressed by its own lists is skipped with the
// reason recorded, because a suppression nobody can see is a bug the user
// cannot report.
func ExplainIntent(rules []IntentRule, text string) IntentExplanation {
	var suppressions []IntentSuppressionMatch

	for index, rule := range rules {
		ruleID := "intent[" + itoa(index) + "]"

		if len(rule.Exclude) > 0 {
			excluded := ""
			for _, pattern := range rule.Exclude {
				if regexOccurrence(pattern, text, false).matched {
					excluded = pattern
					break
				}
			}
			if excluded != "" {
				suppressions = append(suppressions, IntentSuppressionMatch{
					Rule:   ruleID,
					Reason: "exclude",
					Detail: "the exclude regex /" + excluded + "/ matched",
					Offset: -1,
				})
				continue
			}
		}

		if len(rule.Suppress) > 0 {
			suppressed := ""
			var occurrence signal
			for _, phrase := range rule.Suppress {
				if found := phraseOccurrence(phrase, text, false); found.matched {
					suppressed = phrase
					occurrence = found
					break
				}
			}
			if suppressed != "" {
				suppressions = append(suppressions, IntentSuppressionMatch{
					Rule:    ruleID,
					Reason:  "suppress",
					Detail:  "the suppress phrase \"" + suppressed + "\" matched at offset " + itoa(occurrence.offset),
					Matched: occurrence.text,
					Offset:  occurrence.offset,
				})
				continue
			}
		}

		negationWindow := rule.NegationWindow == nil || *rule.NegationWindow
		var signals []signal
		for _, phrase := range rule.Phrases {
			signals = append(signals, phraseOccurrence(phrase, text, negationWindow))
		}
		if rule.Regex != "" {
			signals = append(signals, regexOccurrence(rule.Regex, text, negationWindow))
		}
		if len(signals) == 0 {
			continue
		}

		all := rule.Match == "all"
		matched := false
		if all {
			matched = true
			for _, entry := range signals {
				if !entry.matched {
					matched = false
					break
				}
			}
		} else {
			for _, entry := range signals {
				if entry.matched {
					matched = true
					break
				}
			}
		}

		if !matched {
			for _, entry := range signals {
				if entry.suppressed == "" {
					continue
				}
				suppressions = append(suppressions, IntentSuppressionMatch{
					Rule:    ruleID,
					Reason:  entry.suppressed,
					Detail:  entry.detail,
					Matched: entry.text,
					Offset:  entry.offset,
				})
			}
			continue
		}

		first := signals[0]
		for _, entry := range signals {
			if entry.matched {
				first = entry
				break
			}
		}
		return IntentExplanation{
			Match: &IntentMatch{
				Rule:    ruleID,
				Detail:  first.detail,
				Matched: first.text,
				Offset:  first.offset,
			},
			Suppressions: suppressions,
		}
	}

	return IntentExplanation{Suppressions: suppressions}
}

// MatchIntent returns the first match of the rules, or nil.
func MatchIntent(rules []IntentRule, text string) *IntentMatch {
	return ExplainIntent(rules, text).Match
}

// itoa renders an integer without importing strconv at every call site.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	pos := len(digits)
	for value > 0 {
		pos--
		digits[pos] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		pos--
		digits[pos] = '-'
	}
	return string(digits[pos:])
}
