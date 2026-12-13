package factories

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFactoryFile(t *testing.T, dir, id, text string) {
	t.Helper()
	path := filepath.Join(dir, id)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, FileName), []byte(text), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func writeConfigFile(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(text), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func factoryWith(t *testing.T, id string, edit func(string) string) string {
	t.Helper()
	text := strings.Replace(codingFactory, "name: Coding", "name: "+id, 1)
	if edit != nil {
		text = edit(text)
	}
	return text
}

func TestRegistryLoadsTheShippedFactories(t *testing.T) {
	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	for _, id := range []string{"metafactory-new", "metafactory-mine"} {
		factory, ok := registry.Get(id)
		if !ok {
			t.Fatalf("the shipped factory %q is not there", id)
		}
		if !factory.Valid || !factory.Usable || factory.Layer != LayerBuiltin {
			t.Errorf("%s: valid = %v, usable = %v, layer = %q", id, factory.Valid, factory.Usable, factory.Layer)
		}
	}
}

func TestRegistryLetsTheNearestLibraryWin(t *testing.T) {
	project := t.TempDir()
	global := t.TempDir()

	writeFactoryFile(t, global, "coding", factoryWith(t, "coding", nil))
	writeFactoryFile(t, project, "coding", factoryWith(t, "coding", func(text string) string {
		return strings.Replace(text, "openfactories/stage: work", "openfactories/stage: verify", 1)
	}))

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: project, ProjectDir: project, GlobalDir: global})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	factory, ok := registry.Get("coding")
	if !ok {
		t.Fatal("the factory is not there")
	}
	if factory.Layer != LayerProject || factory.Stage != StageVerify {
		t.Fatalf("the project factory did not win: %+v", factory)
	}
	if factory.CollisionWith != LayerGlobal {
		t.Errorf("collision = %q, want global", factory.CollisionWith)
	}

	collisions := 0
	for _, finding := range registry.Lint() {
		if finding.Rule == "collision" && finding.Level == LevelError {
			collisions++
		}
	}
	if collisions != 1 {
		t.Errorf("collision findings = %d, want 1", collisions)
	}
}

func TestRegistryHonoursTheProjectDisableList(t *testing.T) {
	project := t.TempDir()
	global := t.TempDir()
	writeFactoryFile(t, global, "publisher", factoryWith(t, "publisher", func(text string) string {
		return strings.Replace(text, "scope: code-style", "scope: vcs-publish", 1)
	}))
	writeConfigFile(t, project, `{"disable": ["publisher"]}`)

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: project, ProjectDir: project, GlobalDir: global})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	factory, ok := registry.Get("publisher")
	if !ok {
		t.Fatal("the factory disappeared instead of being disabled")
	}
	if factory.Usable || !factory.Disabled {
		t.Errorf("usable = %v, disabled = %v", factory.Usable, factory.Disabled)
	}
	if factory.UnusableReason != "disabled by the project configuration" {
		t.Errorf("reason = %q", factory.UnusableReason)
	}
}

func TestRegistryRefusesAGlobalFactoryWithoutItsProjectFacts(t *testing.T) {
	project := t.TempDir()
	global := t.TempDir()
	writeFactoryFile(t, global, "publisher", factoryWith(t, "publisher", func(text string) string {
		return strings.Replace(text, "  openfactories/stage: work",
			"  openfactories/stage: work\n  openfactories/requires: [\"source\", \"commands.test\"]", 1)
	}))
	writeConfigFile(t, project, `{"source": {"include": ["src/**"]}}`)

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: project, ProjectDir: project, GlobalDir: global})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	found, ok := registry.Get("publisher")
	if !ok {
		t.Fatal("the factory is not there")
	}
	if found.Usable {
		t.Fatal("a factory missing a required key is usable")
	}
	if !strings.Contains(found.UnusableReason, "commands.test") {
		t.Errorf("reason = %q", found.UnusableReason)
	}
	for _, candidate := range registry.Matchable() {
		if candidate.ID == "publisher" {
			t.Error("an unusable factory is matchable")
		}
	}
}

func TestRegistryTrustsAProjectFactoryOnlyAfterAnApproval(t *testing.T) {
	project := t.TempDir()
	writeFactoryFile(t, project, "coding", factoryWith(t, "coding", nil))

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: project, ProjectDir: project})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	factory, _ := registry.Get("coding")
	if factory.Trusted || factory.Usable {
		t.Fatalf("an unapproved project factory is trusted: %+v", factory)
	}

	registry, err = LoadRegistry(RegistryOptions{
		ProjectRoot: project,
		ProjectDir:  project,
		Approvals:   map[string]string{"coding": factory.Hash},
	})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	approved, _ := registry.Get("coding")
	if !approved.Trusted || !approved.Usable {
		t.Fatalf("an approved project factory is not usable: %+v", approved)
	}

	// An edit invalidates the approval: the hash is the identity of what
	// the user read.
	writeFactoryFile(t, project, "coding", factoryWith(t, "coding", func(text string) string {
		return text + "\nOne more line.\n"
	}))
	registry, err = LoadRegistry(RegistryOptions{
		ProjectRoot: project,
		ProjectDir:  project,
		Approvals:   map[string]string{"coding": factory.Hash},
	})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	edited, _ := registry.Get("coding")
	if edited.Trusted {
		t.Error("an edited project factory kept its approval")
	}
}

func TestRegistrySkipsABrokenFileAndKeepsTheRest(t *testing.T) {
	project := t.TempDir()
	writeFactoryFile(t, project, "broken", "not a factory at all\n")
	writeFactoryFile(t, project, "coding", factoryWith(t, "coding", nil))

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: project, ProjectDir: project})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	broken, ok := registry.Get("broken")
	if !ok {
		t.Fatal("the broken file was not reported as a factory")
	}
	if broken.Valid || broken.Usable {
		t.Errorf("a file without a frontmatter is usable: %+v", broken)
	}
	if _, ok := registry.Get("coding"); !ok {
		t.Error("one broken file stopped the other factories")
	}
}

func TestRegistryMatchesOnlyTheUsableAndTrustedFactories(t *testing.T) {
	project := t.TempDir()
	global := t.TempDir()
	writeFactoryFile(t, global, "coding", factoryWith(t, "coding", nil))
	writeFactoryFile(t, project, "local", factoryWith(t, "local", func(text string) string {
		return strings.Replace(text, "scope: code-style", "scope: project-only", 1)
	}))

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: project, ProjectDir: project, GlobalDir: global})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}

	matched := idsOf(registry.Matchable())
	has := func(id string) bool {
		for _, candidate := range matched {
			if candidate == id {
				return true
			}
		}
		return false
	}
	if !has("coding") {
		t.Errorf("the global factory is not matchable: %v", matched)
	}
	if has("local") {
		t.Errorf("an unapproved project factory is matchable: %v", matched)
	}
}

// idsOf renders the ids of a list of factories.
func idsOf(factories []*Factory) []string {
	ids := make([]string, 0, len(factories))
	for _, factory := range factories {
		ids = append(ids, factory.ID)
	}
	return ids
}
