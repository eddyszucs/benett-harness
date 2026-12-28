package app

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// This file is the part of the composition root that knows about factories
// and nothing else: the names of the skills, the state of the working tree,
// and the host-free check of a library.

// skillNames returns the names of the skills of a session.
//
// The factory linter reports a factory whose id is also the name of a
// skill: the model would see two things with one name, and the one it
// reaches for is not the one the user meant.
func skillNames(registry *skills.Registry) []string {
	if registry == nil {
		return nil
	}
	list := registry.List()
	names := make([]string, 0, len(list))
	for _, skill := range list {
		names = append(names, skill.Name)
	}
	return names
}

// workingTree returns a sampler of the state of the working tree.
//
// A vcs predicate asks whether the tree is dirty and which branch is out,
// and the answer is read from git when it is asked for: a session without a
// vcs predicate never spawns a git process, and a session with one samples
// at most once a second.
func workingTree(workDir string) func() (*factories.VCSState, error) {
	return func() (*factories.VCSState, error) {
		branch, err := gitOutput(workDir, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			// A directory that is not a repository has no state, and a
			// vcs predicate that cannot hold is not an error.
			return nil, nil //nolint:nilerr // the absence of a repository is an answer, not a failure
		}
		status, err := gitOutput(workDir, "status", "--porcelain")
		if err != nil {
			return nil, err
		}
		return &factories.VCSState{Dirty: strings.TrimSpace(status) != "", Branch: branch}, nil
	}
}

// gitOutput runs one git command in a directory.
func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// CheckFactories lints a library and replays its fixtures, without a
// session and without a model.
//
// It is the command to run in CI before a trigger or a closing step is
// merged: the same parser and the same replay engine as the session, so a
// fixture that passes here passes there. The path defaults to the factory
// library of the project.
func CheckFactories(stdout io.Writer, path, projectRoot string, asJSON bool) error {
	if projectRoot == "" {
		projectRoot = "."
	}
	if absolute, err := filepath.Abs(projectRoot); err == nil {
		projectRoot = absolute
	}
	if path == "" {
		path = filepath.Join(projectRoot, ".benett", "factories")
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(projectRoot, path)
	}

	// The `requires` lint depends on the layer: a user factory declares
	// the project facts it needs, a project factory has them. The
	// library of the project is checked as the project's; any other
	// directory is checked as a user library.
	layer := factories.LayerGlobal
	if workspace.DirectoryKey(path) == workspace.DirectoryKey(filepath.Join(projectRoot, ".benett", "factories")) {
		layer = factories.LayerProject
	}

	// The replay's source classification is answered from the
	// built-in tools' declarations: the check command has no
	// session registry, and the roster is the declaration source.
	result := factories.CheckLibrary(path, layer, projectRoot, func(name string) bool {
		pol, ok := tools.BuiltinPolicies()[name]
		return ok && pol.Edit
	})
	if asJSON {
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("render the factory check: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
	} else {
		fmt.Fprintln(stdout, factories.RenderCheckResult(result))
	}

	if !result.OK {
		return fmt.Errorf("the factory library has errors")
	}
	return nil
}
