package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// assertThemePalette checks that every role of a theme carries the color of
// the palette.
func assertThemePalette(t *testing.T, th theme, p Palette) {
	t.Helper()

	checks := []struct {
		name string
		got  lipgloss.TerminalColor
		want string
	}{
		{"user", th.user.GetForeground(), p.Accent},
		{"assistant", th.assistant.GetForeground(), p.Text},
		{"tool", th.tool.GetForeground(), p.Tool},
		{"success", th.success.GetForeground(), p.Success},
		{"failure", th.failure.GetForeground(), p.Failure},
		{"errText", th.errText.GetForeground(), p.Failure},
		{"dim", th.dim.GetForeground(), p.Muted},
		{"accent", th.accent.GetForeground(), p.Accent},
		{"boxTitle", th.boxTitle.GetForeground(), p.Accent},
		{"box", th.box.GetBorderTopForeground(), p.Border},
		{"cursorBg", th.cursorBg.GetBackground(), p.Cursor},
		{"screen", th.screen.GetBackground(), p.Background},
		{"text", th.text.GetForeground(), p.Text},
		{"quote", th.quote.GetForeground(), p.Quote},
		{"code", th.code.GetForeground(), p.Code},
	}
	for _, c := range checks {
		if c.want == "" {
			// A built-in palette that did not name Quote or Code falls
			// back to the default palette.
			continue
		}
		if c.got != lipgloss.Color(c.want) {
			t.Errorf("%s color = %v, want %s", c.name, c.got, c.want)
		}
	}
	if !th.user.GetBold() || !th.boxTitle.GetBold() {
		t.Error("the user symbol and the box title are not bold")
	}
}

// The default palette carries the navy colors of the session design.
func TestDefaultThemeColorsAreUnchanged(t *testing.T) {
	darkWant := Palette{
		Accent:     "#35C9B8",
		Success:    "#34C98E",
		Failure:    "#FF7B72",
		Muted:      "#8B9BB4",
		Tool:       "#E6EDF3",
		Cursor:     "#173F3A",
		Background: "#0E1626",
		Text:       "#E6EDF3",
		Quote:      "#E8B33D",
		Code:       "#79B8FF",
		Border:     "#3B5170",
	}
	lightWant := Palette{
		Accent:     "#0F766E",
		Success:    "#15803D",
		Failure:    "#CF222E",
		Muted:      "#64748B",
		Tool:       "#1F2328",
		Cursor:     "#E8F5F2",
		Background: "#F7F9FB",
		Text:       "#1F2328",
		Quote:      "#8A6100",
		Code:       "#1A56DB",
		Border:     "#D0D7DE",
	}

	dark, resolved := resolveTheme("default", "dark", nil)
	if resolved != "default" {
		t.Errorf("resolved = %q, want default", resolved)
	}
	assertThemePalette(t, dark, darkWant)

	light, _ := resolveTheme("default", "light", nil)
	assertThemePalette(t, light, lightWant)

	// Auto follows the terminal: whichever side it picks must be the pinned
	// palette of that side. An empty mode is auto.
	autoWant := lightWant
	if hasDarkBackground() {
		autoWant = darkWant
	}
	auto, _ := resolveTheme("default", "auto", nil)
	assertThemePalette(t, auto, autoWant)
	empty, _ := resolveTheme("default", "", nil)
	assertThemePalette(t, empty, autoWant)
}

func TestBuiltinThemeSet(t *testing.T) {
	if got := len(builtinThemeOrder); got < 7 {
		t.Fatalf("the built-in set holds %d themes, want at least 7", got)
	}
	if len(builtinThemes) != len(builtinThemeOrder) {
		t.Fatalf("the built-in map holds %d themes, the order lists %d", len(builtinThemes), len(builtinThemeOrder))
	}
	seen := map[string]bool{}
	for _, name := range builtinThemeOrder {
		if seen[name] {
			t.Errorf("theme %q is listed twice", name)
		}
		seen[name] = true
		if _, ok := builtinThemes[name]; !ok {
			t.Errorf("theme %q is in the order but not in the map", name)
		}
	}
	for _, want := range []string{"default", "catppuccin-latte", "catppuccin-mocha", "dracula", "tokyonight-night", "nord", "gruvbox-dark"} {
		if !seen[want] {
			t.Errorf("the built-in set is missing %q", want)
		}
	}
}

func TestResolveThemeMatrix(t *testing.T) {
	for _, name := range builtinThemeOrder {
		for _, mode := range []string{"auto", "dark", "light"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				th, resolved := resolveTheme(name, mode, nil)
				if resolved != name {
					t.Fatalf("resolved = %q, want %q", resolved, name)
				}
				spec := builtinThemes[name]
				want := spec.Light
				if mode == "dark" || (mode == "auto" && hasDarkBackground()) {
					want = spec.Dark
				}
				assertThemePalette(t, th, want)
			})
		}
	}
}

func TestUnknownThemeFallsBackToDefault(t *testing.T) {
	th, resolved := resolveTheme("no-such-theme", "dark", nil)
	if resolved != "default" {
		t.Errorf("resolved = %q, want default", resolved)
	}
	assertThemePalette(t, th, defaultThemeSpec.Dark)
}

func TestCustomThemePartiallyFallsBackToDefault(t *testing.T) {
	customs := map[string]ThemeSpec{
		"mine": {
			Name: "mine",
			Dark: Palette{Accent: "#123456"},
		},
	}

	dark, resolved := resolveTheme("mine", "dark", customs)
	if resolved != "mine" {
		t.Errorf("resolved = %q, want mine", resolved)
	}
	wantDark := defaultThemeSpec.Dark
	wantDark.Accent = "#123456"
	assertThemePalette(t, dark, wantDark)

	light, _ := resolveTheme("mine", "light", customs)
	assertThemePalette(t, light, defaultThemeSpec.Light)
}

func TestCustomThemeShadowsBuiltin(t *testing.T) {
	customs := map[string]ThemeSpec{
		"dracula": {
			Name: "dracula",
			Dark: Palette{Accent: "#010203"},
		},
	}
	th, resolved := resolveTheme("dracula", "dark", customs)
	if resolved != "dracula" {
		t.Errorf("resolved = %q, want dracula", resolved)
	}
	want := defaultThemeSpec.Dark
	want.Accent = "#010203"
	assertThemePalette(t, th, want)
}

func TestModelThemeFallbackIsVisible(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:      loop,
		Model:     "stub/model",
		ThemeName: "ghost-theme",
	})
	if m.themeName != "default" {
		t.Errorf("themeName = %q, want default", m.themeName)
	}
	want := defaultThemeSpec.Light
	if hasDarkBackground() {
		want = defaultThemeSpec.Dark
	}
	assertThemePalette(t, m.theme, want)
	lines := conversationLines(m)
	if !strings.Contains(lines, "ghost-theme") || !strings.Contains(lines, "default") {
		t.Errorf("the fallback is not noted:\n%s", lines)
	}
}

// themeTestModel returns a test model with a fake theme saver.
func themeTestModel(t *testing.T) (*model, *[]string) {
	t.Helper()
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	var calls []string
	m.opts.SaveTheme = func(name, mode string) error {
		calls = append(calls, name+"/"+mode)
		return nil
	}
	return m, &calls
}

func themeIndex(t *testing.T, entries []themeEntry, name string) int {
	t.Helper()
	for i, entry := range entries {
		if entry.Name == name {
			return i
		}
	}
	t.Fatalf("theme %q is not in the picker: %v", name, entries)
	return -1
}

func TestThemeModalPreviewsCommitsAndRestores(t *testing.T) {
	m, saves := themeTestModel(t)
	original := m.theme
	originalName := m.themeName

	sendPrompt(t, m, "/theme")
	if m.themes == nil {
		t.Fatal("the theme picker did not open")
	}
	if entry, ok := m.themes.selectedEntry(); !ok || entry.Name != originalName {
		t.Errorf("initial selection = %+v, want the current theme %q", entry, originalName)
	}

	target := themeIndex(t, m.themes.entries, "dracula")
	for m.themes.selected < target {
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if got := m.theme.accent.GetForeground(); got != lipgloss.Color("#bd93f9") {
		t.Errorf("preview accent = %v, want dracula", got)
	}
	if got := m.conv.theme.accent.GetForeground(); got != lipgloss.Color("#bd93f9") {
		t.Errorf("the conversation of the preview was not recolored: %v", got)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.themes != nil {
		t.Fatal("escape did not close the picker")
	}
	if m.theme.accent.GetForeground() != original.accent.GetForeground() {
		t.Error("escape did not restore the original theme")
	}
	if m.themeName != originalName {
		t.Errorf("themeName = %q after escape, want %q", m.themeName, originalName)
	}
	if len(*saves) != 0 {
		t.Errorf("escape saved a theme: %v", *saves)
	}

	sendPrompt(t, m, "/theme")
	for m.themes.selected < target {
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.themes != nil {
		t.Fatal("enter did not close the picker")
	}
	if m.themeName != "dracula" {
		t.Errorf("themeName = %q, want dracula", m.themeName)
	}
	if len(*saves) != 1 || (*saves)[0] != "dracula/auto" {
		t.Errorf("saves = %v, want dracula/auto", *saves)
	}
	if m.conv.theme.accent.GetForeground() != lipgloss.Color("#bd93f9") {
		t.Error("the committed theme did not reach the conversation")
	}
}

func TestThemeModalCyclesModeWithPreview(t *testing.T) {
	m, saves := themeTestModel(t)

	sendPrompt(t, m, "/theme")
	idx := themeIndex(t, m.themes.entries, "nord")
	for m.themes.selected < idx {
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if m.themes.mode != "auto" {
		t.Fatalf("initial mode = %q, want auto", m.themes.mode)
	}

	// auto -> dark
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if m.themes.mode != "dark" {
		t.Fatalf("mode = %q, want dark", m.themes.mode)
	}
	if got := m.theme.accent.GetForeground(); got != lipgloss.Color("#88c0d0") {
		t.Errorf("dark preview accent = %v, want nord dark", got)
	}

	// dark -> light
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if m.themes.mode != "light" {
		t.Fatalf("mode = %q, want light", m.themes.mode)
	}
	if got := m.theme.accent.GetForeground(); got != lipgloss.Color("#5e81ac") {
		t.Errorf("light preview accent = %v, want nord light", got)
	}

	// light -> auto -> dark
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if m.themes.mode != "auto" {
		t.Fatalf("mode = %q, want auto", m.themes.mode)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})

	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(*saves) != 1 || (*saves)[0] != "nord/dark" {
		t.Errorf("saves = %v, want nord/dark", *saves)
	}
	if m.themeName != "nord" || m.themeMode != "dark" {
		t.Errorf("theme = %s/%s, want nord/dark", m.themeName, m.themeMode)
	}
}

func TestThemeDirectCommand(t *testing.T) {
	m, saves := themeTestModel(t)

	sendPrompt(t, m, "/theme dracula")
	if m.themeName != "dracula" {
		t.Errorf("themeName = %q, want dracula", m.themeName)
	}
	if m.theme.accent.GetForeground() != lipgloss.Color("#bd93f9") {
		t.Error("the direct command did not apply the theme")
	}
	if len(*saves) != 1 || (*saves)[0] != "dracula/auto" {
		t.Errorf("saves = %v, want dracula/auto", *saves)
	}

	sendPrompt(t, m, "/theme no-such-theme")
	if m.themeName != "dracula" {
		t.Errorf("an unknown theme changed the theme to %q", m.themeName)
	}
	if len(*saves) != 1 {
		t.Errorf("an unknown theme was saved: %v", *saves)
	}
	if lines := conversationLines(m); !strings.Contains(lines, "unknown theme") {
		t.Errorf("the unknown theme is not reported:\n%s", lines)
	}
}

func TestThemePickerIsAllowedWhileRunning(t *testing.T) {
	m, _ := themeTestModel(t)
	m.running = true

	sendPrompt(t, m, "/theme")
	if m.themes == nil {
		t.Fatal("the theme picker did not open while a request is running")
	}
}

func TestThemeEntriesIncludeCustomAndShadowBuiltin(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:  loop,
		Model: "stub/model",
		ThemeCustoms: map[string]ThemeSpec{
			"mine":    {Name: "mine", Dark: Palette{Accent: "#102030"}},
			"dracula": {Name: "dracula", Dark: Palette{Accent: "#405060"}},
		},
	})

	entries := m.themeEntries()
	count := 0
	for _, entry := range entries {
		switch entry.Name {
		case "mine":
			if entry.Source != "custom" {
				t.Errorf("mine source = %q, want custom", entry.Source)
			}
		case "dracula":
			count++
			if entry.Source != "custom" {
				t.Errorf("dracula source = %q, want custom (it shadows the builtin)", entry.Source)
			}
		}
	}
	if count != 1 {
		t.Errorf("dracula is listed %d times, want once", count)
	}
}

func TestThemeHelpHintAndShadowing(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/the")})
	hint := m.skillHint(160)
	if len(hint) != 1 || !strings.Contains(hint[0], "/theme") {
		t.Errorf("skillHint = %v, want /theme suggested", hint)
	}
	help := strings.Join(m.helpBox(160), "\n")
	for _, want := range []string{"/theme", "/keybindings", "/thinking"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not list %s:\n%s", want, help)
		}
	}

	m.skills = []skills.Skill{{Name: "theme", Description: "a shadowed skill"}}
	m.input.reset()
	sendPrompt(t, m, "/theme")
	if m.themes == nil {
		t.Fatal("the builtin /theme did not win over the skill")
	}
}
