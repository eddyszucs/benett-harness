package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
)

func TestResolveNotificationOptionsDefaults(t *testing.T) {
	off := false
	on := true

	defaults := resolveNotificationOptions(config.NotificationsConfig{})
	if defaults.Enabled {
		t.Error("notifications are enabled without enabled: true")
	}
	if !defaults.Sound {
		t.Error("sound is off without sound: false")
	}
	if !defaults.OnFinish || !defaults.OnApproval || !defaults.OnError || !defaults.OnSubagent {
		t.Errorf("event toggles = %+v, want all on by default", defaults)
	}

	resolved := resolveNotificationOptions(config.NotificationsConfig{
		Enabled:  &on,
		Sound:    &off,
		Command:  " notify.sh ",
		OnFinish: &off,
	})
	if !resolved.Enabled || resolved.Sound {
		t.Errorf("resolved = %+v, want enabled and silent", resolved)
	}
	if resolved.Command != "notify.sh" {
		t.Errorf("command = %q, want trimmed", resolved.Command)
	}
	if resolved.OnFinish {
		t.Error("on_finish = true, want the explicit false kept")
	}
	if !resolved.OnApproval || !resolved.OnError || !resolved.OnSubagent {
		t.Errorf("event toggles = %+v, want the unset toggles on", resolved)
	}
}

func TestStatusLineIntervalDefault(t *testing.T) {
	if got := statusLineInterval(config.StatusLineConfig{}); got != 5*time.Second {
		t.Errorf("default interval = %s, want 5s", got)
	}
	if got := statusLineInterval(config.StatusLineConfig{IntervalSeconds: 2}); got != 2*time.Second {
		t.Errorf("interval = %s, want 2s", got)
	}
}

func TestSaveUIThemePreservesOtherSettings(t *testing.T) {
	home, _ := appTestEnv(t)
	paths, err := config.ResolvePaths("")
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	userConfig := filepath.Join(home, config.DirName, "config.json")
	writeFileIn(t, userConfig, `{
	  "ui": {"show_thinking": true},
	  "providers": {
	    "existing": {"api_type": "openai", "base_url": "http://127.0.0.1:1/v1"}
	  }
	}`)

	if err := SaveUITheme("dracula", "dark"); err != nil {
		t.Fatalf("SaveUITheme: %v", err)
	}

	data, err := os.ReadFile(userConfig)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode config: %v\n%s", err, data)
	}
	ui, ok := doc["ui"].(map[string]any)
	if !ok {
		t.Fatalf("ui = %T, want an object", doc["ui"])
	}
	if ui["theme"] != "dracula" || ui["theme_mode"] != "dark" {
		t.Errorf("ui = %+v, want dracula/dark", ui)
	}
	if ui["show_thinking"] != true {
		t.Errorf("show_thinking = %v, want it preserved", ui["show_thinking"])
	}
	providers, ok := doc["providers"].(map[string]any)
	if !ok || providers["existing"] == nil {
		t.Errorf("unrelated providers changed: %+v", doc["providers"])
	}

	if _, err := os.Stat(paths.ProjectConfigFile()); err == nil {
		t.Errorf("SaveUITheme wrote the project config %s", paths.ProjectConfigFile())
	}

	if err := SaveUITheme("", "dark"); err == nil {
		t.Error("SaveUITheme accepted an empty theme")
	}
	if err := SaveUITheme("dracula", "sepia"); err == nil {
		t.Error("SaveUITheme accepted an unknown mode")
	}
}

func TestLoadThemesUserAndProject(t *testing.T) {
	home, work := appTestEnv(t)
	userDir := filepath.Join(home, config.DirName, "themes")
	projectDir := filepath.Join(work, config.DirName, "themes")

	writeFileIn(t, filepath.Join(userDir, "mine.json"), `{"name":"mine","dark":{"accent":"#111111"}}`)
	writeFileIn(t, filepath.Join(userDir, "shared.json"), `{"dark":{"accent":"#222222"}}`)
	writeFileIn(t, filepath.Join(userDir, "notes.txt"), `not a theme`)
	writeFileIn(t, filepath.Join(projectDir, "shared.json"), `{"name":"shared","light":{"accent":"#333333"}}`)
	writeFileIn(t, filepath.Join(projectDir, "broken.json"), `{not json`)

	customs, warnings := loadThemes(projectDir, userDir)
	if got := customs["mine"].Dark.Accent; got != "#111111" {
		t.Errorf("mine dark accent = %q, want #111111", got)
	}
	if got := customs["shared"].Light.Accent; got != "#333333" {
		t.Errorf("shared light accent = %q, want the project shadow #333333", got)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one for the broken file", warnings)
	}
	if !strings.Contains(warnings[0].Error(), "broken.json") {
		t.Errorf("warning = %q, want the broken file named", warnings[0])
	}

	// Without the project directory only the themes of the user load.
	withoutProject, noWarnings := loadThemes("", userDir)
	if _, ok := withoutProject["mine"]; !ok {
		t.Error("the user theme disappeared when the project directory was empty")
	}
	if got := withoutProject["shared"].Dark.Accent; got != "#222222" {
		t.Errorf("shared dark accent = %q, want the user value", got)
	}
	if len(noWarnings) != 0 {
		t.Errorf("warnings = %v, want none without the project directory", noWarnings)
	}
}

func TestBuildLoadsThemesAndWarnsOnBrokenFile(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	writeFileIn(t, filepath.Join(home, config.DirName, "themes", "mine.json"),
		`{"name":"mine","dark":{"accent":"#111111"}}`)
	writeFileIn(t, filepath.Join(home, config.DirName, "themes", "broken.json"), `{not json`)
	writeFileIn(t, filepath.Join(work, config.DirName, "themes", "project.json"),
		`{"name":"project","dark":{"accent":"#222222"}}`)

	sess, err := Build(Options{Version: "test", Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	if _, ok := sess.ThemeCustoms["mine"]; !ok {
		t.Errorf("the user theme was not loaded: %v", sess.ThemeCustoms)
	}
	if _, ok := sess.ThemeCustoms["project"]; ok {
		t.Error("the theme of an untrusted project was loaded")
	}
	found := false
	for _, warning := range sess.Warnings {
		if strings.Contains(warning.Error(), "broken.json") {
			found = true
		}
	}
	if !found {
		t.Errorf("Build did not warn about the broken theme: %v", sess.Warnings)
	}

	trusted, err := Build(Options{
		Version:        "test",
		Model:          "minimax/MiniMax-M3.1-Flash",
		WorkDir:        work,
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build trusted: %v", err)
	}
	defer trusted.Close("test")
	if _, ok := trusted.ThemeCustoms["project"]; !ok {
		t.Error("the theme of a trusted project was not loaded")
	}
}
