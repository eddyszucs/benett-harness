package factories

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestEvaluatePredicateMatchesAToolCall(t *testing.T) {
	// The SourceTool is the composition root's wiring in miniature:
	// it answers from this harness's edit tools by declaration.
	ctx := PredicateContext{ProjectRoot: "/project", SourceTool: func(name string) bool {
		switch name {
		case "write_file", "edit_file", "apply_patch":
			return true
		default:
			return false
		}
	}}
	predicate := Predicate{On: "tool", Tools: []string{"write_file"}}

	event := Observed{Kind: KindTool, Phase: "before", Tool: "write_file", CallID: "call-1", Input: map[string]any{"path": "notes.txt"}}
	match, ok := EvaluatePredicate(predicate, event, ctx)
	if !ok {
		t.Fatal("the tool call did not match")
	}
	if match.Detail != "write_file notes.txt (call call-1)" {
		t.Errorf("detail = %q", match.Detail)
	}

	after := event
	after.Phase = "after"
	if _, ok := EvaluatePredicate(predicate, after, ctx); ok {
		t.Error("a tool predicate reads the call that is about to run, not its result")
	}

	other := event
	other.Tool = "read_file"
	if _, ok := EvaluatePredicate(predicate, other, ctx); ok {
		t.Error("a tool predicate matched another tool")
	}
}

func TestEvaluatePredicateClassifiesThePathOfASourceEdit(t *testing.T) {
	root := t.TempDir()
	ctx := PredicateContext{ProjectRoot: root}

	predicate := Predicate{
		On:    "tool",
		Tools: []string{"edit_file"},
		Path:  &PathSpec{Include: []string{"src/**"}, Exclude: []string{"**/*.md"}},
	}

	source := Observed{Kind: KindTool, Phase: "before", Tool: "edit_file", CallID: "c1",
		Input: map[string]any{"path": filepath.Join(root, "src", "main.go")}}
	if _, ok := EvaluatePredicate(predicate, source, ctx); !ok {
		t.Error("an edit of a source file did not match")
	}

	docs := Observed{Kind: KindTool, Phase: "before", Tool: "edit_file", CallID: "c2",
		Input: map[string]any{"path": filepath.Join(root, "src", "README.md")}}
	if _, ok := EvaluatePredicate(predicate, docs, ctx); ok {
		t.Error("the excluded path matched")
	}

	outside := Observed{Kind: KindTool, Phase: "before", Tool: "edit_file", CallID: "c3",
		Input: map[string]any{"path": filepath.Join(root, "docs", "guide.go")}}
	if _, ok := EvaluatePredicate(predicate, outside, ctx); ok {
		t.Error("a path outside the include globs matched")
	}
}

func TestEvaluatePredicateUsesTheSourceGlobsOfTheProject(t *testing.T) {
	root := t.TempDir()
	ctx := PredicateContext{ProjectRoot: root, Config: RepoConfig{Source: &PathSpec{Include: []string{"app/**"}}}}

	// A write to a path is classified even without a spec, because the
	// point of "the first edit" is the file.
	predicate := Predicate{On: "tool", Tools: []string{"write"}}
	event := Observed{Kind: KindTool, Phase: "before", Tool: "write", CallID: "c1",
		Input: map[string]any{"file_path": filepath.Join(root, "app", "main.go")}}
	if _, ok := EvaluatePredicate(predicate, event, ctx); !ok {
		t.Error("the default source globs did not apply")
	}

	notes := Observed{Kind: KindTool, Phase: "before", Tool: "write", CallID: "c2",
		Input: map[string]any{"file_path": filepath.Join(root, "notes.txt")}}
	if _, ok := EvaluatePredicate(predicate, notes, ctx); ok {
		t.Error("a file outside the default source globs matched")
	}
}

func TestEvaluatePredicateMatchesAShellCommand(t *testing.T) {
	ctx := PredicateContext{ProjectRoot: "/project"}
	predicate := Predicate{On: "shell", Command: `(?i)^git (add|commit|push|tag)`}

	event := Observed{Kind: KindShell, CallID: "c1", Command: "git push origin main", Cwd: "/project"}
	if _, ok := EvaluatePredicate(predicate, event, ctx); !ok {
		t.Error("the git command did not match")
	}
	event.Command = "ls -la"
	if _, ok := EvaluatePredicate(predicate, event, ctx); ok {
		t.Error("an unrelated command matched")
	}
}

func TestEvaluatePredicateReadsAShellResult(t *testing.T) {
	ctx := PredicateContext{ProjectRoot: "/project"}
	predicate := Predicate{On: "shell.result", Command: `(?i)test`, Exit: intPtr(0)}

	event := Observed{Kind: KindResult, CallID: "c1", Command: "go test ./...", Exit: 0, Output: "ok"}
	if _, ok := EvaluatePredicate(predicate, event, ctx); !ok {
		t.Error("a passing test run did not match")
	}
	event.Exit = 1
	if _, ok := EvaluatePredicate(predicate, event, ctx); ok {
		t.Error("a failing test run matched exit: 0")
	}

	inverted := Predicate{On: "shell.result", Command: `(?i)git diff`, Negate: true,
		Output: `(?i)secret|password`}
	clean := Observed{Kind: KindResult, Command: "git diff", Exit: 0, Output: "+ func main() {}"}
	if _, ok := EvaluatePredicate(inverted, clean, ctx); !ok {
		t.Error("negate: true did not match a clean diff")
	}
	leaky := Observed{Kind: KindResult, Command: "git diff", Exit: 0, Output: "+password = hunter2"}
	if _, ok := EvaluatePredicate(inverted, leaky, ctx); ok {
		t.Error("negate: true matched a diff that contains the excluded output")
	}
}

func TestEvaluatePredicateReadsTheWorkingTree(t *testing.T) {
	ctx := PredicateContext{ProjectRoot: "/project", VCS: &VCSState{Dirty: true, Branch: "main"}}
	predicate := Predicate{On: "vcs", Dirty: boolPtr(true)}

	event := Observed{Kind: KindVCS, Dirty: true, Branch: "main"}
	if _, ok := EvaluatePredicate(predicate, event, ctx); !ok {
		t.Error("a dirty tree did not match")
	}
	event.Dirty = false
	if _, ok := EvaluatePredicate(predicate, event, ctx); ok {
		t.Error("a clean tree matched dirty: true")
	}

	branch := Predicate{On: "vcs", Branch: `^main$`}
	event.Dirty = true
	if _, ok := EvaluatePredicate(branch, event, ctx); !ok {
		t.Error("the branch did not match")
	}
}

func TestEvaluatePredicateRequiresTheWorkingTree(t *testing.T) {
	predicate := Predicate{
		On:      "shell",
		Command: `(?i)^git commit`,
		Require: []Requirement{{VCS: &VCSCondition{Dirty: boolPtr(true)}}},
	}
	event := Observed{Kind: KindShell, Command: "git commit -m x", Cwd: "/project"}

	if _, ok := EvaluatePredicate(predicate, event, PredicateContext{ProjectRoot: "/project"}); ok {
		t.Error("a requirement matched without an observed working tree")
	}
	if _, ok := EvaluatePredicate(predicate, event, PredicateContext{ProjectRoot: "/project",
		VCS: &VCSState{Dirty: false}}); ok {
		t.Error("a requirement matched a clean tree")
	}
	if _, ok := EvaluatePredicate(predicate, event, PredicateContext{ProjectRoot: "/project",
		VCS: &VCSState{Dirty: true}}); !ok {
		t.Error("a requirement did not match a dirty tree")
	}
}

func TestPathsForReadsTheNamesTheToolsUse(t *testing.T) {
	root := t.TempDir()
	absolute := filepath.Join(root, "src", "main.go")

	for _, key := range []string{"path", "file_path", "filePath", "file"} {
		event := Observed{Kind: KindTool, Input: map[string]any{key: absolute}}
		paths := PathsFor(event, root)
		if len(paths) != 1 || paths[0] != "src/main.go" {
			t.Errorf("PathsFor(%q) = %v, want src/main.go", key, paths)
		}
	}

	event := Observed{Kind: KindTool, Input: map[string]any{"paths": []any{absolute, "notes.txt"}}}
	paths := PathsFor(event, root)
	if len(paths) != 2 || paths[1] != "notes.txt" {
		t.Errorf("PathsFor(paths) = %v", paths)
	}

	if runtime.GOOS == "windows" {
		if got := ToProjectRelative(root, filepath.Join(root, "SRC", "Main.go")); got != "SRC/Main.go" {
			t.Errorf("ToProjectRelative = %q", got)
		}
	}

	outside := PathsFor(Observed{Kind: KindTool, Input: map[string]any{"path": "/elsewhere/file.go"}}, root)
	if len(outside) != 1 || outside[0] != "/elsewhere/file.go" {
		t.Errorf("a path outside the project stays absolute: %v", outside)
	}
}
