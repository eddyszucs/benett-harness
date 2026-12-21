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

func TestUIMergeOverlaysVimStatusLineAndNotifications(t *testing.T) {
	on, off := true, false
	base := Default()
	base.UI.VimMode = &on
	base.UI.StatusLine = StatusLineConfig{Command: "status.sh", IntervalSeconds: 7}
	base.UI.Notifications = NotificationsConfig{
		Enabled:    &on,
		Sound:      &on,
		Command:    "notify.sh",
		OnFinish:   &on,
		OnApproval: &on,
		OnError:    &on,
		OnSubagent: &on,
	}

	kept := base.merge(Config{}, userScope)
	if kept.UI.VimMode == nil || !*kept.UI.VimMode {
		t.Errorf("empty overlay changed vim_mode: %v", kept.UI.VimMode)
	}
	if kept.UI.StatusLine.Command != "status.sh" || kept.UI.StatusLine.IntervalSeconds != 7 {
		t.Errorf("empty overlay changed status_line: %+v", kept.UI.StatusLine)
	}
	if kept.UI.Notifications.Command != "notify.sh" || kept.UI.Notifications.Enabled == nil || !*kept.UI.Notifications.Enabled {
		t.Errorf("empty overlay changed notifications: %+v", kept.UI.Notifications)
	}

	overlay := Config{UI: UIConfig{
		VimMode:    &off,
		StatusLine: StatusLineConfig{IntervalSeconds: 12},
		Notifications: NotificationsConfig{
			Enabled:  &off,
			OnFinish: &off,
		},
	}}
	got := base.merge(overlay, userScope)
	if got.UI.VimMode == nil || *got.UI.VimMode {
		t.Errorf("vim_mode = %v, want false", got.UI.VimMode)
	}
	if got.UI.StatusLine.Command != "status.sh" {
		t.Errorf("status_line.command = %q, want the base command kept", got.UI.StatusLine.Command)
	}
	if got.UI.StatusLine.IntervalSeconds != 12 {
		t.Errorf("status_line.interval_seconds = %d, want 12", got.UI.StatusLine.IntervalSeconds)
	}
	notif := got.UI.Notifications
	if notif.Enabled == nil || *notif.Enabled {
		t.Errorf("notifications.enabled = %v, want false", notif.Enabled)
	}
	if notif.Sound == nil || !*notif.Sound {
		t.Errorf("notifications.sound = %v, want the base value kept", notif.Sound)
	}
	if notif.Command != "notify.sh" {
		t.Errorf("notifications.command = %q, want the base command kept", notif.Command)
	}
	if notif.OnFinish == nil || *notif.OnFinish {
		t.Errorf("notifications.on_finish = %v, want false", notif.OnFinish)
	}
	if notif.OnApproval == nil || !*notif.OnApproval {
		t.Errorf("notifications.on_approval = %v, want the base value kept", notif.OnApproval)
	}
	if base.UI.VimMode == nil || !*base.UI.VimMode || base.UI.StatusLine.IntervalSeconds != 7 {
		t.Errorf("the merge mutated the base: %+v", base.UI)
	}
}

func TestUIStatusLineIntervalValidation(t *testing.T) {
	cases := []struct {
		name     string
		interval int
		wantErr  bool
	}{
		{name: "unset uses the default", interval: 0, wantErr: false},
		{name: "positive is accepted", interval: 3, wantErr: false},
		{name: "negative fails the load", interval: -1, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			work := t.TempDir()
			paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
				fmt.Sprintf(`{"ui":{"status_line":{"interval_seconds":%d}}}`, tc.interval), "")
			_, err := Load(paths)
			if tc.wantErr {
				if err == nil {
					t.Fatal("Load accepted a negative interval")
				}
				if !strings.Contains(err.Error(), "interval_seconds") {
					t.Errorf("error = %q, want it to name interval_seconds", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
		})
	}
}

func TestSafeProjectStripsStatusLineAndNotificationCommands(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"ui":{"vim_mode":true,"status_line":{"command":"user-status"},"notifications":{"enabled":true}}}`,
		`{"ui":{"vim_mode":false,"status_line":{"command":"project-status","interval_seconds":9},"notifications":{"enabled":true,"command":"project-notify","on_finish":false}}}`,
	)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if safe.UI.VimMode == nil || !*safe.UI.VimMode {
		t.Errorf("safe vim_mode = %v, want the user value kept", safe.UI.VimMode)
	}
	if safe.UI.StatusLine.Command != "user-status" || safe.UI.StatusLine.IntervalSeconds != 0 {
		t.Errorf("safe status_line = %+v, want the project fields stripped", safe.UI.StatusLine)
	}
	if safe.UI.Notifications.Command != "" {
		t.Errorf("safe notifications.command = %q, want the project command stripped", safe.UI.Notifications.Command)
	}
	if safe.UI.Notifications.OnFinish != nil {
		t.Errorf("safe notifications.on_finish = %v, want the project value stripped", safe.UI.Notifications.OnFinish)
	}
	uiWarnings := 0
	for _, warning := range safe.ProjectWarnings {
		if strings.Contains(warning, "UI settings") {
			uiWarnings++
		}
	}
	if uiWarnings != 1 {
		t.Errorf("ProjectWarnings = %v, want one UI settings warning", safe.ProjectWarnings)
	}

	trusted, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if trusted.UI.StatusLine.Command != "project-status" || trusted.UI.StatusLine.IntervalSeconds != 9 {
		t.Errorf("trusted status_line = %+v, want the project values", trusted.UI.StatusLine)
	}
	if trusted.UI.Notifications.Command != "project-notify" {
		t.Errorf("trusted notifications.command = %q, want the project command", trusted.UI.Notifications.Command)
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
