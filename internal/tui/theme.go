package tui

import "github.com/charmbracelet/lipgloss"

// The symbols carry the meaning of a line on their own, so the
// conversation stays readable on a terminal without color support.
const (
	// symUser marks a message the human wrote.
	symUser = "▸"
	// symPrompt marks the prompt of the composer.
	symPrompt = ">"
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

// Palette is the colors of one side of a theme, as hex strings.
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

	// Background is the color of the whole screen.
	Background string `json:"background"`

	// Text is the color of ordinary body text and assistant prose.
	Text string `json:"text"`

	// Quote colors a quoted span of a tool argument.
	Quote string `json:"quote"`

	// Code colors inline code and the branch segment of the status bar.
	Code string `json:"code"`

	// Border colors the frame of the modal boxes.
	Border string `json:"border"`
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
	screen    lipgloss.Style
	text      lipgloss.Style
	quote     lipgloss.Style
	code      lipgloss.Style
	// bold colors the text of an emphatic span of assistant prose.
	bold lipgloss.Style
	// cursorBlock is the style of the composer cursor: lipgloss reverses
	// it when drawing, so the accent becomes the background and the
	// background becomes the glyph.
	cursorBlock lipgloss.Style
}

// modeStyle returns the style of the permission mode segment of the
// status bar.
//
// The mode always carries the quote color: the color is a stable scheme
// across the modes, and the bare name tells the reader which mode is on.
func (th theme) modeStyle() lipgloss.Style {
	return th.quote
}

// defaultThemeSpec is the navy palette of benett.
var defaultThemeSpec = ThemeSpec{
	Name: "default",
	Light: Palette{
		Accent:     "#0F766E",
		Success:    "#15803D",
		Failure:    "#CF222E",
		Muted:      "#64748B",
		Tool:       "#1F2328",
		Background: "#F7F9FB",
		Text:       "#1F2328",
		Quote:      "#8A6100",
		Code:       "#1A56DB",
		Border:     "#D0D7DE",
	},
	Dark: Palette{
		Accent:     "#35C9B8",
		Success:    "#34C98E",
		Failure:    "#FF7B72",
		Muted:      "#8B9BB4",
		Tool:       "#E6EDF3",
		Background: "#0E1626",
		Text:       "#E6EDF3",
		Quote:      "#E8B33D",
		Code:       "#79B8FF",
		Border:     "#3B5170",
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
		Light: Palette{Accent: "#1e66f5", Success: "#40a02b", Failure: "#d20f39", Muted: "#6c6f85", Tool: "#8839ef", Background: "#EFF1F5", Text: "#4C4F69", Quote: "#df8e1d", Code: "#1e66f5", Border: "#9CA0B0"},
		// Latte is published for light terminals only; the dark side
		// repeats its colors.
		Dark: Palette{Accent: "#1e66f5", Success: "#40a02b", Failure: "#d20f39", Muted: "#6c6f85", Tool: "#8839ef", Background: "#EFF1F5", Text: "#4C4F69", Quote: "#df8e1d", Code: "#1e66f5", Border: "#9CA0B0"},
	},
	"catppuccin-mocha": {
		Name: "catppuccin-mocha",
		// Mocha is published for dark terminals only; the light side
		// repeats its colors.
		Light: Palette{Accent: "#89b4fa", Success: "#a6e3a1", Failure: "#f38ba8", Muted: "#7f849c", Tool: "#cba6f7", Background: "#1E1E2E", Text: "#CDD6F4", Quote: "#f9e2af", Code: "#89b4fa", Border: "#45475A"},
		Dark:  Palette{Accent: "#89b4fa", Success: "#a6e3a1", Failure: "#f38ba8", Muted: "#7f849c", Tool: "#cba6f7", Background: "#1E1E2E", Text: "#CDD6F4", Quote: "#f9e2af", Code: "#89b4fa", Border: "#45475A"},
	},
	"dracula": {
		Name:  "dracula",
		Light: Palette{Accent: "#bd93f9", Success: "#50fa7b", Failure: "#ff5555", Muted: "#6272a4", Tool: "#8be9fd", Background: "#282A36", Text: "#F8F8F2", Quote: "#ffb86c", Code: "#8be9fd", Border: "#6272A4"},
		Dark:  Palette{Accent: "#bd93f9", Success: "#50fa7b", Failure: "#ff5555", Muted: "#6272a4", Tool: "#8be9fd", Background: "#282A36", Text: "#F8F8F2", Quote: "#ffb86c", Code: "#8be9fd", Border: "#6272A4"},
	},
	"tokyonight-night": {
		Name:  "tokyonight-night",
		Light: Palette{Accent: "#7aa2f7", Success: "#9ece6a", Failure: "#f7768e", Muted: "#565f89", Tool: "#bb9af7", Background: "#1A1B26", Text: "#C0CAF5", Quote: "#e0af68", Code: "#7dcfff", Border: "#414868"},
		Dark:  Palette{Accent: "#7aa2f7", Success: "#9ece6a", Failure: "#f7768e", Muted: "#565f89", Tool: "#bb9af7", Background: "#1A1B26", Text: "#C0CAF5", Quote: "#e0af68", Code: "#7dcfff", Border: "#414868"},
	},
	"nord": {
		Name: "nord",
		// The light side darkens the accents for a light background
		// (Polar Night and Aurora), the dark side uses the published
		// Frost and Aurora colors.
		Light: Palette{Accent: "#5e81ac", Success: "#4a7c59", Failure: "#bf616a", Muted: "#4c566a", Tool: "#7b5ea7", Background: "#ECEFF4", Text: "#2E3440", Quote: "#d08770", Code: "#5e81ac", Border: "#D8DEE9"},
		Dark:  Palette{Accent: "#88c0d0", Success: "#a3be8c", Failure: "#bf616a", Muted: "#4c566a", Tool: "#b48ead", Background: "#2E3440", Text: "#D8DEE9", Quote: "#ebcb8b", Code: "#88c0d0", Border: "#4C566A"},
	},
	"gruvbox-dark": {
		Name:  "gruvbox-dark",
		Light: Palette{Accent: "#fabd2f", Success: "#b8bb26", Failure: "#fb4934", Muted: "#928374", Tool: "#d3869b", Background: "#282828", Text: "#EBDBB2", Quote: "#fe8019", Code: "#83a598", Border: "#504945"},
		Dark:  Palette{Accent: "#fabd2f", Success: "#b8bb26", Failure: "#fb4934", Muted: "#928374", Tool: "#d3869b", Background: "#282828", Text: "#EBDBB2", Quote: "#fe8019", Code: "#83a598", Border: "#504945"},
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
	if p.Background == "" {
		p.Background = fallback.Background
	}
	if p.Text == "" {
		p.Text = fallback.Text
	}
	if p.Quote == "" {
		p.Quote = fallback.Quote
	}
	if p.Code == "" {
		p.Code = fallback.Code
	}
	if p.Border == "" {
		p.Border = fallback.Border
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
	background := lipgloss.Color(p.Background)
	text := lipgloss.Color(p.Text)
	quote := lipgloss.Color(p.Quote)
	code := lipgloss.Color(p.Code)
	border := lipgloss.Color(p.Border)

	return theme{
		user:        lipgloss.NewStyle().Foreground(accent).Background(background).Bold(true),
		assistant:   lipgloss.NewStyle().Foreground(text).Background(background),
		tool:        lipgloss.NewStyle().Foreground(tool).Background(background),
		success:     lipgloss.NewStyle().Foreground(success).Background(background),
		failure:     lipgloss.NewStyle().Foreground(failure).Background(background),
		errText:     lipgloss.NewStyle().Foreground(failure).Background(background),
		dim:         lipgloss.NewStyle().Foreground(muted).Background(background),
		accent:      lipgloss.NewStyle().Foreground(accent).Background(background),
		box:         lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).BorderBackground(background).Background(background),
		boxTitle:    lipgloss.NewStyle().Foreground(accent).Background(background).Bold(true),
		screen:      lipgloss.NewStyle().Background(background),
		text:        lipgloss.NewStyle().Foreground(text).Background(background),
		quote:       lipgloss.NewStyle().Foreground(quote).Background(background),
		code:        lipgloss.NewStyle().Foreground(code).Background(background),
		bold:        lipgloss.NewStyle().Foreground(text).Background(background).Bold(true),
		cursorBlock: lipgloss.NewStyle().Foreground(accent).Background(background),
	}
}

// newTheme builds the default theme for the terminal.
func newTheme() theme {
	th, _ := resolveTheme("default", "auto", nil)
	return th
}
