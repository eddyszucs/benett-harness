package factories

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/frontmatter"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// /factory check lints a library and replays the fixtures of every factory.
//
// The replays are what makes a trigger testable before it is merged: a
// factory directory may carry tests/*.jsonl, and each file is a redacted
// trace that the trigger has to fire on and the closing steps have to
// satisfy. The same engine runs here, in the session and in the command
// line, so a fixture that passes in CI passes in a session.

// CheckFinding is one problem found by a check.
type CheckFinding struct {
	LintFinding
	Factory string `json:"factory"`
	File    string `json:"file,omitempty"`
}

// CheckResult is the answer of a library check.
type CheckResult struct {
	OK        bool           `json:"ok"`
	Factories int            `json:"factories"`
	Fixtures  int            `json:"fixtures"`
	Findings  []CheckFinding `json:"findings"`
}

// CheckLibrary lints every factory of a directory and replays its
// fixtures. sourceTool is the caller-supplied source classification
// for tool predicates (see ReplayOptions.SourceTool); it may be nil
// in tests that do not exercise source paths.
func CheckLibrary(root string, layer Layer, projectRoot string, sourceTool func(name string) bool) CheckResult {
	root = filepath.Clean(root)
	result := CheckResult{}

	entries, err := os.ReadDir(root)
	if err != nil {
		message := "the factory library was not found: " + root
		if !os.IsNotExist(err) {
			message = "cannot read the factory library " + root + ": " + err.Error()
		}
		result.Findings = append(result.Findings, CheckFinding{
			LintFinding: LintFinding{Level: LevelError, Rule: "library", Message: message},
			Factory:     "-",
		})
		return result
	}

	// The check reads a directory that may have arrived inside a
	// repository, so it applies the same rule as the loader: no link on
	// the final component, nothing outside the library, nothing that is
	// too large to be a playbook.
	// ResolveLinks, not filepath.EvalSymlinks: the latter does not
	// resolve Windows junctions, and the guard resolves each file
	// through junction-aware resolution.
	resolvedRoot, resolveErr := workspace.ResolveLinks(root)
	if resolveErr != nil {
		result.Findings = append(result.Findings, CheckFinding{
			LintFinding: LintFinding{Level: LevelError, Rule: "library", Message: "cannot resolve " + root + ": " + resolveErr.Error()},
			Factory:     "-",
		})
		return result
	}

	config, _, warnings := readProjectConfig(root)
	for _, warning := range warnings {
		result.Findings = append(result.Findings, CheckFinding{
			LintFinding: LintFinding{Level: LevelError, Rule: "config", Message: warning.Error()},
			Factory:     "-",
		})
	}

	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	ctx := parseContext{config: config}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := entry.Name()
		directory := filepath.Join(root, id)
		path := filepath.Join(directory, FileName)

		if err := factoryFileIsSafe(resolvedRoot, path); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			result.Findings = append(result.Findings, CheckFinding{
				LintFinding: LintFinding{Level: LevelError, Rule: "read", Message: "not read: " + err.Error()},
				Factory:     id,
				File:        path,
			})
			continue
		}

		data, err := readCapped(path, maxFactoryFileBytes)
		if err != nil {
			result.Findings = append(result.Findings, CheckFinding{
				LintFinding: LintFinding{Level: LevelError, Rule: "read", Message: "cannot read " + path + ": " + err.Error()},
				Factory:     id,
				File:        path,
			})
			continue
		}

		result.Factories++
		factory := ParseFactory(id, layer, path, directory, string(frontmatter.TrimByteOrderMark(data)), ctx)
		for _, finding := range factory.Lint {
			result.Findings = append(result.Findings, CheckFinding{LintFinding: finding, Factory: id, File: path})
		}

		for _, fixture := range fixturesOf(directory) {
			result.Fixtures++
			if err := factoryFileIsSafe(resolvedRoot, fixture); err != nil {
				result.Findings = append(result.Findings, CheckFinding{
					LintFinding: LintFinding{Level: LevelError, Rule: "fixture-read", Message: "not read: " + err.Error()},
					Factory:     id,
					File:        fixture,
				})
				continue
			}
			text, err := readCapped(fixture, maxFixtureBytes)
			if err != nil {
				result.Findings = append(result.Findings, CheckFinding{
					LintFinding: LintFinding{Level: LevelError, Rule: "fixture-read", Message: "cannot read " + fixture + ": " + err.Error()},
					Factory:     id,
					File:        fixture,
				})
				continue
			}
			events, errors := ParseTraceJSONL(string(text))
			for _, parseErr := range errors {
				result.Findings = append(result.Findings, CheckFinding{
					LintFinding: LintFinding{Level: LevelError, Rule: "fixture-jsonl", Message: filepath.Base(fixture) + ": " + parseErr.Error()},
					Factory:     id,
					File:        fixture,
				})
			}
			if len(errors) > 0 {
				continue
			}
			replay := ReplayDraft(&factory, events, ReplayOptions{Config: config, ProjectRoot: projectRoot, SourceTool: sourceTool})
			for _, finding := range replay.Findings {
				result.Findings = append(result.Findings, CheckFinding{
					LintFinding: LintFinding{Level: finding.Level, Rule: "replay", Message: filepath.Base(fixture) + ": " + finding.Message},
					Factory:     id,
					File:        fixture,
				})
			}
		}
	}

	result.OK = true
	for _, finding := range result.Findings {
		if finding.Level == LevelError {
			result.OK = false
			break
		}
	}
	return result
}

// fixturesOf returns the trace fixtures of a factory directory.
func fixturesOf(directory string) []string {
	tests := filepath.Join(directory, "tests")
	entries, err := os.ReadDir(tests)
	if err != nil {
		return nil
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		files = append(files, filepath.Join(tests, entry.Name()))
	}
	sort.Strings(files)
	return files
}

// RenderCheckResult renders a library check.
func RenderCheckResult(result CheckResult) string {
	lines := []string{"Factories check: " + itoa(result.Factories) + " factory(ies), " + itoa(result.Fixtures) + " fixture(s)"}
	if len(result.Findings) == 0 {
		lines = append(lines, "OK: lint and replay passed.")
		return strings.Join(lines, "\n")
	}
	for _, finding := range result.Findings {
		where := ""
		if finding.File != "" {
			where = " [" + finding.File + "]"
		}
		lines = append(lines, string(finding.Level)+" "+finding.Factory+" "+finding.Rule+": "+finding.Message+where)
	}
	if result.OK {
		lines = append(lines, "OK with warnings.")
	} else {
		errors := 0
		for _, finding := range result.Findings {
			if finding.Level == LevelError {
				errors++
			}
		}
		lines = append(lines, fmt.Sprintf("%d error(s).", errors))
	}
	return strings.Join(lines, "\n")
}
