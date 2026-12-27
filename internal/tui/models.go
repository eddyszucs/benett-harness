// The modals for providers, models and reasoning effort.
//
// /connect saves the API key of a provider to the user configuration, pasted
// once into a masked input: the key is never shown, logged or written to the
// project configuration. /models and /model switch the model of a session
// mid-session, and /effort sets the reasoning effort level. The conversation
// continues: only the brain changes.

package tui

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// ModelInfo is one model of the session for the /models picker.
type ModelInfo struct {
	// Qualified is the model id including its provider, "provider/model".
	Qualified string
	// Provider is the routing name of the provider that serves the model.
	Provider string
	// Model is the bare model id sent to the provider.
	Model string
	// Window is the context window of the model in tokens.
	Window int
	// Configured reports whether the provider is in the running registry.
	// A catalog entry of a provider that is not configured is listed but
	// cannot be switched to until the provider is connected and benett
	// restarts.
	Configured bool
	// Source says where the entry comes from: "config" or "catalog".
	Source string
	// APIType is the wire format of the provider ("anthropic" or "openai"),
	// or empty when unknown.
	APIType string
	// EffortLevels are the effort levels the model accepts, in canonical
	// order, resolved with the configuration override applied. Empty when
	// the model reports no levels (toggle-only or reasoning-less).
	EffortLevels []string
	// ReasoningKind says how reasoning is requested: "none", "toggle",
	// "effort" or "budget".
	ReasoningKind string
	// EffortHeuristic marks effort levels that come from the legacy family
	// heuristic rather than the embedded snapshot or a configuration
	// override.
	EffortHeuristic bool
	// Current marks the model the session is using now.
	Current bool
}

// EffortInfo is the reasoning capability of the current model for the
// effort picker and its notes. Levels, ReasoningKind and DefaultEffort are
// resolved with the configuration override applied and with the wire format
// of the provider in mind.
type EffortInfo struct {
	// Model is the qualified model id in use.
	Model string
	// Levels are the display levels of the effort picker, already resolved
	// for the wire format: the session drops a level the wire would not
	// send and derives the legacy low/medium/high levels of an Anthropic
	// budget model without recorded levels. Empty means the model offers
	// off only.
	Levels []string
	// ReasoningKind says how reasoning is requested: "none", "toggle",
	// "effort" or "budget".
	ReasoningKind string
	// DefaultEffort is the informational default effort of the model: a
	// picker preselect hint only. It is never auto-sent; applying it goes
	// through SetEffort like any other choice.
	DefaultEffort string
}

// ProviderInfo is one provider of the /connect picker.
type ProviderInfo struct {
	// Name is the routing name of the provider.
	Name string
	// Label is the human-readable name, or "custom" for a provider that is
	// declared in the configuration and not in the catalog.
	Label string
	// BaseURL is the configured or default API root.
	BaseURL string
	// APIType is the wire format of the provider.
	APIType string
	// KeyEnv is the environment variable that may hold the key.
	KeyEnv string
	// EnvSet reports whether KeyEnv is set in the environment. It is a
	// presence flag only: the value is never read into the interface.
	EnvSet bool
	// KeyInConfig reports whether the user configuration holds a key for
	// the provider. It is a presence flag only.
	KeyInConfig bool
	// Configured reports whether the provider is in the running registry.
	Configured bool
	// Custom marks a configuration-declared provider that is not in the
	// catalog.
	Custom bool
	// Auth says whether the provider requires an API key: empty means
	// required, "none" is an unauthenticated local endpoint. It mirrors
	// the catalog and the configuration.
	Auth string
}

// modelsState is what the modal of the model picker shows.
type modelsState struct {
	entries   []ModelInfo
	selected  int
	scroll    int
	status    string
	statusErr bool
}

// selectedEntry returns the highlighted model.
func (s *modelsState) selectedEntry() (ModelInfo, bool) {
	if s.selected < 0 || s.selected >= len(s.entries) {
		return ModelInfo{}, false
	}
	return s.entries[s.selected], true
}

// move moves the selection by delta entries.
func (s *modelsState) move(delta int) {
	if len(s.entries) == 0 {
		return
	}
	s.selected += delta
	if s.selected >= len(s.entries) {
		s.selected = len(s.entries) - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
}

// setStatus records the result of an action.
func (s *modelsState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// effortState is what the modal of the effort picker shows.
type effortState struct {
	choices   []string
	selected  int
	status    string
	statusErr bool
}

// setStatus records the result of an action.
func (s *effortState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// effortChoices are the static levels of the effort picker, in order, used
// when the session supplies no capability information. "off" maps to the
// empty level.
var effortChoices = []string{"off", "low", "medium", "high"}

// effortVocabulary is the effort vocabulary shown in the usage note and in
// the help overlay.
const effortVocabulary = "off|none|minimal|low|medium|high|xhigh|max"

// contextState is what the modal of the context window picker shows.
type contextState struct {
	choices   []int
	selected  int
	status    string
	statusErr bool
}

// setStatus records the result of an action.
func (s *contextState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// contextWindowChoices are the context window presets of the picker, in
// order. Zero is auto: the window resolved for the configured model.
var contextWindowChoices = []int{0, 32_000, 64_000, 128_000, 200_000, 256_000, 512_000, 1_000_000}

// connectState is what the modal of the provider picker shows.
type connectState struct {
	providers []ProviderInfo
	selected  int
	scroll    int

	// entering says the modal is reading the key of the selected provider
	// in the masked input.
	entering bool
	target   ProviderInfo
	key      []rune

	status    string
	statusErr bool
}

// setStatus records the result of an action.
func (s *connectState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// move moves the selection by delta entries.
func (s *connectState) move(delta int) {
	if len(s.providers) == 0 {
		return
	}
	s.selected += delta
	if s.selected >= len(s.providers) {
		s.selected = len(s.providers) - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
}

// maskedKey renders the typed key as one bullet per rune. The key itself
// never reaches the screen.
func (s *connectState) maskedKey() string {
	if len(s.key) == 0 {
		return ""
	}
	return strings.Repeat("•", len(s.key))
}

// parseNamedCommand reports whether a prompt is a command with a name and
// returns its arguments.
func parseNamedCommand(text, name string) (args string, ok bool) {
	got, args, ok := skills.ParseCommand(text)
	return args, ok && got == name
}

// parseModelsCommand reports whether a prompt is the /models command.
func parseModelsCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "models"
}

// parseModelCommand reports whether a prompt is the /model command and
// returns its argument.
func parseModelCommand(text string) (string, bool) {
	return parseNamedCommand(text, "model")
}

// parseEffortCommand reports whether a prompt is the /effort command and
// returns its argument.
func parseEffortCommand(text string) (string, bool) {
	return parseNamedCommand(text, "effort")
}

// parseContextCommand reports whether a prompt is the /context command and
// returns its argument.
func parseContextCommand(text string) (string, bool) {
	return parseNamedCommand(text, "context")
}

// parseConnectCommand reports whether a prompt is the /connect command.
func parseConnectCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "connect"
}

// openModels opens the model picker for the active session.
//
// Switching the model touches the loop and the provider calls of the
// session, so it is refused while a request is running, the same guard as
// the other session commands.
func (m *model) openModels() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	if m.modelListFn == nil {
		m.conv.addNote("the model picker is not available in this session")
		m.scroll = 0
		return m, nil
	}
	entries := m.modelListFn()
	if len(entries) == 0 {
		m.conv.addNote("no models are available: configure a provider with /connect")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &modelsState{entries: entries}
	for i, entry := range entries {
		if entry.Current {
			state.selected = i
			break
		}
	}
	m.models = state
	m.input.blur()
	return m, nil
}

// handleModelsKey handles the keys of the model picker.
func (m *model) handleModelsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.models
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.models = nil
		return m, m.input.focus()
	case "ctrl+c":
		m.stop()
		return m, tea.Quit
	case "up":
		state.move(-1)
		return m, nil
	case "down":
		state.move(1)
		return m, nil
	case "pgup":
		state.move(-m.pickerRows())
		return m, nil
	case "pgdown":
		state.move(m.pickerRows())
		return m, nil
	case "enter":
		entry, ok := state.selectedEntry()
		if !ok {
			return m, nil
		}
		if !entry.Configured {
			state.setStatus(fmt.Sprintf(
				"%s is not configured in this session — run /connect first, then restart benett", entry.Provider), true)
			return m, nil
		}
		if m.setModelFn == nil {
			state.setStatus("cannot switch the model in this session", true)
			return m, nil
		}
		_, window, err := m.setModelFn(entry.Qualified)
		if err != nil {
			state.setStatus(fmt.Sprintf("switch failed: %v", err), true)
			return m, nil
		}
		m.models = nil
		m.noteModelSwitched(entry, window)
		return m, m.input.focus()
	default:
		return m, nil
	}
}

// switchModelDirect handles /model <name>: it resolves the name against the
// models of the session and switches to the one it names.
func (m *model) switchModelDirect(name string) (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	if m.modelListFn == nil {
		m.conv.addNote("the model picker is not available in this session")
		m.scroll = 0
		return m, nil
	}
	entries := m.modelListFn()
	entry, err := resolveModelName(entries, name)
	if err != nil {
		m.conv.addNote(err.Error())
		m.scroll = 0
		return m, nil
	}
	if !entry.Configured {
		m.conv.addNote(fmt.Sprintf(
			"%s is not configured in this session — run /connect first, then restart benett", entry.Provider))
		m.scroll = 0
		return m, nil
	}
	if m.setModelFn == nil {
		m.conv.addNote("cannot switch the model in this session")
		m.scroll = 0
		return m, nil
	}
	if _, window, err := m.setModelFn(entry.Qualified); err != nil {
		m.conv.addNote(fmt.Sprintf("model switch failed: %v", err))
		m.scroll = 0
		return m, nil
	} else {
		m.noteModelSwitched(entry, window)
	}
	return m, nil
}

// resolveModelName resolves a name typed after /model against the models of
// the session: an exact qualified id wins, then a bare model id when it
// names exactly one model. An ambiguous or unknown name is an error that
// says so.
func resolveModelName(entries []ModelInfo, name string) (ModelInfo, error) {
	name = strings.TrimSpace(name)
	for _, entry := range entries {
		if entry.Qualified == name {
			return entry, nil
		}
	}
	var matches []ModelInfo
	for _, entry := range entries {
		if entry.Model == name {
			matches = append(matches, entry)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return ModelInfo{}, fmt.Errorf("unknown model %q: run /models to see the models of this session", name)
	default:
		qualified := make([]string, 0, len(matches))
		for _, match := range matches {
			qualified = append(qualified, match.Qualified)
		}
		return ModelInfo{}, fmt.Errorf("model %q is ambiguous: it matches %s", name, strings.Join(qualified, ", "))
	}
}

// noteModelSwitched updates the tab and shows the result of a switch.
func (m *model) noteModelSwitched(entry ModelInfo, window int) {
	m.model = entry.Qualified
	if window > 0 {
		m.contextWindow = window
	} else if entry.Window > 0 {
		m.contextWindow = entry.Window
	}
	// The effective window of the new model already accounts for the
	// session override, so the override marker follows it.
	if m.contextOverrideFn != nil {
		m.contextOverride = m.contextOverrideFn()
	}
	m.conv.addNote(fmt.Sprintf("model switched to %s (context %s)",
		entry.Qualified, formatModelWindow(m.contextWindow)))
	if effort := m.effort(); effort != "" && !modelInfoSupportsEffort(entry, effort) {
		levels := entry.EffortLevels
		if infoLevels, known := m.effortDisplayLevels(); known {
			levels = infoLevels
		}
		m.conv.addNote(unsupportedEffortNote(effort, entry.Model, levels))
	}
	m.scroll = 0
}

// modelInfoSupportsEffort reports whether the wire would send the effort
// for a row of the model picker, mirroring the wire format of the provider.
// A row without capability information falls back to the provider-aware
// family rule.
func modelInfoSupportsEffort(entry ModelInfo, effort string) bool {
	if entry.ReasoningKind == "" {
		return provider.SupportsEffortFor(entry.Provider, entry.Model)
	}
	apiType := entry.APIType
	if apiType == "" {
		if cat, ok := provider.CatalogProviderByName(entry.Provider); ok {
			apiType = cat.APIType
		}
	}
	record := provider.CatalogModel{
		ReasoningKind: entry.ReasoningKind,
		EffortLevels:  entry.EffortLevels,
	}
	return provider.EffortSendable(record, !entry.EffortHeuristic, entry.Provider, apiType, entry.Model, effort)
}

// unsupportedEffortNote names the levels a model does support when a
// requested level cannot be sent to it. Empty levels mean only off is
// supported.
func unsupportedEffortNote(level, model string, levels []string) string {
	supported := "off"
	if len(levels) > 0 {
		supported = strings.Join(levels, ", ") + ", or off"
	}
	return fmt.Sprintf("effort %s is not supported by %s (supported: %s): the setting is kept but not sent",
		level, model, supported)
}

// effortInfo returns the reasoning capability of the current model and
// whether it is known. A session without capability information keeps the
// static legacy choices.
func (m *model) effortInfo() (EffortInfo, bool) {
	if m.effortInfoFn == nil {
		return EffortInfo{}, false
	}
	info := m.effortInfoFn()
	if info.ReasoningKind == "" {
		return EffortInfo{}, false
	}
	return info, true
}

// effortDisplayLevels returns the display levels of the current model and
// whether the capability is known. The session resolves the levels for the
// wire format already; the interface does not reinterpret them.
func (m *model) effortDisplayLevels() ([]string, bool) {
	info, known := m.effortInfo()
	if !known {
		return nil, false
	}
	return info.Levels, true
}

// effortPickChoices returns the choices of the effort picker: "off" followed
// by the display levels of the current model, or the static legacy choices
// when the session provides no capability information.
func (m *model) effortPickChoices() []string {
	levels, known := m.effortDisplayLevels()
	if !known {
		return append([]string(nil), effortChoices...)
	}
	choices := make([]string, 0, 1+len(levels))
	choices = append(choices, "off")
	choices = append(choices, levels...)
	return choices
}

// clampEffortChoice returns the highest offered level at or below the
// requested one, or "" when the current model offers none of them.
func (m *model) clampEffortChoice(requested string) string {
	levels, known := m.effortDisplayLevels()
	if !known || len(levels) == 0 || requested == "" || requested == "off" {
		return ""
	}
	return provider.ClampEffortFor(provider.CatalogModel{EffortLevels: levels}, requested)
}

// openEffort opens the effort picker.
func (m *model) openEffort() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	if m.setEffortFn == nil {
		m.conv.addNote("effort is not available in this session")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &effortState{choices: m.effortPickChoices()}
	stored := m.effort()
	if stored == "off" {
		stored = ""
	}
	selectChoice := func(level string) bool {
		if level == "" || level == "off" {
			return false
		}
		for i, choice := range state.choices {
			if choice == level {
				state.selected = i
				return true
			}
		}
		return false
	}
	// Preselect order: the stored session effort when the model offers it,
	// else the clamped informational default of the model when offered,
	// else the clamped stored level, else off. Preselecting never changes
	// the stored setting and never sends anything: enter still goes through
	// SetEffort like any other choice.
	selected := selectChoice(stored)
	if !selected {
		if info, known := m.effortInfo(); known && info.DefaultEffort != "" {
			selected = selectChoice(m.clampEffortChoice(info.DefaultEffort))
		}
	}
	if !selected {
		selected = selectChoice(m.clampEffortChoice(stored))
	}
	if !selected {
		for i, choice := range state.choices {
			if choice == "off" {
				state.selected = i
				break
			}
		}
	}
	m.effortPicker = state
	m.input.blur()
	return m, nil
}

// handleEffortKey handles the keys of the effort picker.
func (m *model) handleEffortKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.effortPicker
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.effortPicker = nil
		return m, m.input.focus()
	case "ctrl+c":
		m.stop()
		return m, tea.Quit
	case "up":
		if state.selected > 0 {
			state.selected--
		}
		return m, nil
	case "down":
		if state.selected < len(state.choices)-1 {
			state.selected++
		}
		return m, nil
	case "enter":
		if state.selected < 0 || state.selected >= len(state.choices) {
			return m, nil
		}
		choice := state.choices[state.selected]
		if err := m.applyEffort(choice); err != nil {
			state.setStatus(fmt.Sprintf("effort failed: %v", err), true)
			return m, nil
		}
		m.effortPicker = nil
		return m, m.input.focus()
	default:
		return m, nil
	}
}

// setEffortDirect handles /effort <level>.
func (m *model) setEffortDirect(level string) (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	normalized, err := config.NormalizeEffort(level)
	if err != nil {
		m.conv.addNote("usage: /effort [" + effortVocabulary + "]")
		m.scroll = 0
		return m, nil
	}
	choice := normalized
	if choice == "" {
		choice = "off"
	}
	if err := m.applyEffort(choice); err != nil {
		m.conv.addNote(fmt.Sprintf("effort failed: %v", err))
		m.scroll = 0
	}
	return m, nil
}

// applyEffort sets the effort level through the session and notes the
// result: whether the current model supports it.
func (m *model) applyEffort(level string) error {
	if m.setEffortFn == nil {
		return fmt.Errorf("effort is not available in this session")
	}
	supported, err := m.setEffortFn(level)
	if err != nil {
		return err
	}
	normalized, normalizeErr := config.NormalizeEffort(level)
	if normalizeErr != nil {
		normalized = strings.ToLower(strings.TrimSpace(level))
	}
	levels, known := m.effortDisplayLevels()
	m.conv.addNote(effortNote(normalized, supported, m.modelLabel(), levels, known))
	m.scroll = 0
	return nil
}

// effortNote is the remark shown after an effort change.
func effortNote(level string, supported bool, model string, levels []string, known bool) string {
	if level == "" {
		return "effort off"
	}
	if supported {
		return fmt.Sprintf("effort set to %s (supported by %s)", level, model)
	}
	if known {
		return unsupportedEffortNote(level, model, levels)
	}
	return fmt.Sprintf("effort set to %s — not supported by %s: the setting is kept but not sent", level, model)
}

// modelLabel returns the label of the model for the notes.
func (m *model) modelLabel() string {
	if label := stripControlSequences(m.model); label != "" {
		return label
	}
	return "the current model"
}

// effort returns the reasoning effort level of the session: empty when off.
func (m *model) effort() string {
	if m.effortFn == nil {
		return ""
	}
	return m.effortFn()
}

// openContext opens the context window picker.
func (m *model) openContext() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	if m.setContextWindowFn == nil {
		m.conv.addNote("context window is not available in this session")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &contextState{}
	// A current override outside the presets stays selectable, right after
	// auto, so the picker can show it as the current choice.
	for _, choice := range contextWindowChoices {
		state.choices = append(state.choices, choice)
		if choice == 0 && m.contextOverride > 0 && !isContextPreset(m.contextOverride) {
			state.choices = append(state.choices, m.contextOverride)
		}
	}
	for i, choice := range state.choices {
		if choice == m.contextOverride {
			state.selected = i
			break
		}
	}
	m.contextPicker = state
	m.input.blur()
	return m, nil
}

// isContextPreset reports whether a context window is one of the picker
// presets.
func isContextPreset(tokens int) bool {
	for _, choice := range contextWindowChoices {
		if choice == tokens {
			return true
		}
	}
	return false
}

// contextChoiceLabel renders one choice of the context window picker.
func contextChoiceLabel(choice, override, effective int) string {
	if choice == 0 {
		if override == 0 {
			return fmt.Sprintf("auto (resolved %s)", formatModelWindow(effective))
		}
		return "auto"
	}
	label := formatModelWindow(choice)
	if !isContextPreset(choice) {
		label += " (override)"
	}
	return label
}

// handleContextKey handles the keys of the context window picker.
func (m *model) handleContextKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.contextPicker
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.contextPicker = nil
		return m, m.input.focus()
	case "ctrl+c":
		m.stop()
		return m, tea.Quit
	case "up":
		if state.selected > 0 {
			state.selected--
		}
		return m, nil
	case "down":
		if state.selected < len(state.choices)-1 {
			state.selected++
		}
		return m, nil
	case "enter":
		if state.selected < 0 || state.selected >= len(state.choices) {
			return m, nil
		}
		choice := state.choices[state.selected]
		if err := m.applyContext(choice); err != nil {
			state.setStatus(fmt.Sprintf("context failed: %v", err), true)
			return m, nil
		}
		m.contextPicker = nil
		return m, m.input.focus()
	default:
		return m, nil
	}
}

// parseContextTokens parses the token count of /context: a positive integer
// with an optional k (thousand) or m (million) suffix, matching the labels of
// the picker.
func parseContextTokens(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	multiplier := 1
	switch text[len(text)-1] {
	case 'k', 'K':
		multiplier = 1_000
		text = text[:len(text)-1]
	case 'm', 'M':
		multiplier = 1_000_000
		text = text[:len(text)-1]
	}
	if text == "" {
		return 0, false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(text)
	if err != nil || value <= 0 {
		return 0, false
	}
	if value > math.MaxInt/multiplier {
		return 0, false
	}
	return value * multiplier, true
}

// setContextDirect handles /context <tokens> and /context auto.
func (m *model) setContextDirect(arg string) (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	normalized := strings.ToLower(strings.TrimSpace(arg))
	tokens := 0
	switch normalized {
	case "auto", "off":
	default:
		value, ok := parseContextTokens(normalized)
		if !ok {
			m.conv.addNote("usage: /context [auto|<tokens>[k|m]]")
			m.scroll = 0
			return m, nil
		}
		tokens = value
	}
	if err := m.applyContext(tokens); err != nil {
		m.conv.addNote(fmt.Sprintf("context failed: %v", err))
		m.scroll = 0
	}
	return m, nil
}

// applyContext sets the session context window override through the session
// and notes the result.
func (m *model) applyContext(tokens int) error {
	if m.setContextWindowFn == nil {
		return fmt.Errorf("context window is not available in this session")
	}
	effective, override, err := m.setContextWindowFn(tokens)
	if err != nil {
		return err
	}
	m.contextWindow = effective
	m.contextOverride = override
	if tokens == 0 || override == 0 {
		m.conv.addNote(fmt.Sprintf("context window auto (%s)", formatModelWindow(effective)))
	} else {
		m.conv.addNote(fmt.Sprintf("context window set to %s (override)", formatModelWindow(effective)))
	}
	m.scroll = 0
	return nil
}

// openConnect opens the provider picker.
func (m *model) openConnect() (tea.Model, tea.Cmd) {
	if m.connectFn == nil {
		m.conv.addNote("connect is not available in this session")
		m.scroll = 0
		return m, nil
	}
	providers := m.providerInfos()
	if len(providers) == 0 {
		m.conv.addNote("no providers are available")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.connect = &connectState{providers: providers}
	m.input.blur()
	return m, nil
}

// providerInfos returns the providers of the connect picker: the ones of the
// session when the composition root provides them, the embedded catalog
// otherwise.
func (m *model) providerInfos() []ProviderInfo {
	if m.providersFn != nil {
		return m.providersFn()
	}
	list := make([]ProviderInfo, 0, len(provider.CatalogProviders))
	for _, cp := range provider.CatalogProviders {
		list = append(list, ProviderInfo{
			Name:    cp.Name,
			Label:   cp.Label,
			BaseURL: cp.BaseURL,
			APIType: cp.APIType,
			KeyEnv:  cp.KeyEnv,
			EnvSet:  cp.KeyEnv != "" && os.Getenv(cp.KeyEnv) != "",
			Auth:    cp.Auth,
		})
	}
	return list
}

// handleConnectKey handles the keys of the connect picker and of the masked
// key input.
func (m *model) handleConnectKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.connect
	if state == nil {
		return m, nil
	}

	if state.entering {
		return m.handleConnectKeyInput(state, msg)
	}

	switch msg.String() {
	case "esc":
		m.connect = nil
		return m, m.input.focus()
	case "ctrl+c":
		m.stop()
		return m, tea.Quit
	case "up":
		state.move(-1)
		return m, nil
	case "down":
		state.move(1)
		return m, nil
	case "pgup":
		state.move(-m.pickerRows())
		return m, nil
	case "pgdown":
		state.move(m.pickerRows())
		return m, nil
	case "enter":
		if state.selected < 0 || state.selected >= len(state.providers) {
			return m, nil
		}
		state.target = state.providers[state.selected]
		state.key = nil
		state.status = ""
		state.statusErr = false
		if state.target.Auth == "none" {
			// A provider that needs no key is saved at once: there is no
			// key to paste.
			return m.saveConnectKey(state, "")
		}
		state.entering = true
		return m, nil
	default:
		return m, nil
	}
}

// saveConnectKey saves the key of the target provider of the connect modal
// and closes the modal on success.
//
// The key must never reach the screen: an error that echoes it is scrubbed
// before it is shown.
func (m *model) saveConnectKey(state *connectState, key string) (tea.Model, tea.Cmd) {
	if m.connectFn == nil {
		state.setStatus("cannot save a key in this session", true)
		return m, nil
	}
	if err := m.connectFn(state.target.Name, key); err != nil {
		text := err.Error()
		if key != "" {
			text = strings.ReplaceAll(text, key, "[redacted]")
		}
		state.setStatus("could not save the key: "+text, true)
		return m, nil
	}
	name := state.target.Name
	state.key = nil
	m.connect = nil
	m.conv.addNote(fmt.Sprintf("saved to user config — restart benett to use %s", name))
	m.scroll = 0
	return m, m.input.focus()
}

// handleConnectKeyInput handles the masked input of a provider's key.
func (m *model) handleConnectKeyInput(state *connectState, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.connect = nil
		state.key = nil
		return m, m.input.focus()
	case "ctrl+c":
		state.key = nil
		m.stop()
		return m, tea.Quit
	case "enter":
		key := strings.TrimSpace(string(state.key))
		if key == "" {
			state.setStatus("a key is required", true)
			return m, nil
		}
		return m.saveConnectKey(state, key)
	case "backspace", "ctrl+h":
		if len(state.key) > 0 {
			state.key = state.key[:len(state.key)-1]
		}
		return m, nil
	case "ctrl+u":
		state.key = nil
		return m, nil
	default:
		if msg.Type == tea.KeyRunes {
			state.key = append(state.key, msg.Runes...)
			return m, nil
		}
		if msg.String() == " " {
			state.key = append(state.key, ' ')
			return m, nil
		}
		return m, nil
	}
}

// pickerRows is how many choice rows a picker modal shows at once.
func (m *model) pickerRows() int {
	rows := m.availableHeight() - 11
	if rows < 1 {
		rows = 1
	}
	return rows
}

// adjustPickerScroll moves the window so the selection stays visible.
func adjustPickerScroll(selected, scroll, rows, total int) int {
	if selected < scroll {
		scroll = selected
	}
	if selected >= scroll+rows {
		scroll = selected - rows + 1
	}
	if maxScroll := total - rows; scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	return scroll
}

// formatModelWindow renders a context window for the picker.
func formatModelWindow(tokens int) string {
	if tokens <= 0 {
		return "?"
	}
	return formatContextWindow(tokens)
}

// modelsBox renders the modal of the model picker.
func (m *model) modelsBox(width int) []string {
	state := m.models
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Models")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"switch mid-session; the conversation continues", contentWidth)))
	content = append(content, "")

	rows := m.pickerRows()
	scroll := adjustPickerScroll(state.selected, state.scroll, rows, len(state.entries))
	state.scroll = scroll
	end := scroll + rows
	if end > len(state.entries) {
		end = len(state.entries)
	}
	for i := scroll; i < end; i++ {
		content = append(content, m.modelsRow(i, state.entries[i], contentWidth))
	}

	content = append(content, "")
	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content, m.footerStyle(truncateEnd(
		"[enter] switch  [up/down] choose  [esc] close", contentWidth)))
	return boxLines(m.theme.box, content, width)
}

// modelsRow renders one model of the picker as one visual line.
func (m *model) modelsRow(index int, entry ModelInfo, width int) string {
	marker := "  "
	if index == m.models.selected {
		marker = "> "
	}
	label := entry.Qualified
	if entry.Current {
		label += " (current)"
		if m.contextOverride > 0 {
			label += " (override)"
		}
	}
	window := entry.Window
	if entry.Current && m.contextOverride > 0 {
		window = m.contextWindow
	}
	source := entry.Source
	if source == "" {
		source = "config"
	}
	effort := ""
	if len(entry.EffortLevels) > 0 {
		effort = "  effort: " + strings.Join(entry.EffortLevels, ",")
	}
	suffix := ""
	if !entry.Configured {
		suffix = "  not configured"
	}
	row := truncateEnd(fmt.Sprintf("%s%s  [%s %s]%s%s",
		marker, label, source, formatModelWindow(window), effort, suffix), width)
	if index == m.models.selected {
		return m.theme.accent.Render(row)
	}
	if !entry.Configured {
		return m.theme.dim.Render(row)
	}
	return m.theme.text.Render(row)
}

// effortBox renders the modal of the effort picker.
func (m *model) effortBox(width int) []string {
	state := m.effortPicker
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Reasoning effort")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"applies only where the model family supports it", contentWidth)))
	content = append(content, "")

	current := m.effort()
	if current == "" {
		current = "off"
	}
	for i, choice := range state.choices {
		marker := "  "
		if i == state.selected {
			marker = "> "
		}
		label := choice
		if choice == current {
			label += " (current)"
		}
		row := truncateEnd(marker+label, contentWidth)
		if i == state.selected {
			content = append(content, m.theme.accent.Render(row))
		} else {
			content = append(content, row)
		}
	}

	content = append(content, "")
	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content, m.footerStyle(truncateEnd(
		"[enter] set  [up/down] choose  [esc] close", contentWidth)))
	return boxLines(m.theme.box, content, width)
}

// contextBox renders the modal of the context window picker.
func (m *model) contextBox(width int) []string {
	state := m.contextPicker
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Context window")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"applies to this session only; not saved to config", contentWidth)))
	content = append(content, "")

	for i, choice := range state.choices {
		marker := "  "
		if i == state.selected {
			marker = "> "
		}
		label := contextChoiceLabel(choice, m.contextOverride, m.contextWindow)
		if choice == m.contextOverride {
			label += " (current)"
		}
		row := truncateEnd(marker+label, contentWidth)
		if i == state.selected {
			content = append(content, m.theme.accent.Render(row))
		} else {
			content = append(content, row)
		}
	}

	content = append(content, "")
	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content, m.footerStyle(truncateEnd(
		"[enter] set  [up/down] choose  [esc] close", contentWidth)))
	return boxLines(m.theme.box, content, width)
}

// connectBox renders the modal of the provider picker and of the masked key
// input. The key is never part of the content.
func (m *model) connectBox(width int) []string {
	state := m.connect
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}
	return boxLines(m.theme.box, m.connectContent(state, contentWidth), width)
}

// connectContent builds the lines of the connect modal.
func (m *model) connectContent(state *connectState, contentWidth int) []string {
	if state.entering {
		target := state.target
		content := []string{m.theme.boxTitle.Render("Connect " + target.Name)}
		content = append(content, m.theme.dim.Render(truncateEnd(
			"paste the API key; it is saved to the user config only, never shown", contentWidth)))
		content = append(content, "")
		auth := connectAuthLabel(target)
		content = append(content, truncateEnd(
			fmt.Sprintf("%s  %s  %s", target.Name, target.BaseURL, auth), contentWidth))
		keyLine := "key: " + state.maskedKey()
		if len(state.key) == 0 {
			keyLine = "key: (empty)"
		}
		content = append(content, truncateEnd(keyLine, contentWidth))
		content = append(content, "")
		if state.status != "" {
			style := m.theme.success
			if state.statusErr {
				style = m.theme.errText
			}
			content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
		}
		content = append(content, m.footerStyle(truncateEnd(
			"[enter] save  [backspace] edit  [esc] cancel", contentWidth)))
		return content
	}

	content := []string{m.theme.boxTitle.Render("Connect a provider")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"the key is saved to the user config outside the project; restart benett to use it", contentWidth)))
	content = append(content, "")

	rows := m.pickerRows()
	scroll := adjustPickerScroll(state.selected, state.scroll, rows, len(state.providers))
	state.scroll = scroll
	end := scroll + rows
	if end > len(state.providers) {
		end = len(state.providers)
	}
	for i := scroll; i < end; i++ {
		content = append(content, m.connectRow(i, state.providers[i], contentWidth))
	}

	content = append(content, "")
	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content, m.footerStyle(truncateEnd(
		"[enter] paste a key  [up/down] choose  [esc] close", contentWidth)))
	return content
}

// connectAuthLabel describes the auth state of a provider without ever
// showing a credential value.
func connectAuthLabel(p ProviderInfo) string {
	switch {
	case p.KeyInConfig:
		return "key in config"
	case p.KeyEnv != "" && p.EnvSet:
		return "env " + p.KeyEnv + " set"
	case p.KeyEnv != "":
		return "env " + p.KeyEnv + " missing"
	default:
		return "no key required"
	}
}

// connectRow renders one provider of the connect picker.
func (m *model) connectRow(index int, p ProviderInfo, width int) string {
	marker := "  "
	if index == m.connect.selected {
		marker = "> "
	}
	name := p.Name
	if p.Custom {
		name += " (custom)"
	}
	state := "not configured"
	if p.Configured {
		state = "configured"
	}
	row := truncateEnd(fmt.Sprintf("%s%s  %s  %s  %s",
		marker, name, truncateEnd(p.BaseURL, 28), connectAuthLabel(p), state), width)
	if index == m.connect.selected {
		return m.theme.accent.Render(row)
	}
	if !p.Configured && !p.EnvSet && !p.KeyInConfig {
		return m.theme.dim.Render(row)
	}
	return row
}
