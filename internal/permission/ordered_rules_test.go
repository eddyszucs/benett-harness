package permission

import (
	"reflect"
	"testing"
)

func TestParseOrderedRule(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    OrderedRule
		wantErr bool
	}{
		{
			name:  "deny a tool",
			input: "deny write_file",
			want:  OrderedRule{Effect: EffectDeny, Tool: "write_file", Raw: "deny write_file"},
		},
		{
			name:  "ask a shell command",
			input: "ask shell(git *)",
			want:  OrderedRule{Effect: EffectAsk, Tool: "shell", Scope: "git *", Raw: "ask shell(git *)"},
		},
		{
			name:  "scope with spaces",
			input: "allow shell(git status && echo ok)",
			want: OrderedRule{
				Effect: EffectAllow,
				Tool:   "shell",
				Scope:  "git status && echo ok",
				Raw:    "allow shell(git status && echo ok)",
			},
		},
		{
			name:  "nested parentheses in the scope",
			input: "deny apply_patch(Program Files (x86)/**)",
			want: OrderedRule{
				Effect: EffectDeny,
				Tool:   "apply_patch",
				Scope:  "Program Files (x86)/**",
				Raw:    "deny apply_patch(Program Files (x86)/**)",
			},
		},
		{
			name:  "external scope",
			input: "deny write_file(external:**)",
			want:  OrderedRule{Effect: EffectDeny, Tool: "write_file", Scope: "external:**", Raw: "deny write_file(external:**)"},
		},
		{
			name:  "surrounding whitespace is trimmed",
			input: "  allow *  ",
			want:  OrderedRule{Effect: EffectAllow, Tool: "*", Raw: "allow *"},
		},
		{
			name:  "wildcard server",
			input: "deny server/*",
			want:  OrderedRule{Effect: EffectDeny, Tool: "server/*", Raw: "deny server/*"},
		},
		{name: "empty", input: "", wantErr: true},
		{name: "missing tool", input: "deny", wantErr: true},
		{name: "unknown effect", input: "block write_file", wantErr: true},
		{name: "effect is case sensitive", input: "DENY write_file", wantErr: true},
		{name: "empty tool before parens", input: "deny (write_file)", wantErr: true},
		{name: "unbalanced open paren", input: "deny write_file(git *", wantErr: true},
		{name: "unbalanced nested paren", input: "deny write_file(a (b)", wantErr: true},
		{name: "trailing text after scope", input: "deny write_file(git *) extra", wantErr: true},
		{name: "extra close paren", input: "deny write_file(git *))", wantErr: true},
		{name: "empty scope", input: "deny write_file()", wantErr: true},
		{name: "trailing token without parens", input: "deny write_file path", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseOrderedRule(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseOrderedRule(%q) = %+v, want an error", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseOrderedRule(%q): %v", tt.input, err)
			}
			if got != tt.want {
				t.Errorf("ParseOrderedRule(%q) = %+v, want %+v", tt.input, got, tt.want)
			}
			if got.String() != tt.want.Raw {
				t.Errorf("String() = %q, want %q", got.String(), tt.want.Raw)
			}
		})
	}
}

func TestParseOrderedRulesString(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr bool
	}{
		{
			name:  "empty",
			input: "  ",
			want:  nil,
		},
		{
			name:  "a list with empty entries",
			input: " deny write_file ; ; ask shell(git *) ;",
			want:  []string{"deny write_file", "ask shell(git *)"},
		},
		{
			name:  "a semicolon inside a scope stays in the rule",
			input: `deny shell(echo "a;b"); allow read_file`,
			want:  []string{`deny shell(echo "a;b")`, "allow read_file"},
		},
		{
			name:    "a malformed rule fails",
			input:   "deny write_file; explode",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseOrderedRulesString(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseOrderedRulesString(%q) = %+v, want an error", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseOrderedRulesString(%q): %v", tt.input, err)
			}
			var raws []string
			for _, rule := range got {
				raws = append(raws, rule.Raw)
			}
			if !reflect.DeepEqual(raws, tt.want) {
				t.Errorf("rules = %v, want %v", raws, tt.want)
			}
		})
	}
}

func TestParseOrderedRulesConfig(t *testing.T) {
	got, err := ParseOrderedRulesConfig([]string{
		"deny write_file",
		"ask shell(git *); allow read_file",
		"",
	})
	if err != nil {
		t.Fatalf("ParseOrderedRulesConfig: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d rules, want 3: %+v", len(got), got)
	}
	wantEffects := []Effect{EffectDeny, EffectAsk, EffectAllow}
	for i, want := range wantEffects {
		if got[i].Effect != want {
			t.Errorf("rule %d effect = %q, want %q", i, got[i].Effect, want)
		}
	}

	if _, err := ParseOrderedRulesConfig([]string{"nonsense"}); err == nil {
		t.Fatal("a malformed config rule did not fail")
	}
}

func TestGlobMatch(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		value   string
		want    bool
	}{
		{name: "star alone matches everything", pattern: "*", value: "server/tool", want: true},
		{name: "star alone matches a bare name", pattern: "*", value: "write_file", want: true},
		{name: "server slash star", pattern: "server/*", value: "server/read", want: true},
		{name: "server slash star does not cross a slash", pattern: "server/*", value: "server/a/b", want: false},
		{name: "server slash star does not match another server", pattern: "server/*", value: "other/read", want: false},
		{name: "double star directory prefix matches a file at root", pattern: "**/*.md", value: "notes.md", want: true},
		{name: "double star directory prefix matches nested", pattern: "**/*.md", value: "a/b/notes.md", want: true},
		{name: "double star directory prefix matches an absolute path", pattern: "**/*.md", value: "/work/project/notes.md", want: true},
		{name: "double star segment matches zero directories", pattern: "a/**/b", value: "a/b", want: true},
		{name: "double star segment matches one directory", pattern: "a/**/b", value: "a/x/b", want: true},
		{name: "double star segment matches many directories", pattern: "a/**/b", value: "a/x/y/b", want: true},
		{name: "question mark stays in a segment", pattern: "read_?", value: "read_a", want: true},
		{name: "character class", pattern: "tool[0-9]", value: "tool7", want: true},
		{name: "character class misses", pattern: "tool[0-9]", value: "toolx", want: false},
		{name: "external pattern matches an external candidate", pattern: "external:**", value: "external:/tmp/x", want: true},
		{name: "external pattern matches a relative external candidate", pattern: "external:**", value: "external:../x", want: true},
		{name: "external pattern does not match an ordinary candidate", pattern: "external:**", value: "/tmp/x", want: false},
		{name: "an ordinary path pattern also matches an external candidate", pattern: "**/*.md", value: "external:/tmp/notes.md", want: true},
		{name: "external prefix with a file glob", pattern: "external:*.md", value: "external:notes.md", want: true},
		{name: "bad pattern does not match", pattern: "[", value: "[", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := globMatch(tt.pattern, tt.value); got != tt.want {
				t.Errorf("globMatch(%q, %q) = %v, want %v", tt.pattern, tt.value, got, tt.want)
			}
		})
	}
}

func TestGlobMatchFold(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		value   string
		fold    bool
		want    bool
	}{
		{
			name:    "upper case segment matches when folded",
			pattern: "**/secrets/**",
			value:   "SECRETS/token.txt",
			fold:    true,
			want:    true,
		},
		{
			name:    "upper case segment misses without folding",
			pattern: "**/secrets/**",
			value:   "SECRETS/token.txt",
			fold:    false,
			want:    false,
		},
		{
			name:    "literal segment matches normally without folding",
			pattern: "**/secrets/**",
			value:   "/work/project/secrets/token.txt",
			fold:    false,
			want:    true,
		},
		{
			name:    "literal segment matches folded too",
			pattern: "**/secrets/**",
			value:   "/work/project/SECRETS/token.txt",
			fold:    true,
			want:    true,
		},
		{
			name:    "character class folds with the lowercased value",
			pattern: "tool[A-Z]",
			value:   "TOOLq",
			fold:    true,
			want:    true,
		},
		{
			name:    "character class stays case sensitive without folding",
			pattern: "tool[A-Z]",
			value:   "toolq",
			fold:    false,
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := globMatchFold(tt.pattern, tt.value, tt.fold); got != tt.want {
				t.Errorf("globMatchFold(%q, %q, %v) = %v, want %v",
					tt.pattern, tt.value, tt.fold, got, tt.want)
			}
		})
	}
}

func TestEvalOrderedSegmentFoldsPathScopes(t *testing.T) {
	rules := mustRules(t, "allow write_file(**/*); deny write_file(**/secrets/**)")

	effect, rule := evalOrderedSegmentFold(rules, "write_file", []string{"SECRETS/token.txt"}, false, true)
	if effect != EffectDeny || rule == nil || rule.Raw != "deny write_file(**/secrets/**)" {
		t.Errorf("folded = %q (%+v), want the deny rule to beat the broad allow", effect, rule)
	}

	effect, rule = evalOrderedSegmentFold(rules, "write_file", []string{"SECRETS/token.txt"}, false, false)
	if effect != EffectAllow || rule == nil || rule.Raw != "allow write_file(**/*)" {
		t.Errorf("unfolded = %q (%+v), want the allow rule to match", effect, rule)
	}
}

func TestEvalOrderedSegmentFoldsCommandScopes(t *testing.T) {
	rules := mustRules(t, "allow shell(*); deny shell(*secrets*)")

	effect, rule := evalOrderedSegmentFold(rules, "shell", []string{"cat SECRETS/token.txt"}, true, true)
	if effect != EffectDeny || rule == nil {
		t.Errorf("folded = %q (%+v), want the deny rule", effect, rule)
	}

	effect, rule = evalOrderedSegmentFold(rules, "shell", []string{"cat SECRETS/token.txt"}, true, false)
	if effect != EffectAllow || rule == nil {
		t.Errorf("unfolded = %q (%+v), want the allow rule", effect, rule)
	}
}

func TestEvalOrderedLastMatchWins(t *testing.T) {
	rules := []OrderedRule{
		{Effect: EffectAllow, Tool: "read_file", Raw: "allow read_file"},
		{Effect: EffectDeny, Tool: "read_file", Raw: "deny read_file"},
		{Effect: EffectDeny, Tool: "write_file", Raw: "deny write_file"},
		{Effect: EffectAllow, Tool: "write_file", Scope: "**/notes.md", Raw: "allow write_file(**/notes.md)"},
	}
	read := ToolCall{Name: "read_file", Args: map[string]any{"path": "a.go"}}
	write := ToolCall{Name: "write_file", Args: map[string]any{"path": "notes.md"}}
	other := ToolCall{Name: "write_file", Args: map[string]any{"path": "main.go"}}

	scope := func(call ToolCall, path string, external bool) callScope {
		return callScope{known: true, kind: scopePath, targets: []scopeTarget{{raw: path, resolved: path}}}
	}

	effect, rule := evalOrdered(rules, read, scope(read, "a.go", false), false)
	if effect != EffectDeny || rule == nil || rule.Raw != "deny read_file" {
		t.Errorf("read_file = %q (%+v), want deny read_file", effect, rule)
	}
	effect, rule = evalOrdered(rules, write, scope(write, "notes.md", false), false)
	if effect != EffectAllow || rule == nil || rule.Raw != "allow write_file(**/notes.md)" {
		t.Errorf("write notes.md = %q (%+v), want the later allow", effect, rule)
	}
	effect, rule = evalOrdered(rules, other, scope(other, "main.go", false), false)
	if effect != EffectDeny || rule == nil || rule.Raw != "deny write_file" {
		t.Errorf("write main.go = %q (%+v), want deny write_file", effect, rule)
	}

	unknown, unknownRule := evalOrdered(rules, ToolCall{Name: "shell"}, callScope{}, false)
	if unknown != "" || unknownRule != nil {
		t.Errorf("unknown tool = %q (%+v), want no opinion", unknown, unknownRule)
	}
}
