package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// TestUIMergeOverlaysStringsAndShowThinking checks that every field of the
// ui section follows the merge rules: strings overlay when non-empty and the
// show_thinking pointer wins when it is set.
func TestUIMergeOverlaysStringsAndShowThinking(t *testing.T) {
	on := true
	base := Default()
	base.UI.Theme = "dracula"
	base.UI.ThemeMode = "dark"
	base.UI.ShowThinking = &on

	// An empty overlay keeps everything.
	kept := base.merge(Config{}, userScope)
	if kept.UI.Theme != "dracula" || kept.UI.ThemeMode != "dark" {
		t.Errorf("empty overlay changed the ui section: %+v", kept.UI)
	}
	if kept.UI.ShowThinking == nil || !*kept.UI.ShowThinking {
		t.Errorf("empty overlay changed show_thinking: %v", kept.UI.ShowThinking)
	}

	// Strings overlay and the pointer wins in both directions.
	off := false
	overlay := Config{UI: UIConfig{Theme: "nord", ThemeMode: "light", ShowThinking: &off}}
	got := base.merge(overlay, userScope)
	if got.UI.Theme != "nord" {
		t.Errorf("theme = %q, want nord", got.UI.Theme)
	}
	if got.UI.ThemeMode != "light" {
		t.Errorf("theme_mode = %q, want light", got.UI.ThemeMode)
	}
	if got.UI.ShowThinking == nil || *got.UI.ShowThinking {
		t.Errorf("show_thinking = %v, want false", got.UI.ShowThinking)
	}
	if base.UI.Theme != "dracula" || base.UI.ShowThinking == nil || !*base.UI.ShowThinking {
		t.Errorf("the merge mutated the base: %+v", base.UI)
	}

	again := got.merge(Config{UI: UIConfig{ShowThinking: &on}}, userScope)
	if again.UI.ShowThinking == nil || !*again.UI.ShowThinking {
		t.Errorf("show_thinking = %v, want it switched back on", again.UI.ShowThinking)
	}
}

func TestUILoadsFromUserAndProject(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"ui":{"theme":"dracula","theme_mode":"dark","show_thinking":true}}`,
		`{"ui":{"theme":"nord"}}`,
	)

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.UI.Theme != "nord" {
		t.Errorf("theme = %q, want the project overlay nord", cfg.UI.Theme)
	}
	if cfg.UI.ThemeMode != "dark" {
		t.Errorf("theme_mode = %q, want the user mode kept", cfg.UI.ThemeMode)
	}
	if cfg.UI.ShowThinking == nil || !*cfg.UI.ShowThinking {
		t.Errorf("show_thinking = %v, want the user value kept", cfg.UI.ShowThinking)
	}
}

func TestUIThemeModeValidation(t *testing.T) {
	cases := []struct {
		name    string
		mode    string
		wantErr bool
	}{
		{name: "unset", mode: "", wantErr: false},
		{name: "auto", mode: "auto", wantErr: false},
		{name: "dark", mode: "dark", wantErr: false},
		{name: "light", mode: "light", wantErr: false},
		{name: "unknown", mode: "sepia", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			work := t.TempDir()
			paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
				fmt.Sprintf(`{"ui":{"theme_mode":%q}}`, tc.mode), "")

			_, err := Load(paths)
			if tc.wantErr {
				if err == nil {
					t.Fatal("Load accepted an unknown theme_mode")
				}
				if !strings.Contains(err.Error(), "theme_mode") {
					t.Errorf("error = %q, want it to name theme_mode", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
		})
	}
}

func TestSafeProjectStripsUISettings(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"ui":{"theme":"dracula"}}`,
		`{"ui":{"theme":"nord","theme_mode":"light","show_thinking":true}}`,
	)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if safe.UI.Theme != "dracula" {
		t.Errorf("safe theme = %q, want the user theme kept", safe.UI.Theme)
	}
	if safe.UI.ThemeMode != "" {
		t.Errorf("safe theme_mode = %q, want the project value stripped", safe.UI.ThemeMode)
	}
	if safe.UI.ShowThinking != nil {
		t.Errorf("safe show_thinking = %v, want the project value stripped", safe.UI.ShowThinking)
	}
	found := false
	for _, warning := range safe.ProjectWarnings {
		if strings.Contains(warning, "UI settings") {
			found = true
		}
	}
	if !found {
		t.Errorf("ProjectWarnings = %v, want a warning about the ignored UI settings", safe.ProjectWarnings)
	}

	trusted, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if trusted.UI.Theme != "nord" || trusted.UI.ThemeMode != "light" {
		t.Errorf("trusted ui = %+v, want the project values", trusted.UI)
	}
	if trusted.UI.ShowThinking == nil || !*trusted.UI.ShowThinking {
		t.Errorf("trusted show_thinking = %v, want true", trusted.UI.ShowThinking)
	}
}

func TestUIThemeAndKeybindingsPaths(t *testing.T) {
	paths := Paths{UserDir: filepath.Join("home", DirName), ProjectDir: filepath.Join("work", DirName)}
	if got, want := paths.UserThemesDir(), filepath.Join("home", DirName, "themes"); got != want {
		t.Errorf("UserThemesDir = %q, want %q", got, want)
	}
	if got, want := paths.ProjectThemesDir(), filepath.Join("work", DirName, "themes"); got != want {
		t.Errorf("ProjectThemesDir = %q, want %q", got, want)
	}
	if got, want := paths.UserKeybindingsFile(), filepath.Join("home", DirName, "keybindings.json"); got != want {
		t.Errorf("UserKeybindingsFile = %q, want %q", got, want)
	}
}
