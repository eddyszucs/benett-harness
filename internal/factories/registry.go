package factories

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/discovery"
	"github.com/eddyszucs/benett-harness/internal/frontmatter"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// The registry reads the three libraries and decides which factories a
// session may use.
//
// A factory of the project replaces a factory of the user with the same id,
// and a factory of the user replaces one that ships inside the binary: the
// nearest file wins, the same rule the instruction chain follows.
//
// Two things stop a factory from being injected without asking. A project
// factory is untrusted until the user approves that exact content in that
// project — a repository cannot approve itself — and every factory that a
// linter refuses is unusable until it is fixed.

//go:embed shipped/*/SKILL.md
var shippedLibrary embed.FS

// RegistryOptions configures a registry.
type RegistryOptions struct {
	// ProjectRoot is the directory of the session, used for the lint and
	// for the explanation of a path.
	ProjectRoot string

	// ProjectDir is the factory library of the project. Empty means the
	// project contributes nothing: an untrusted project is not read.
	ProjectDir string

	// GlobalDir is the factory library of the user.
	GlobalDir string

	// Approvals are the hashes the user approved for this project, by
	// factory id.
	Approvals map[string]string

	// KnownSkillIDs are the skill names of the session, for the lint that
	// reports a shadowed id.
	KnownSkillIDs []string

	// Log receives the remarks of the loader.
	Log func(level, message string)
}

// Registry holds the factories of a session.
type Registry struct {
	factories  map[string]*Factory
	collisions map[string]Layer
	config     RepoConfig
	rawConfig  map[string]any
	warnings   []error
	log        func(level, message string)
}

// LoadRegistry reads the three libraries.
//
// One broken factory does not stop a session: it is skipped, reported, and
// the others load.
func LoadRegistry(opts RegistryOptions) (*Registry, error) {
	registry := &Registry{
		factories:  map[string]*Factory{},
		collisions: map[string]Layer{},
		log:        opts.Log,
	}

	config, raw, warnings := readProjectConfig(opts.ProjectDir)
	registry.config = config
	registry.rawConfig = raw
	registry.warnings = append(registry.warnings, warnings...)

	layers := []struct {
		layer Layer
		dir   string
	}{
		{layer: LayerBuiltin},
		{layer: LayerGlobal, dir: opts.GlobalDir},
		{layer: LayerProject, dir: opts.ProjectDir},
	}

	ctx := parseContext{config: config, knownSkillIDs: opts.KnownSkillIDs}

	for _, source := range layers {
		found, err := scanLibrary(source.layer, source.dir, ctx, opts.Log)
		if err != nil {
			return nil, err
		}
		for _, factory := range found {
			if previous, exists := registry.factories[factory.ID]; exists {
				registry.collisions[factory.ID] = previous.Layer
				registry.remark("debug", fmt.Sprintf("the factory id %s in the %s library replaces the %s one",
					factory.ID, factory.Layer, previous.Layer))
			}
			registry.factories[factory.ID] = factory
		}
	}

	// A project may switch a global factory off, and only a global one:
	// it cannot switch off a factory of the user that it did not see, and
	// it cannot switch off its own (it would just delete the file).
	for _, id := range config.Disable {
		factory, exists := registry.factories[id]
		if !exists || factory.Layer != LayerGlobal {
			continue
		}
		factory.Disabled = true
		factory.Usable = false
		factory.UnusableReason = "disabled by the project configuration"
	}

	for _, factory := range registry.factories {
		switch factory.Layer {
		case LayerBuiltin, LayerGlobal:
			if missing := missingKeys(factory.Requires, raw, config); len(missing) > 0 {
				for i, key := range missing {
					missing[i] = safeForMessage(key)
				}
				factory.Usable = false
				factory.UnusableReason = "the project configuration is missing: " + strings.Join(missing, ", ")
			}
		case LayerProject:
			approved := opts.Approvals[factory.ID]
			factory.Trusted = approved != "" && approved == factory.Hash
			switch {
			case !factory.Valid:
				factory.Usable = false
				factory.UnusableReason = "lint errors"
			case !factory.Trusted:
				factory.Usable = false
				factory.UnusableReason = "untrusted in this project"
			default:
				factory.Usable = true
				factory.UnusableReason = ""
			}
		}

		if replaced, ok := registry.collisions[factory.ID]; ok {
			factory.CollisionWith = replaced
		}
	}

	return registry, nil
}

// readProjectConfig reads the config.json of the project's library.
//
// The file describes the project: its source globs, the commands that run
// its checks, and the global factories it does not want. It cannot approve
// a factory, because a repository cannot approve itself; the key is not
// read, and a file that carries one is not made more powerful by it.
func readProjectConfig(projectDir string) (RepoConfig, map[string]any, []error) {
	var warnings []error
	empty := map[string]any{}

	if projectDir == "" {
		return RepoConfig{}, empty, nil
	}

	path := filepath.Join(projectDir, "config.json")

	// A library that is not there has no configuration, and that is not a
	// warning: most sessions have no factory library at all.
	if _, err := os.Stat(projectDir); err != nil {
		if os.IsNotExist(err) {
			return RepoConfig{}, empty, nil
		}
		warnings = append(warnings, fmt.Errorf("read the factory library %s: %w", projectDir, err))
		return RepoConfig{}, empty, warnings
	}

	// The configuration is third-party input too: a link inside the
	// library, or a file too large to be a configuration, is refused
	// before it is read. A library that cannot be resolved is not read at
	// all: a check that cannot run is not a check that passed.
	// ResolveLinks, not filepath.EvalSymlinks: the latter does not
	// resolve Windows junctions, and the guard resolves the file
	// through junction-aware resolution.
	root, rootErr := workspace.ResolveLinks(projectDir)
	if rootErr != nil {
		warnings = append(warnings, fmt.Errorf("the factory configuration %s is not read: the library cannot be resolved: %w", path, rootErr))
		return RepoConfig{}, empty, warnings
	}
	if err := factoryFileIsSafe(root, path); err != nil {
		if os.IsNotExist(err) {
			return RepoConfig{}, empty, nil
		}
		warnings = append(warnings, fmt.Errorf("the factory configuration %s is not read: %w", path, err))
		return RepoConfig{}, empty, warnings
	}

	data, err := readCapped(path, maxConfigFileBytes)
	if err != nil {
		if !os.IsNotExist(err) {
			warnings = append(warnings, fmt.Errorf("read the factory configuration %s: %w", path, err))
		}
		return RepoConfig{}, empty, warnings
	}
	data = frontmatter.TrimByteOrderMark(data)
	if strings.TrimSpace(string(data)) == "" {
		return RepoConfig{}, empty, nil
	}

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		warnings = append(warnings, fmt.Errorf("parse the factory configuration %s: %w", path, err))
		return RepoConfig{}, empty, warnings
	}

	config := RepoConfig{}
	if value, ok := raw["disable"]; ok {
		if list, ok := stringSlice(value); ok {
			config.Disable = list
		} else {
			warnings = append(warnings, fmt.Errorf("the factory configuration %s: disable must be a list of ids", path))
		}
	}
	if value, ok := raw["source"]; ok {
		if record, ok := value.(map[string]any); ok {
			spec := &PathSpec{}
			if include, ok := stringSlice(record["include"]); ok {
				spec.Include = include
			}
			if exclude, ok := stringSlice(record["exclude"]); ok {
				spec.Exclude = exclude
			}
			if len(spec.Include) > 0 || len(spec.Exclude) > 0 {
				config.Source = spec
			}
		} else {
			warnings = append(warnings, fmt.Errorf("the factory configuration %s: source must be an object", path))
		}
	}
	if value, ok := raw["commands"]; ok {
		if record, ok := value.(map[string]any); ok {
			commands := map[string]string{}
			for key, entry := range record {
				if text, ok := entry.(string); ok {
					commands[key] = text
				}
			}
			config.Commands = commands
		} else {
			warnings = append(warnings, fmt.Errorf("the factory configuration %s: commands must be an object", path))
		}
	}

	return config, raw, warnings
}

// Bounds on what a factory library may make the harness read.
//
// A factory library can arrive inside a repository, so a file in it is
// third-party input: a file that is a device, a named pipe or a gigabyte of
// text must not be read into the session. The bounds are generous for a
// playbook, which is prose.
const (
	// maxFactoryFileBytes is the largest factory file that is read. It is
	// the same cap discovery applies by default.
	maxFactoryFileBytes = 256 * 1024

	// maxConfigFileBytes is the largest library configuration that is
	// read.
	maxConfigFileBytes = 1024 * 1024

	// maxFixtureBytes is the largest replay fixture that is read.
	maxFixtureBytes = 8 * 1024 * 1024
)

// scanLibrary reads one library.
func scanLibrary(layer Layer, dir string, ctx parseContext, log func(level, message string)) ([]*Factory, error) {
	if layer == LayerBuiltin {
		return readShippedLibrary(ctx, log)
	}

	var factories []*Factory
	err := discovery.Scan(discovery.Options{
		Root:         dir,
		Kind:         "factory library",
		Item:         "factory",
		Dirs:         true,
		Extensions:   []string{".md"},
		File:         FileName,
		MaxFileBytes: maxFactoryFileBytes,
		Exclude: func(name string, isDir bool) bool {
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "config.json" {
				return true
			}
			// A single-file factory is allowed the way a single-file
			// skill is: <root>/<id>.md.
			return !isDir && name == FileName
		},
		Policy: discovery.PolicyWarn,
		Warn: func(err error) {
			if log != nil {
				log("warn", err.Error())
			}
		},
	}, func(entry discovery.Entry) error {
		factory := ParseFactory(entry.ID, layer, entry.Path, entry.Dir, string(frontmatter.TrimByteOrderMark(entry.Data)), ctx)
		if !factory.Valid && log != nil {
			log("warn", "the factory "+entry.ID+" has lint errors and is not usable")
		}
		factories = append(factories, &factory)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return factories, nil
}

// factoryFileIsSafe reports whether a file of a library may be read.
//
// A library that arrives inside a repository is third-party input. The rule
// lives in package discovery: a link whose final component is a link, and a
// path that resolves outside the library through a linked directory or a
// junction, are refused.
func factoryFileIsSafe(root, path string) error {
	return discovery.SafeFile(root, path)
}

// readCapped reads a file and refuses one that is larger than the limit.
func readCapped(path string, limit int64) ([]byte, error) {
	return discovery.ReadCapped(path, limit)
}

// readShippedLibrary reads the factories that ship inside the binary.
func readShippedLibrary(ctx parseContext, log func(level, message string)) ([]*Factory, error) {
	entries, err := shippedLibrary.ReadDir("shipped")
	if err != nil {
		return nil, fmt.Errorf("read the shipped factories: %w", err)
	}

	var factories []*Factory
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		path := "shipped/" + id + "/" + FileName
		data, err := shippedLibrary.ReadFile(path)
		if err != nil {
			if log != nil {
				log("warn", "cannot read the shipped factory "+id+": "+err.Error())
			}
			continue
		}
		factory := ParseFactory(id, LayerBuiltin, path, "shipped/"+id, string(data), ctx)
		factory.Usable = factory.Valid
		if !factory.Valid {
			factory.UnusableReason = "lint errors"
			if log != nil {
				log("warn", "the shipped factory "+id+" does not pass its own lint")
			}
		}
		factories = append(factories, &factory)
	}
	return factories, nil
}

// All returns every factory, sorted by id.
func (r *Registry) All() []*Factory {
	out := make([]*Factory, 0, len(r.factories))
	for _, factory := range r.factories {
		out = append(out, factory)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get returns a factory by id.
func (r *Registry) Get(id string) (*Factory, bool) {
	factory, ok := r.factories[id]
	return factory, ok
}

// Matchable returns the factories a trigger may activate.
func (r *Registry) Matchable() []*Factory {
	var out []*Factory
	for _, factory := range r.All() {
		if factory.Usable && factory.Trusted {
			out = append(out, factory)
		}
	}
	return out
}

// Config returns the project's factory configuration.
func (r *Registry) Config() RepoConfig {
	return r.config
}

// Warnings returns the problems found while the libraries were read.
func (r *Registry) Warnings() []error {
	return r.warnings
}

// Collisions returns the ids a nearer library replaced.
func (r *Registry) Collisions() map[string]Layer {
	out := make(map[string]Layer, len(r.collisions))
	for id, layer := range r.collisions {
		out[id] = layer
	}
	return out
}

// Lint reports every finding of every factory, plus the collisions and the
// factories that the project configuration made unusable.
func (r *Registry) Lint() []LintFinding {
	var findings []LintFinding
	for _, factory := range r.All() {
		for _, finding := range factory.Lint {
			findings = append(findings, LintFinding{
				Level:   finding.Level,
				Rule:    finding.Rule,
				Message: factory.ID + ": " + finding.Message,
			})
		}
	}
	for id, replaced := range r.collisions {
		winner, ok := r.factories[id]
		if !ok || winner.Layer != LayerProject || replaced == LayerBuiltin {
			continue
		}
		findings = append(findings, LintFinding{
			Level:   LevelError,
			Rule:    "collision",
			Message: id + ": the project factory replaces the " + string(replaced) + " one",
		})
	}
	for _, factory := range r.All() {
		if factory.Layer == LayerProject {
			continue
		}
		if factory.Usable || !strings.HasPrefix(factory.UnusableReason, "the project configuration is missing") {
			continue
		}
		findings = append(findings, LintFinding{
			Level:   LevelError,
			Rule:    "requires",
			Message: factory.ID + ": " + factory.UnusableReason,
		})
	}
	return findings
}

// missingKeys reports the required configuration keys a factory does not
// find in the project.
func missingKeys(requires []string, raw map[string]any, config RepoConfig) []string {
	_ = config
	var missing []string
	for _, key := range requires {
		if !hasConfigKey(raw, key) {
			missing = append(missing, key)
		}
	}
	return missing
}

// hasConfigKey reports whether a dotted key is present.
func hasConfigKey(raw map[string]any, dotted string) bool {
	var current any = raw
	for _, part := range strings.Split(dotted, ".") {
		record, ok := current.(map[string]any)
		if !ok {
			return false
		}
		current, ok = record[part]
		if !ok {
			return false
		}
	}
	return current != nil
}

// remark reports a message of the loader.
func (r *Registry) remark(level, message string) {
	if r.log != nil {
		r.log(level, message)
	}
}

// stringSlice reads a JSON list of strings.
func stringSlice(value any) ([]string, bool) {
	entries, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		text, ok := entry.(string)
		if !ok {
			return nil, false
		}
		out = append(out, text)
	}
	return out, true
}
