package factories

import (
	"reflect"
	"testing"
)

func TestParseYAMLReadsTheFrontmatterOfAFactory(t *testing.T) {
	text := `
name: Coding
description: How to change code in this repo.
metadata:
  opencode/autoinvoke: false
  openfactories/scope: code-style
  openfactories/stage: work
  openfactories/triggers:
    intent:
      - phrases: ["fix the bug", "add a feature"]
      - regex: "(?i)\\b(fix|implement)\\b"
    state:
      - id: first-source-edit
        on: tool
        tools: [edit, write]
        path: { include: ["src/**", "app/**"], exclude: ["**/*.md"] }
        once: session
  openfactories/closing:
    - step: 2
      id: tests-green
      verify: { on: shell.result, command: "(?i)test", exit: 0 }
`

	value, err := parseYAML(text)
	if err != nil {
		t.Fatalf("parseYAML: %v", err)
	}
	root, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("the document is %T, want a mapping", value)
	}
	if root["name"] != "Coding" {
		t.Errorf("name = %v", root["name"])
	}
	if root["description"] != "How to change code in this repo." {
		t.Errorf("description = %v", root["description"])
	}

	metadata, ok := root["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("metadata is %T, want a mapping", root["metadata"])
	}
	if metadata["openfactories/scope"] != "code-style" {
		t.Errorf("scope = %v", metadata["openfactories/scope"])
	}
	if metadata["opencode/autoinvoke"] != false {
		t.Errorf("autoinvoke = %v", metadata["opencode/autoinvoke"])
	}

	triggers := metadata["openfactories/triggers"].(map[string]any)
	intent := triggers["intent"].([]any)
	if len(intent) != 2 {
		t.Fatalf("intent has %d rules, want 2", len(intent))
	}
	phrases := intent[0].(map[string]any)["phrases"].([]any)
	if !reflect.DeepEqual(phrases, []any{"fix the bug", "add a feature"}) {
		t.Errorf("phrases = %v", phrases)
	}
	if intent[1].(map[string]any)["regex"] != `(?i)\b(fix|implement)\b` {
		t.Errorf("regex = %v", intent[1].(map[string]any)["regex"])
	}

	state := triggers["state"].([]any)
	if len(state) != 1 {
		t.Fatalf("state has %d rules, want 1", len(state))
	}
	predicate := state[0].(map[string]any)
	if predicate["id"] != "first-source-edit" || predicate["on"] != "tool" {
		t.Errorf("predicate = %v", predicate)
	}
	tools := predicate["tools"].([]any)
	if !reflect.DeepEqual(tools, []any{"edit", "write"}) {
		t.Errorf("tools = %v", tools)
	}
	path := predicate["path"].(map[string]any)
	if !reflect.DeepEqual(path["include"], []any{"src/**", "app/**"}) {
		t.Errorf("include = %v", path["include"])
	}
	if predicate["once"] != "session" {
		t.Errorf("once = %v", predicate["once"])
	}

	closing := metadata["openfactories/closing"].([]any)
	verify := closing[0].(map[string]any)["verify"].(map[string]any)
	if verify["on"] != "shell.result" || verify["exit"] != int64(0) {
		t.Errorf("verify = %v", verify)
	}
}

func TestParseYAMLReadsTheTypesItUses(t *testing.T) {
	text := `
enabled: true
disabled: false
count: 42
ratio: 0.5
nothing: null
empty:
quoted: "a: b # c"
single: 'it''s'
bracketed: [a, "b c", 3]
`

	value, err := parseYAML(text)
	if err != nil {
		t.Fatalf("parseYAML: %v", err)
	}
	root := value.(map[string]any)

	if root["enabled"] != true || root["disabled"] != false {
		t.Errorf("booleans = %v / %v", root["enabled"], root["disabled"])
	}
	if root["count"] != int64(42) {
		t.Errorf("count = %v (%T)", root["count"], root["count"])
	}
	if root["ratio"] != 0.5 {
		t.Errorf("ratio = %v", root["ratio"])
	}
	if root["nothing"] != nil || root["empty"] != nil {
		t.Errorf("null = %v, empty = %v", root["nothing"], root["empty"])
	}
	if root["quoted"] != "a: b # c" {
		t.Errorf("quoted = %q", root["quoted"])
	}
	if root["single"] != "it's" {
		t.Errorf("single = %q", root["single"])
	}
	if !reflect.DeepEqual(root["bracketed"], []any{"a", "b c", int64(3)}) {
		t.Errorf("bracketed = %v", root["bracketed"])
	}
}

func TestParseYAMLReadsBlockScalars(t *testing.T) {
	text := `
literal: |
  one
  two
folded: >
  three
  four
stripped: |-
  five
`
	value, err := parseYAML(text)
	if err != nil {
		t.Fatalf("parseYAML: %v", err)
	}
	root := value.(map[string]any)

	if root["literal"] != "one\ntwo\n" {
		t.Errorf("literal = %q", root["literal"])
	}
	if root["folded"] != "three four\n" {
		t.Errorf("folded = %q", root["folded"])
	}
	if root["stripped"] != "five" {
		t.Errorf("stripped = %q", root["stripped"])
	}
}

func TestParseYAMLReadsAListOfMappingsAtOneIndent(t *testing.T) {
	text := `
items:
  - id: one
    on: tool
  - id: two
`
	value, err := parseYAML(text)
	if err != nil {
		t.Fatalf("parseYAML: %v", err)
	}
	items := value.(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", items)
	}
	if items[0].(map[string]any)["on"] != "tool" {
		t.Errorf("first = %v", items[0])
	}
	if items[1].(map[string]any)["id"] != "two" {
		t.Errorf("second = %v", items[1])
	}
}

func TestParseYAMLRefusesWhatItCannotRead(t *testing.T) {
	cases := map[string]string{
		"a tab in the indentation": "key:\n\tnested: value\n",
		"a duplicate key":          "key: one\nkey: two\n",
		"a second document":        "key: one\n---\nkey: two\n",
		"an unclosed mapping":      "key: { one: 2\n",
		"text after a value":       "key: \"one\" two\n",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseYAML(text); err == nil {
				t.Fatalf("parseYAML(%q) did not fail", text)
			}
		})
	}
}

func TestSplitFrontmatterSeparatesTheBlockFromTheBody(t *testing.T) {
	file := "\ufeff---\nname: Coding\n---\n\n# Body\n\ntext\n"
	fields, body, has, err := SplitFrontmatter(file)
	if err != nil {
		t.Fatalf("SplitFrontmatter: %v", err)
	}
	if !has {
		t.Fatal("the frontmatter was not found")
	}
	if fields["name"] != "Coding" {
		t.Errorf("name = %v", fields["name"])
	}
	if body != "\n# Body\n\ntext\n" {
		t.Errorf("body = %q", body)
	}
}

func TestSplitFrontmatterReportsAFileWithoutOne(t *testing.T) {
	_, body, has, err := SplitFrontmatter("# just a document\n")
	if err != nil || has || body == "" {
		t.Fatalf("has = %v, err = %v, body = %q", has, err, body)
	}
}
