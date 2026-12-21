package tui

import "github.com/charmbracelet/lipgloss"

// The symbols carry the meaning of a line on their own, so the
// conversation stays readable on a terminal without color support.
const (
	// symUser marks a message the human wrote.
	symUser = "❯"
	// symTool marks a tool call that has not finished yet.
	symTool = "⏺"
	// symSuccess marks a tool call that worked.
	symSuccess = "✓"
	// symFailure marks a tool call that failed or was denied.
	symFailure = "✗"
	// symPending marks content that is collapsed.
	symPending = "⋯"
	// symUnread marks a tab that finished something the user has not
	// looked at yet.
	symUnread = "●"
	// symAttention marks a tab whose run waits for an answer.
	symAttention = "!"
)

// Palette is the six colors of one side of a theme, as hex strings.
type Palette struct {
	// Accent colors the prompt symbol, the box titles and the active
	// tab.
	Accent string `json:"accent"`

	// Success marks a tool call that worked.
	Success string `json:"success"`

	// Failure marks a failed tool call, an error and a denied call.
	Failure string `json:"failure"`

	// Muted colors remarks, the status bar and secondary text.
	Muted string `json:"muted"`

	// Tool colors the name of a running tool call.
	Tool string `json:"tool"`

	// Cursor is the background of the line the prompt cursor sits on.
	Cursor string `json:"cursor"`
}

// ThemeSpec describes a palette: its name and its light and dark sides.
//
// A custom theme file is a JSON object of this shape. A side or a field
// that is missing falls back to the same side or field of the "default"
// theme.
type ThemeSpec struct {
	// Name is the name the palette is selected by, in the configuration
	// and in /theme.
	Name string `json:"name"`

	// Light is the palette of a light terminal.
	Light Palette `json:"light"`

	// Dark is the palette of a dark terminal.
	Dark Palette `json:"dark"`
}

// theme holds every color and style of the session.
//
// The styles live in one file so the palette can be changed in one place
// and so no color is hardcoded outside of it.
type theme struct {
	user      lipgloss.Style
	assistant lipgloss.Style
	tool      lipgloss.Style
	success   lipgloss.Style
	failure   lipgloss.Style
	errText   lipgloss.Style
	dim       lipgloss.Style
	accent    lipgloss.Style
	box       lipgloss.Style
	boxTitle  lipgloss.Style
	cursorBg  lipgloss.Style
}

// defaultThemeSpec is the palette benett has always used: GitHub-ish
// colors adapted to the light and dark sides.
var defaultThemeSpec = ThemeSpec{
	Name: "default",
	Light: Palette{
		Accent:  "#1a56db",
		Success: "#1a7f37",
		Failure: "#cf222e",
		Muted:   "#6e7781",
		Tool:    "#8250df",
		Cursor:  "#f0f0f0",
	},
	Dark: Palette{
		Accent:  "#7aa2f7",
		Success: "#7ee787",
		Failure: "#ff7b72",
		Muted:   "#8b949e",
		Tool:    "#d2a8ff",
		Cursor:  "#262626",
	},
}

// builtinThemeOrder is the order the palette picker lists the built-in
// themes in: the default first, then the curated palettes.
var builtinThemeOrder = []string{
	"default",
	"catppuccin-latte",
	"catppuccin-mocha",
	"dracula",
	"tokyonight-night",
	"nord",
	"gruvbox-dark",
}

// builtinThemes are the curated palettes shipped with benett.
//
// The colors are the published ones of each palette. A palette that is
// published for one side only (dracula, tokyonight-night, gruvbox-dark,
// catppuccin-latte, catppuccin-mocha) reuses its colors on the other side:
// the author gave one palette, and forcing the other mode shows the colors
// the author wrote instead of inventing a contrast the palette does not
// have. Nord has published colors that suit both sides, so its two sides
// are adapted from the same set.
var builtinThemes = map[string]ThemeSpec{
	"default": defaultThemeSpec,
	"catppuccin-latte": {
		Name:  "catppuccin-latte",
		Light: Palette{Accent: "#1e66f5", Success: "#40a02b", Failure: "#d20f39", Muted: "#6c6f85", Tool: "#8839ef", Cursor: "#ccd0da"},
		// Latte is published for light terminals only; the dark side
		// repeats its colors.
		Dark: Palette{Accent: "#1e66f5", Success: "#40a02b", Failure: "#d20f39", Muted: "#6c6f85", Tool: "#8839ef", Cursor: "#ccd0da"},
	},
	"catppuccin-mocha": {
		Name: "catppuccin-mocha",
		// Mocha is published for dark terminals only; the light side
		// repeats its colors.
		Light: Palette{Accent: "#89b4fa", Success: "#a6e3a1", Failure: "#f38ba8", Muted: "#7f849c", Tool: "#cba6f7", Cursor: "#313244"},
		Dark:  Palette{Accent: "#89b4fa", Success: "#a6e3a1", Failure: "#f38ba8", Muted: "#7f849c", Tool: "#cba6f7", Cursor: "#313244"},
	},
	"dracula": {
		Name:  "dracula",
		Light: Palette{Accent: "#bd93f9", Success: "#50fa7b", Failure: "#ff5555", Muted: "#6272a4", Tool: "#8be9fd", Cursor: "#44475a"},
		Dark:  Palette{Accent: "#bd93f9", Success: "#50fa7b", Failure: "#ff5555", Muted: "#6272a4", Tool: "#8be9fd", Cursor: "#44475a"},
	},
	"tokyonight-night": {
		Name:  "tokyonight-night",
		Light: Palette{Accent: "#7aa2f7", Success: "#9ece6a", Failure: "#f7768e", Muted: "#565f89", Tool: "#bb9af7", Cursor: "#292e42"},
		Dark:  Palette{Accent: "#7aa2f7", Success: "#9ece6a", Failure: "#f7768e", Muted: "#565f89", Tool: "#bb9af7", Cursor: "#292e42"},
	},
	"nord": {
		Name: "nord",
		// The light side darkens the accents for a light background
		// (Polar Night and Aurora), the dark side uses the published
		// Frost and Aurora colors.
		Light: Palette{Accent: "#5e81ac", Success: "#4a7c59", Failure: "#bf616a", Muted: "#4c566a", Tool: "#7b5ea7", Cursor: "#d8dee9"},
		Dark:  Palette{Accent: "#88c0d0", Success: "#a3be8c", Failure: "#bf616a", Muted: "#4c566a", Tool: "#b48ead", Cursor: "#3b4252"},
	},
	"gruvbox-dark": {
		Name:  "gruvbox-dark",
		Light: Palette{Accent: "#fabd2f", Success: "#b8bb26", Failure: "#fb4934", Muted: "#928374", Tool: "#d3869b", Cursor: "#3c3836"},
		Dark:  Palette{Accent: "#fabd2f", Success: "#b8bb26", Failure: "#fb4934", Muted: "#928374", Tool: "#d3869b", Cursor: "#3c3836"},
	},
}

// resolveTheme builds the styles of a palette and reports the name that was
// actually resolved.
//
// A custom theme shadows a built-in theme of the same name. An unknown name
// resolves to the default palette, and the returned name is then "default":
// a caller that asked for another name sees the fallback by comparing the
// two. The mode is "auto" (the terminal decides), "dark" or "light"; an
// empty or unknown mode is treated as "auto".
func resolveTheme(name, mode string, customs map[string]ThemeSpec) (theme, string) {
	spec, ok := customs[name]
	if !ok {
		spec, ok = builtinThemes[name]
	}
	resolved := name
	if !ok || name == "" {
		spec = defaultThemeSpec
		resolved = "default"
	}
	spec = completeThemeSpec(spec)
	return themeFromPalette(pickPalette(spec, mode)), resolved
}

// completeThemeSpec fills the missing sides and fields of a spec from the
// same side and field of the default theme.
func completeThemeSpec(spec ThemeSpec) ThemeSpec {
	spec.Light = completePalette(spec.Light, defaultThemeSpec.Light)
	spec.Dark = completePalette(spec.Dark, defaultThemeSpec.Dark)
	return spec
}

// completePalette fills the empty fields of a palette from the fallback.
func completePalette(p, fallback Palette) Palette {
	if p.Accent == "" {
		p.Accent = fallback.Accent
	}
	if p.Success == "" {
		p.Success = fallback.Success
	}
	if p.Failure == "" {
		p.Failure = fallback.Failure
	}
	if p.Muted == "" {
		p.Muted = fallback.Muted
	}
	if p.Tool == "" {
		p.Tool = fallback.Tool
	}
	if p.Cursor == "" {
		p.Cursor = fallback.Cursor
	}
	return p
}

// normalizeThemeMode canonicalizes the mode: anything that is not dark or
// light is auto.
func normalizeThemeMode(mode string) string {
	switch mode {
	case "dark", "light":
		return mode
	default:
		return "auto"
	}
}

// pickPalette chooses the side of a theme for a mode.
func pickPalette(spec ThemeSpec, mode string) Palette {
	switch mode {
	case "dark":
		return spec.Dark
	case "light":
		return spec.Light
	default:
		if hasDarkBackground() {
			return spec.Dark
		}
		return spec.Light
	}
}

// hasDarkBackground asks the terminal whether its background is dark. A
// terminal that does not report one, or a test renderer without a TTY, is
// treated as light; a panic of the renderer is treated the same way.
func hasDarkBackground() (dark bool) {
	defer func() {
		if recover() != nil {
			dark = false
		}
	}()
	return lipgloss.HasDarkBackground()
}

// themeFromPalette builds the styles of the session from one palette.
func themeFromPalette(p Palette) theme {
	accent := lipgloss.Color(p.Accent)
	success := lipgloss.Color(p.Success)
	failure := lipgloss.Color(p.Failure)
	muted := lipgloss.Color(p.Muted)
	tool := lipgloss.Color(p.Tool)
	cursor := lipgloss.Color(p.Cursor)

	return theme{
		user:      lipgloss.NewStyle().Foreground(accent).Bold(true),
		assistant: lipgloss.NewStyle(),
		tool:      lipgloss.NewStyle().Foreground(tool),
		success:   lipgloss.NewStyle().Foreground(success),
		failure:   lipgloss.NewStyle().Foreground(failure),
		errText:   lipgloss.NewStyle().Foreground(failure),
		dim:       lipgloss.NewStyle().Foreground(muted),
		accent:    lipgloss.NewStyle().Foreground(accent),
		box:       lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(muted),
		boxTitle:  lipgloss.NewStyle().Foreground(accent).Bold(true),
		cursorBg:  lipgloss.NewStyle().Background(cursor),
	}
}

// newTheme builds the default theme for the terminal.
func newTheme() theme {
	th, _ := resolveTheme("default", "auto", nil)
	return th
}
