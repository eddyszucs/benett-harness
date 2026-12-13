package factories

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// The trace is the engine's own log of the session.
//
// It is what /factory mine reads: the conversation of a compacted session
// has already lost the commands, the paths and the order that make a
// playbook accurate, while the trace still holds them. It is kept in memory
// and capped, and it is written to disk only when the user asks for it —
// and then redacted, because a command line can carry a credential.

// TraceEvent is one event of the trace.
type TraceEvent struct {
	At      time.Time      `json:"at"`
	Kind    string         `json:"kind"`
	Summary string         `json:"summary"`
	Data    map[string]any `json:"data,omitempty"`
}

// TraceStore is the trace of one session.
type TraceStore struct {
	max    int
	events []TraceEvent
	redact func(string) string
}

// NewTraceStore returns a trace with the given cap.
func NewTraceStore(max int, redact func(string) string) *TraceStore {
	if max <= 0 {
		max = DefaultMaxTraceEvents
	}
	if redact == nil {
		redact = func(text string) string { return text }
	}
	return &TraceStore{max: max, redact: redact}
}

// Add records an event.
func (t *TraceStore) Add(event Observed) {
	entry, ok := t.toTrace(event)
	if !ok {
		return
	}
	sanitizeTrace(&entry)
	t.events = append(t.events, entry)
	if len(t.events) > t.max {
		t.events = t.events[len(t.events)-t.max:]
	}
}

// sanitizeTrace removes the control characters from a trace line.
//
// A trace is written to a file and handed back to a model, and a command
// line can carry an escape sequence that arrived from a page or a tool. The
// line is data, and data does not repaint a terminal.
func sanitizeTrace(entry *TraceEvent) {
	entry.Summary = stripControls(entry.Summary)
	for key, value := range entry.Data {
		switch typed := value.(type) {
		case string:
			entry.Data[key] = stripControls(typed)
		case []string:
			clean := make([]string, len(typed))
			for i, item := range typed {
				clean[i] = stripControls(item)
			}
			entry.Data[key] = clean
		case []any:
			clean := make([]any, len(typed))
			for i, item := range typed {
				if text, ok := item.(string); ok {
					clean[i] = stripControls(text)
					continue
				}
				clean[i] = item
			}
			entry.Data[key] = clean
		}
	}
}

// Events returns the trace so far.
func (t *TraceStore) Events() []TraceEvent {
	out := make([]TraceEvent, len(t.events))
	copy(out, t.events)
	return out
}

// toTrace converts an observation into a trace line.
func (t *TraceStore) toTrace(event Observed) (TraceEvent, bool) {
	redact := func(text string, limit int) string {
		return t.redact(OneLine(text, limit))
	}

	switch event.Kind {
	case KindPrompt:
		return TraceEvent{
			At:      event.At,
			Kind:    event.Kind,
			Summary: redact(event.Text, 400),
			Data:    map[string]any{"origin": event.Origin},
		}, true

	case KindTool:
		paths := event.Paths
		summary := event.Tool + " " + event.Phase
		if len(paths) > 0 {
			summary += " " + strings.Join(paths, ", ")
		}
		data := map[string]any{
			"callID": event.CallID,
			"tool":   event.Tool,
			"phase":  event.Phase,
		}
		if len(paths) > 0 {
			data["paths"] = paths
		}
		return TraceEvent{At: event.At, Kind: event.Kind, Summary: summary, Data: data}, true

	case KindShell:
		command := redact(event.Command, 300)
		return TraceEvent{
			At:      event.At,
			Kind:    event.Kind,
			Summary: command,
			Data:    map[string]any{"callID": event.CallID, "cwd": redact(event.Cwd, 200), "command": command},
		}, true

	case KindResult:
		command := redact(event.Command, 300)
		return TraceEvent{
			At:      event.At,
			Kind:    event.Kind,
			Summary: redact(event.Command, 160) + " -> exit " + itoa(event.Exit),
			Data: map[string]any{
				"callID":  event.CallID,
				"command": command,
				"exit":    event.Exit,
				"output":  redact(event.Output, 600),
			},
		}, true

	case KindVCS:
		state := "clean"
		if event.Dirty {
			state = "dirty"
		}
		return TraceEvent{At: event.At, Kind: event.Kind, Summary: event.Branch + " " + state}, true

	case KindTurn:
		summary := event.TurnPhase
		if event.Action != "" {
			summary += " " + event.Action
		}
		return TraceEvent{At: event.At, Kind: event.Kind, Summary: summary}, true

	case KindFactory:
		return TraceEvent{
			At:      event.At,
			Kind:    event.Kind,
			Summary: event.FactoryID + " " + event.Action,
			Data:    map[string]any{"detail": event.Detail},
		}, true
	}

	return TraceEvent{}, false
}

// TraceAsText renders the trace for the prompt of a mining run.
func TraceAsText(events []TraceEvent) string {
	lines := make([]string, 0, len(events))
	for _, entry := range events {
		line := "[" + FormatTime(entry.At) + "] " + entry.Kind + ": " + entry.Summary
		if len(entry.Data) > 0 {
			if data, err := json.Marshal(entry.Data); err == nil {
				line += " " + string(data)
			}
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// TraceToJSONL renders the trace as one JSON object per line.
func TraceToJSONL(events []TraceEvent) string {
	if len(events) == 0 {
		return ""
	}
	var b strings.Builder
	for _, entry := range events {
		data, err := json.Marshal(entry)
		if err != nil {
			continue
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

// traceKinds are the kinds a fixture may carry.
var traceKinds = map[string]bool{
	KindPrompt: true, KindTool: true, KindShell: true, KindResult: true,
	KindVCS: true, KindTurn: true, KindFactory: true,
}

// ParseTraceJSONL reads a trace fixture.
//
// A line that does not parse is reported with its number and skipped: a
// fixture is a file in a repository, and a mistake in one line should name
// the line and not refuse the file.
func ParseTraceJSONL(text string) ([]TraceEvent, []error) {
	var events []TraceEvent
	var errs []error

	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var raw struct {
			At      string         `json:"at"`
			Kind    string         `json:"kind"`
			Summary string         `json:"summary"`
			Data    map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			errs = append(errs, fmt.Errorf("line %d: invalid JSON: %w", i+1, err))
			continue
		}
		if strings.TrimSpace(raw.At) == "" {
			errs = append(errs, fmt.Errorf("line %d: at is required", i+1))
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, raw.At)
		if err != nil {
			at, err = time.Parse(time.RFC3339, raw.At)
		}
		if err != nil {
			// A fixture may carry a plain number of milliseconds.
			if millis, convErr := parseMillis(raw.At); convErr == nil {
				at = time.UnixMilli(millis)
			} else {
				errs = append(errs, fmt.Errorf("line %d: at must be a timestamp", i+1))
				continue
			}
		}
		if !traceKinds[raw.Kind] {
			errs = append(errs, fmt.Errorf("line %d: kind must be one of prompt, tool, shell, result, vcs, turn, factory", i+1))
			continue
		}
		if raw.Summary == "" {
			errs = append(errs, fmt.Errorf("line %d: summary is required", i+1))
			continue
		}
		events = append(events, TraceEvent{At: at, Kind: raw.Kind, Summary: raw.Summary, Data: raw.Data})
	}

	return events, errs
}

// parseMillis reads a timestamp written as a number.
func parseMillis(text string) (int64, error) {
	var value int64
	_, err := fmt.Sscan(text, &value)
	return value, err
}

// eventOfTrace converts a line of a fixture back into an observation.
func eventOfTrace(entry TraceEvent) (Observed, bool) {
	event := Observed{At: entry.At, Kind: entry.Kind}
	data := entry.Data

	switch entry.Kind {
	case KindPrompt:
		event.Text = entry.Summary
		event.Origin = stringOf(data, "origin", "user")
		return event, true

	case KindTool:
		event.CallID = stringOf(data, "callID", "")
		event.Tool = stringOf(data, "tool", "tool")
		event.Phase = "before"
		event.Paths = stringsOf(data, "paths")
		return event, true

	case KindShell:
		event.CallID = stringOf(data, "callID", "")
		event.Command = stringOf(data, "command", entry.Summary)
		event.Cwd = stringOf(data, "cwd", "")
		return event, true

	case KindResult:
		event.CallID = stringOf(data, "callID", "")
		event.Command = stringOf(data, "command", "")
		event.Exit = intOf(data, "exit", 0)
		event.Output = stringOf(data, "output", "")
		return event, true

	case KindVCS:
		parts := strings.SplitN(entry.Summary, " ", 2)
		event.Branch = parts[0]
		event.Dirty = len(parts) > 1 && parts[1] == "dirty"
		return event, true

	case KindTurn:
		event.TurnPhase = "end"
		if strings.HasPrefix(entry.Summary, "start") {
			event.TurnPhase = "start"
		}
		return event, true
	}

	return Observed{}, false
}

// stringOf reads a string of a trace payload.
func stringOf(data map[string]any, key, def string) string {
	if value, ok := data[key].(string); ok && value != "" {
		return value
	}
	return def
}

// stringsOf reads a list of strings of a trace payload.
func stringsOf(data map[string]any, key string) []string {
	if value, ok := data[key].([]any); ok {
		out := make([]string, 0, len(value))
		for _, entry := range value {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	if value, ok := data[key].([]string); ok {
		return value
	}
	return nil
}

// intOf reads an integer of a trace payload.
func intOf(data map[string]any, key string, def int) int {
	if value, ok := data[key].(float64); ok {
		return int(value)
	}
	return def
}
