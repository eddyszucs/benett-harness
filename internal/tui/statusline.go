// The custom status line.
//
// A status-line script is the user's own command, fed the session data as
// JSON on its standard input and refreshed on an interval. The script runs
// only for the active tab, in that tab's working directory, with the safe
// environment of internal/env; its first output line is shown between the
// task panel and the prompt. Failures keep the last good text and are
// reported once per distinct error.
//
// This is code execution on a timer: the same trust conversation as hooks.
// It lives in the user configuration only, and an untrusted project's
// status_line command is stripped by safeProjectConfig.

package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// defaultStatusInterval is the refresh interval when the configuration
// names none.
const defaultStatusInterval = 5 * time.Second

// statusTimeout is how long one run of the status-line script may take.
const statusTimeout = 2 * time.Second

// statusTickInterval is how often the session checks whether the active
// tab's status-line script is due.
const statusTickInterval = time.Second

// statusTickMsg wakes the status-line scheduler.
type statusTickMsg struct{}

// statusLineResultMsg carries the result of one run of the script of a tab.
type statusLineResultMsg struct {
	tab  *tab
	text string
	err  error
}

// statusPayload is the JSON document handed to the status-line script on
// its standard input.
type statusPayload struct {
	Model               string      `json:"model"`
	Branch              string      `json:"branch"`
	WorkDir             string      `json:"workdir"`
	Mode                string      `json:"mode"`
	Profile             string      `json:"profile"`
	Effort              string      `json:"effort"`
	ContextPercent      int         `json:"context_percent"`
	TokensIn            int         `json:"tokens_in"`
	TokensOut           int         `json:"tokens_out"`
	CacheReadTokens     int         `json:"cache_read_tokens"`
	CacheCreationTokens int         `json:"cache_creation_tokens"`
	CacheHitPercent     int         `json:"cache_hit_percent"`
	CostUSD             *float64    `json:"cost_usd"`
	SessionID           string      `json:"session_id"`
	Tabs                []statusTab `json:"tabs"`
	Timestamp           string      `json:"timestamp"`
}

// statusTab is one entry of the tabs array of the payload.
type statusTab struct {
	Title string `json:"title"`
	State string `json:"state"`
}

// normalizeStatusInterval applies the default interval.
func normalizeStatusInterval(interval time.Duration) time.Duration {
	if interval <= 0 {
		return defaultStatusInterval
	}
	return interval
}

// statusTick fires the status-line scheduler.
func statusTick() tea.Cmd {
	return tea.Tick(statusTickInterval, func(time.Time) tea.Msg {
		return statusTickMsg{}
	})
}

// statusConfigured reports whether any tab has a status-line script.
func (m *model) statusConfigured() bool {
	for _, t := range m.tabs {
		if t != nil && strings.TrimSpace(t.statusCmd) != "" {
			return true
		}
	}
	return false
}

// dueStatusRun starts one run of the status-line script of a tab when its
// interval has elapsed. It returns nil when the script is not configured
// or not due.
func (m *model) dueStatusRun(t *tab, now time.Time) tea.Cmd {
	if t == nil || strings.TrimSpace(t.statusCmd) == "" {
		return nil
	}
	if !t.statusNext.IsZero() && now.Before(t.statusNext) {
		return nil
	}
	t.statusNext = now.Add(normalizeStatusInterval(t.statusInterval))

	payload, err := m.statusPayload(t, now)
	if err != nil {
		return nil
	}
	runner := m.statusRunner
	if runner == nil {
		runner = defaultStatusRunner
	}
	command := t.statusCmd
	workDir := t.workDir
	body := string(payload)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
		defer cancel()
		text, err := runner(ctx, command, workDir, body)
		return statusLineResultMsg{tab: t, text: text, err: err}
	}
}

// defaultStatusRunner runs the status-line script in the platform shell.
func defaultStatusRunner(ctx context.Context, command, workDir, payload string) (string, error) {
	stdout, _, err := runShellScript(ctx, command, workDir, nil, payload)
	if err != nil {
		return "", err
	}
	return stdout, nil
}

// applyStatusTick runs the active tab's script when due and arms the next
// tick. The tick chain stops when no tab has a script.
func (m *model) applyStatusTick(now time.Time) tea.Cmd {
	if !m.statusConfigured() {
		return nil
	}
	run := m.dueStatusRun(m.tab, now)
	return tea.Batch(run, statusTick())
}

// applyStatusResult stores the output of a status-line run or reports its
// failure once per distinct message. The last good text stays on failure.
func (m *model) applyStatusResult(msg statusLineResultMsg) {
	t := msg.tab
	if t == nil || !m.hasTab(t) {
		return
	}
	if msg.err != nil {
		if t.statusFailed == nil {
			t.statusFailed = map[string]bool{}
		}
		key := stripControlSequences(msg.err.Error())
		if !t.statusFailed[key] {
			t.statusFailed[key] = true
			t.conv.addNote("status line: " + key)
			t.scroll = 0
		}
		return
	}
	t.statusText = trimScriptOutput(msg.text)
}

// statusPayload builds the JSON document of a tab's session data.
func (m *model) statusPayload(t *tab, now time.Time) ([]byte, error) {
	effort := ""
	if t.effortFn != nil {
		effort = t.effortFn()
	}
	mode := ""
	if t.modeFn != nil {
		mode = t.modeFn()
	}

	percent := -1
	if t.contextWindow > 0 && !t.contextUnmeasured {
		p := int(math.Round(100 * float64(t.contextTokens) / float64(t.contextWindow)))
		if p < 0 {
			p = 0
		}
		if p > 100 {
			p = 100
		}
		percent = p
	}

	var cost *float64
	if t.sessionCostFn != nil {
		if value, priced := t.sessionCostFn(); priced {
			v := value
			cost = &v
		}
	}

	tabs := make([]statusTab, 0, len(m.tabs))
	for _, other := range m.tabs {
		state := "idle"
		switch {
		case other == m.tab:
			state = "active"
		case other.needsInput:
			state = "needs-input"
		case other.unread:
			state = "unread"
		case other.running:
			state = "running"
		}
		tabs = append(tabs, statusTab{Title: tabTitle(other), State: state})
	}

	// The hit ratio is the cached share of the total input, or -1 while
	// no input has been measured (the same unknown marker as the context
	// percentage). InputTokens holds the uncached share, so the total is
	// TotalInputTokens().
	totalInput := t.usage.TotalInputTokens()
	hitPercent := -1
	if totalInput > 0 {
		hitPercent = t.usage.CacheReadTokens * 100 / totalInput
	}

	payload := statusPayload{
		Model:               t.model,
		Branch:              t.branch,
		WorkDir:             t.workDir,
		Mode:                mode,
		Profile:             t.profile,
		Effort:              effort,
		ContextPercent:      percent,
		TokensIn:            totalInput,
		TokensOut:           t.usage.OutputTokens,
		CacheReadTokens:     t.usage.CacheReadTokens,
		CacheCreationTokens: t.usage.CacheCreationTokens,
		CacheHitPercent:     hitPercent,
		CostUSD:             cost,
		SessionID:           m.tabSessionID(t),
		Tabs:                tabs,
		Timestamp:           now.UTC().Format(time.RFC3339),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode status payload: %w", err)
	}
	return data, nil
}

// statusScriptLine renders the status-line output as one row above the
// prompt, cut to the terminal width. It is nil when the script has not
// produced text yet.
func (m *model) statusScriptLine(width int) []string {
	text := m.statusText
	if text == "" {
		return nil
	}
	if width < 1 {
		width = defaultWidth
	}
	return []string{m.theme.dim.Render(truncateEnd(text, width))}
}
