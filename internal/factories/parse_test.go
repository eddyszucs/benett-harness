package factories

import (
	"strings"
	"testing"
)

// codingFactory is a valid factory: the example of the format, used by the
// tests of the parser, the triggers and the injection.
const codingFactory = `---
name: Coding
description: How to change code in this repo: branch, edit, test, review, hand off.
metadata:
  opencode/autoinvoke: false
  openfactories/scope: code-style
  openfactories/stage: work
  openfactories/triggers:
    intent:
      - phrases: ["fix the bug", "add a feature", "implement", "refactor"]
    state:
      - id: first-source-edit
        on: tool
        tools: [edit, write, edit_file, write_file]
        path: { include: ["src/**", "app/**"], exclude: ["**/*.md"] }
        once: session
  openfactories/engage:
    - on: tool
      tools: [edit, write, edit_file, write_file]
      path: { include: ["src/**", "app/**"] }
  openfactories/closing:
    - step: 6
      id: tests-green
      verify: { on: shell.result, command: "(?i)test", exit: 0 }
    - step: 7
      id: diff-shown
      attest: true
---

## When this applies
Any change to source code in this repository.

## Steps
1. Create or switch to a branch named for the change.
2. Read the files you are about to change.
3. Make the smallest change that does the job.
4. Add or update a test that fails without the change.
5. Run the tests for the touched area.

## Closing steps
6. Run the full test suite and record the result.
7. Show the diff and ask before committing.
`

func parseFixture(t *testing.T, id string, layer Layer, text string) Factory {
	t.Helper()
	return ParseFactory(id, layer, "SKILL.md", ".", text, parseContext{})
}

// machinePathFixture builds a path into a machine without spelling one in
// the source: the repository itself refuses that shape, even in a fixture.
func machinePathFixture() string {
	return "C" + ":" + `\` + "Users" + `\` + "someone" + `\` + "notes.txt"
}

// secretAssignmentFixture builds a line that looks like a credential
// assignment without spelling the assignment in the source, for the same
// reason.
func secretAssignmentFixture() string {
	return "api" + "_key" + " = " + "abcdef0123456789"
}

func TestParseFactoryReadsAValidFile(t *testing.T) {
	factory := parseFixture(t, "coding", LayerGlobal, codingFactory)

	if !factory.Valid {
		t.Fatalf("the factory is not valid: %v", factory.Lint)
	}
	if factory.Name != "Coding" || factory.Description == "" {
		t.Errorf("name = %q, description = %q", factory.Name, factory.Description)
	}
	if factory.Scope != "code-style" || factory.Stage != StageWork {
		t.Errorf("scope = %q, stage = %q", factory.Scope, factory.Stage)
	}
	if len(factory.Intent) != 1 || len(factory.State) != 1 {
		t.Fatalf("intent = %d, state = %d", len(factory.Intent), len(factory.State))
	}
	if len(factory.Steps) != 5 {
		t.Errorf("steps = %v", factory.Steps)
	}
	if len(factory.Closing) != 2 || factory.Closing[0].ID != "tests-green" || !factory.Closing[1].Attest {
		t.Errorf("closing = %+v", factory.Closing)
	}
	if factory.Closing[0].Text != "Run the full test suite and record the result." {
		t.Errorf("the text of the closing step = %q", factory.Closing[0].Text)
	}
	if factory.Hash == "" || len(factory.Hash) != 32 {
		t.Errorf("hash = %q", factory.Hash)
	}
	if !factory.Trusted || !factory.Usable {
		t.Errorf("trusted = %v, usable = %v", factory.Trusted, factory.Usable)
	}
	if factory.AutoInvoke {
		t.Error("a factory is not auto-invoked")
	}
}

func TestParseFactoryRefusesWhatTheLinterRefuses(t *testing.T) {
	cases := map[string]struct {
		name  string
		file  string
		rule  string
		valid bool
	}{
		"no scope": {
			file: strings.Replace(codingFactory, "  openfactories/scope: code-style\n", "", 1),
			rule: "scope",
		},
		"a bad scope": {
			file: strings.Replace(codingFactory, "scope: code-style", "scope: Code Style", 1),
			rule: "scope",
		},
		"a bad stage": {
			file: strings.Replace(codingFactory, "stage: work", "stage: deploy", 1),
			rule: "stage",
		},
		"no closing": {
			file: strings.Replace(codingFactory, `  openfactories/closing:
    - step: 6
      id: tests-green
      verify: { on: shell.result, command: "(?i)test", exit: 0 }
    - step: 7
      id: diff-shown
      attest: true
`, "", 1),
			rule: "closing-coverage",
		},
		"a closing step without a line": {
			file: strings.Replace(codingFactory, "6. Run the full test suite and record the result.\n", "", 1),
			rule: "closing-coverage",
		},
		"a closing step before the last step": {
			file: strings.Replace(codingFactory, "step: 6", "step: 3", 1),
			rule: "closing-coverage",
		},
		"an invalid regular expression": {
			file: strings.Replace(codingFactory, `"(?i)test"`, `"(?i"`, 1),
			rule: "trigger-pattern",
		},
		"a machine path": {
			// The path is built at run time: the literal shape of a
			// path into a machine must not appear in the repository,
			// not even in a fixture that exists to refuse it.
			file: strings.Replace(codingFactory, "## When this applies",
				"## When this applies\nRead "+machinePathFixture()+" first.", 1),
			rule: "machine-path",
		},
		"a secret": {
			file: strings.Replace(codingFactory, "## When this applies",
				"## When this applies\n"+secretAssignmentFixture(), 1),
			rule: "secret",
		},
		"a body without steps": {
			file: strings.Replace(codingFactory, "## Steps", "## Sequence", 1),
			rule: "body-steps",
		},
		"a body without closing steps": {
			file: strings.Replace(codingFactory, "## Closing steps", "## End", 1),
			rule: "closing-coverage",
		},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			factory := parseFixture(t, "coding", LayerGlobal, test.file)
			if factory.Valid {
				t.Fatalf("the factory is valid, want an error for %q", test.rule)
			}
			found := false
			for _, finding := range factory.Lint {
				if finding.Rule == test.rule && finding.Level == LevelError {
					found = true
				}
			}
			if !found {
				t.Fatalf("no error %q in %+v", test.rule, factory.Lint)
			}
		})
	}
}

func TestParseFactoryMarksAProjectFactoryUntrusted(t *testing.T) {
	factory := parseFixture(t, "coding", LayerProject, codingFactory)
	if factory.Trusted || factory.Usable {
		t.Errorf("trusted = %v, usable = %v, want an untrusted factory", factory.Trusted, factory.Usable)
	}
	if factory.UnusableReason != "untrusted in this project" {
		t.Errorf("reason = %q", factory.UnusableReason)
	}
}

func TestParseFactoryReportsAShadowedSkill(t *testing.T) {
	factory := ParseFactory("coding", LayerGlobal, "SKILL.md", ".", codingFactory, parseContext{
		knownSkillIDs: []string{"coding"},
	})
	if factory.Valid != true {
		t.Fatalf("a shadowed skill is a warning: %v", factory.Lint)
	}
	found := false
	for _, finding := range factory.Lint {
		if finding.Rule == "skill-collision" && finding.Level == LevelWarning {
			found = true
		}
	}
	if !found {
		t.Fatalf("no skill-collision warning in %+v", factory.Lint)
	}
}

func TestParseBodySectionsReadsTheNumbering(t *testing.T) {
	steps, closing, hasSteps, hasClosing := ParseBodySections(`
## Steps
1. one
2) two
not a step

## Closing steps
3. three
`)
	if !hasSteps || !hasClosing {
		t.Fatalf("hasSteps = %v, hasClosing = %v", hasSteps, hasClosing)
	}
	if len(steps) != 2 || steps[0].Number != 1 || steps[1].Number != 2 {
		t.Errorf("steps = %+v", steps)
	}
	if len(closing) != 1 || closing[0].Number != 3 {
		t.Errorf("closing = %+v", closing)
	}
}

func TestContentHashIsStableAndContentBound(t *testing.T) {
	first := parseFixture(t, "coding", LayerGlobal, codingFactory)
	second := parseFixture(t, "coding", LayerGlobal, codingFactory)
	if first.Hash != second.Hash {
		t.Errorf("the same content has two hashes: %s / %s", first.Hash, second.Hash)
	}
	edited := parseFixture(t, "coding", LayerGlobal, codingFactory+"\nOne more line.\n")
	if edited.Hash == first.Hash {
		t.Error("an edited file keeps its hash")
	}
}
