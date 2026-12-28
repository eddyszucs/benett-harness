package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// parseEvents decodes an NDJSON stream into one map per line.
func parseEvents(t *testing.T, data string) []map[string]any {
	t.Helper()

	data = strings.TrimSuffix(data, "\n")
	if data == "" {
		return nil
	}
	var events []map[string]any
	for i, line := range strings.Split(data, "\n") {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("line %d is not JSON (%q): %v", i+1, line, err)
		}
		events = append(events, event)
	}
	return events
}

// eventTypes returns the type of each event.
func eventTypes(events []map[string]any) []string {
	out := make([]string, len(events))
	for i, event := range events {
		out[i], _ = event["type"].(string)
	}
	return out
}

// assertVersionOne checks that every event carries v == 1.
func assertVersionOne(t *testing.T, events []map[string]any) {
	t.Helper()
	for i, event := range events {
		if got := event["v"]; got != float64(jsonEventVersion) {
			t.Errorf("event %d (%v) has v = %v, want %d", i, event["type"], got, jsonEventVersion)
		}
	}
}

// TestJSONSinkWritesTheEventSequence checks the order and pairing of the
// events of a run with two steps and a tool call between them.
func TestJSONSinkWritesTheEventSequence(t *testing.T) {
	var out bytes.Buffer
	sink := newJSONSink(&out, "20260101-120000-abc", false)

	sink.Session()
	sink.TextDelta("hel")
	sink.ToolCallStarted("call-1", "write_file")
	sink.ToolCallDelta("call-1", `{"path":"a.txt"`)
	sink.ToolCallCompleted("call-1", "write_file", map[string]any{
		"path": "a.txt",
		"options": map[string]any{
			"overwrite": true,
			"count":     float64(2),
		},
	})
	sink.TokenUsage(provider.Usage{
		InputTokens:         5,
		OutputTokens:        3,
		CacheReadTokens:     10,
		CacheCreationTokens: 2,
	})
	sink.ToolResult("call-1", "write_file", "wrote 3 bytes", false)
	sink.TextDelta("lo")
	sink.TokenUsage(provider.Usage{Unmeasured: true})
	sink.RunFinished()

	events := parseEvents(t, out.String())
	assertVersionOne(t, events)

	wantTypes := []string{
		"session",
		"step_start", "text", "tool_started", "tool_completed", "step_finish",
		"tool_result",
		"step_start", "text", "step_finish",
		"run_finished",
	}
	gotTypes := eventTypes(events)
	if len(gotTypes) != len(wantTypes) {
		t.Fatalf("the event types = %v, want %v", gotTypes, wantTypes)
	}
	for i, want := range wantTypes {
		if gotTypes[i] != want {
			t.Errorf("event %d = %q, want %q", i, gotTypes[i], want)
		}
	}

	if got := events[0]["id"]; got != "20260101-120000-abc" {
		t.Errorf("the session id = %v, want the session id", got)
	}
	if got := events[10]["id"]; got != "20260101-120000-abc" {
		t.Errorf("the run_finished id = %v, want the session id", got)
	}
	if got := events[2]["text"]; got != "hel" {
		t.Errorf("the first text = %v, want hel", got)
	}
	if got := events[8]["text"]; got != "lo" {
		t.Errorf("the second text = %v, want lo", got)
	}
	if got := events[3]["id"]; got != "call-1" {
		t.Errorf("the tool_started id = %v, want call-1", got)
	}
	if got := events[3]["name"]; got != "write_file" {
		t.Errorf("the tool_started name = %v, want write_file", got)
	}

	completed := events[4]
	if got := completed["id"]; got != "call-1" {
		t.Errorf("the tool_completed id = %v, want call-1", got)
	}
	args, ok := completed["args"].(map[string]any)
	if !ok {
		t.Fatalf("the tool_completed args = %v, want an object", completed["args"])
	}
	if args["path"] != "a.txt" {
		t.Errorf("the path argument = %v, want a.txt", args["path"])
	}
	options, ok := args["options"].(map[string]any)
	if !ok {
		t.Fatalf("the nested options = %v, want an object", args["options"])
	}
	if options["overwrite"] != true || options["count"] != float64(2) {
		t.Errorf("the nested options = %v, want overwrite true and count 2", options)
	}

	result := events[6]
	if result["id"] != "call-1" || result["name"] != "write_file" ||
		result["output"] != "wrote 3 bytes" || result["error"] != false {
		t.Errorf("the tool_result = %v, want the output of the tool", result)
	}

	if got := events[9]["usage"].(map[string]any)["unmeasured"]; got != true {
		t.Errorf("the second step is unmeasured = %v, want true", got)
	}
}

// TestJSONSinkQuietSuppressesOnlyToolResults checks the meaning of quiet in
// JSON mode: only tool_result events are left out.
func TestJSONSinkQuietSuppressesOnlyToolResults(t *testing.T) {
	script := func(s *jsonSink) {
		s.Session()
		s.TextDelta("answer")
		s.ToolCallStarted("call-1", "shell")
		s.ToolCallCompleted("call-1", "shell", map[string]any{"command": "true"})
		s.ToolResult("call-1", "shell", "ok", false)
		s.ToolResult("call-1", "shell", "permission denied", true)
		s.TokenUsage(provider.Usage{InputTokens: 1})
		s.Notice("a remark")
		s.SubagentStarted("reviewer")
		s.SubagentActivity("reviewer", "read a file")
		s.SubagentFinished("reviewer", provider.Usage{OutputTokens: 4})
		s.SubagentFailed("reviewer", fmt.Errorf("it died"))
		s.RunFinished()
	}

	tests := []struct {
		name  string
		quiet bool
		want  []string
	}{
		{
			name:  "the full stream",
			quiet: false,
			want: []string{
				"session", "step_start", "text", "tool_started", "tool_completed",
				"tool_result", "tool_result", "step_finish", "notice",
				"subagent_started", "subagent_activity", "subagent_finished",
				"subagent_failed", "run_finished",
			},
		},
		{
			name:  "quiet drops only the tool results",
			quiet: true,
			want: []string{
				"session", "step_start", "text", "tool_started", "tool_completed",
				"step_finish", "notice",
				"subagent_started", "subagent_activity", "subagent_finished",
				"subagent_failed", "run_finished",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := newJSONSink(&out, "sess-1", tt.quiet)
			script(sink)

			events := parseEvents(t, out.String())
			assertVersionOne(t, events)

			got := eventTypes(events)
			if len(got) != len(tt.want) {
				t.Fatalf("the event types = %v, want %v", got, tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("event %d = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

// TestJSONSinkUsageFields checks the usage object of step_finish.
//
// Every number is the raw count of the provider Usage, and the whole input
// is the sum of input_tokens, cache_read_tokens and cache_creation_tokens.
func TestJSONSinkUsageFields(t *testing.T) {
	tests := []struct {
		name  string
		usage provider.Usage
		want  map[string]any
	}{
		{
			name: "measured with cache",
			usage: provider.Usage{
				InputTokens:         5,
				OutputTokens:        7,
				CacheReadTokens:     10,
				CacheCreationTokens: 3,
			},
			want: map[string]any{
				"input_tokens":          float64(5),
				"output_tokens":         float64(7),
				"cache_read_tokens":     float64(10),
				"cache_creation_tokens": float64(3),
				"unmeasured":            false,
			},
		},
		{
			name:  "unmeasured",
			usage: provider.Usage{Unmeasured: true},
			want: map[string]any{
				"input_tokens":          float64(0),
				"output_tokens":         float64(0),
				"cache_read_tokens":     float64(0),
				"cache_creation_tokens": float64(0),
				"unmeasured":            true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := newJSONSink(&out, "sess-1", false)
			sink.TokenUsage(tt.usage)

			events := parseEvents(t, out.String())
			assertVersionOne(t, events)
			if len(events) != 2 {
				t.Fatalf("the events = %v, want step_start and step_finish", eventTypes(events))
			}
			if events[0]["type"] != "step_start" || events[1]["type"] != "step_finish" {
				t.Fatalf("the events = %v, want step_start and step_finish", eventTypes(events))
			}

			usage, ok := events[1]["usage"].(map[string]any)
			if !ok {
				t.Fatalf("the usage = %v, want an object", events[1]["usage"])
			}
			if len(usage) != len(tt.want) {
				t.Errorf("the usage fields = %v, want %v", usage, tt.want)
			}
			for key, want := range tt.want {
				if got := usage[key]; got != want {
					t.Errorf("usage.%s = %v, want %v", key, got, want)
				}
			}

			// The subagent usage is the same shape.
			out.Reset()
			sink.SubagentFinished("reviewer", tt.usage)
			events = parseEvents(t, out.String())
			subUsage, ok := events[0]["usage"].(map[string]any)
			if !ok {
				t.Fatalf("the subagent usage = %v, want an object", events[0]["usage"])
			}
			for key, want := range tt.want {
				if got := subUsage[key]; got != want {
					t.Errorf("subagent usage.%s = %v, want %v", key, got, want)
				}
			}
		})
	}
}

// TestJSONSinkStepFinishCostUSD checks the additive top-level cost_usd of
// step_finish: priced is a number, unpriced or unmeasured is null, and the
// usage object keeps its five keys with no cost inside.
func TestJSONSinkStepFinishCostUSD(t *testing.T) {
	tests := []struct {
		name     string
		costFn   func(provider.Usage) (float64, bool)
		usage    provider.Usage
		wantCost any
	}{
		{
			name:     "a priced step carries the number",
			costFn:   func(provider.Usage) (float64, bool) { return 0.0042, true },
			usage:    provider.Usage{InputTokens: 10, OutputTokens: 2},
			wantCost: 0.0042,
		},
		{
			name:     "an unpriced step carries null",
			costFn:   func(provider.Usage) (float64, bool) { return 0, false },
			usage:    provider.Usage{InputTokens: 10, OutputTokens: 2},
			wantCost: nil,
		},
		{
			name:     "an unmeasured step carries null",
			costFn:   func(provider.Usage) (float64, bool) { return 0, false },
			usage:    provider.Usage{Unmeasured: true},
			wantCost: nil,
		},
		{
			name:     "a sink without a cost function carries null",
			costFn:   nil,
			usage:    provider.Usage{InputTokens: 10, OutputTokens: 2},
			wantCost: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := newJSONSink(&out, "sess-1", false)
			sink.costFn = tt.costFn
			sink.TokenUsage(tt.usage)
			sink.RunFinished()

			events := parseEvents(t, out.String())
			assertVersionOne(t, events)
			var finish map[string]any
			for _, event := range events {
				if event["type"] == "step_finish" {
					finish = event
				}
			}
			if finish == nil {
				t.Fatalf("the events = %v, want a step_finish", eventTypes(events))
			}
			gotCost, has := finish["cost_usd"]
			if !has {
				t.Fatalf("the step_finish has no cost_usd: %v", finish)
			}
			if gotCost != tt.wantCost {
				t.Errorf("step_finish.cost_usd = %v, want %v", gotCost, tt.wantCost)
			}
			usage, ok := finish["usage"].(map[string]any)
			if !ok {
				t.Fatalf("the usage = %T, want an object", finish["usage"])
			}
			if len(usage) != 5 {
				t.Errorf("the usage fields = %v, want exactly the five v1 keys", usage)
			}
			if _, ok := usage["cost_usd"]; ok {
				t.Errorf("cost_usd leaked into the usage object: %v", usage)
			}

			// subagent_finished keeps its shape with no cost_usd.
			out.Reset()
			sink.SubagentFinished("reviewer", tt.usage)
			subEvents := parseEvents(t, out.String())
			if _, ok := subEvents[0]["cost_usd"]; ok {
				t.Errorf("subagent_finished carries cost_usd: %v", subEvents[0])
			}
		})
	}
}

// TestRunPrintJSONEmitsStepCostUSD checks that the headless run prices the
// step_finish event from the session configuration and its current model.
func TestRunPrintJSONEmitsStepCostUSD(t *testing.T) {
	prov := &stubProvider{response: &provider.Response{
		Model:   "stub-model",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer"}},
		Usage: provider.Usage{
			InputTokens:         100,
			OutputTokens:        10,
			CacheReadTokens:     900,
			CacheCreationTokens: 50,
		},
	}}
	sess := stubSession(t, prov, "20260101-120000-abc")
	cfg := config.Default()
	cfg.Providers["stub"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models: map[string]config.ModelConfig{
			"model": {
				PriceInputPerMTok:      3,
				PriceOutputPerMTok:     15,
				PriceCacheReadPerMTok:  0.3,
				PriceCacheWritePerMTok: 3.75,
			},
		},
	}
	sess.Config = cfg

	var out, errOut bytes.Buffer
	if err := runPrintJSON(context.Background(), &out, &errOut, sess, "the task", "", false); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	events := parseEvents(t, out.String())
	assertVersionOne(t, events)
	var finish map[string]any
	for _, event := range events {
		if event["type"] == "step_finish" {
			finish = event
		}
	}
	if finish == nil {
		t.Fatalf("the events = %v, want a step_finish", eventTypes(events))
	}
	cost, ok := finish["cost_usd"].(float64)
	if !ok {
		t.Fatalf("step_finish.cost_usd = %v, want a number", finish["cost_usd"])
	}
	want := (100*3 + 900*0.3 + 50*3.75 + 10*15) / 1_000_000.0
	if math.Abs(cost-want) > 1e-12 {
		t.Errorf("cost_usd = %v, want %v", cost, want)
	}
	usage, ok := finish["usage"].(map[string]any)
	if !ok || len(usage) != 5 {
		t.Fatalf("usage = %v, want the five v1 keys", finish["usage"])
	}
	if _, ok := usage["cost_usd"]; ok {
		t.Errorf("cost_usd leaked into the usage object: %v", usage)
	}
}

// TestRunPrintJSONPricesASkillOverrideWithTheOverrideModel checks that the
// step_finish cost_usd of a turn served by a skill model override is priced
// with that override model (and not with the session's configured model).
func TestRunPrintJSONPricesASkillOverrideWithTheOverrideModel(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "review")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: review\ndescription: review with the other model\nmodel: child\n---\n\nLook closely.\n"
	if err := os.WriteFile(filepath.Join(skillDir, skills.FileName), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err := skills.Load(dir, filepath.Join(dir, "no-user-skills"))
	if err != nil {
		t.Fatalf("skills.Load: %v", err)
	}

	prov := &stubProvider{response: &provider.Response{
		Model:   "child",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer"}},
		Usage:   provider.Usage{InputTokens: 100, OutputTokens: 10},
	}}
	loop := agent.New(agent.Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   permission.NewPolicy(permission.PolicyOptions{Tables: rosterTables, Mode: permission.ModeBypass, WorkDir: dir}),
		Skills:       registry,
		Model:        "parent",
		ProviderName: "stub",
	})
	sess := &Session{Loop: loop, SessionID: "20260101-120000-abc"}
	cfg := config.Default()
	cfg.Providers["stub"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models: map[string]config.ModelConfig{
			"parent": {PriceInputPerMTok: 1, PriceOutputPerMTok: 1},
			"child":  {PriceInputPerMTok: 10, PriceOutputPerMTok: 20},
		},
	}
	sess.Config = cfg

	var out, errOut bytes.Buffer
	if err := runPrintJSON(context.Background(), &out, &errOut, sess, "/review", "", false); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	events := parseEvents(t, out.String())
	var finish map[string]any
	for _, event := range events {
		if event["type"] == "step_finish" {
			finish = event
		}
	}
	if finish == nil {
		t.Fatalf("the events = %v, want a step_finish", eventTypes(events))
	}
	cost, ok := finish["cost_usd"].(float64)
	if !ok {
		t.Fatalf("step_finish.cost_usd = %v, want a number", finish["cost_usd"])
	}
	// The override model child is 10/20 per Mtok; the configured parent
	// model is 1/1, so a wrong model would be off by a factor of ten.
	want := (100*10 + 10*20) / 1_000_000.0
	if math.Abs(cost-want) > 1e-12 {
		t.Errorf("cost_usd = %v, want %v billed with the override model", cost, want)
	}
}

// TestJSONSinkNoticeAndSubagentEvents checks the mapping of the session
// remarks and the life of a subagent.
func TestJSONSinkNoticeAndSubagentEvents(t *testing.T) {
	tests := []struct {
		name     string
		write    func(*jsonSink)
		wantType string
		want     map[string]any
	}{
		{
			name:     "notice",
			write:    func(s *jsonSink) { s.Notice("the server did not come up") },
			wantType: "notice",
			want:     map[string]any{"text": "the server did not come up"},
		},
		{
			name:     "tool result failure",
			write:    func(s *jsonSink) { s.ToolResult("call-1", "shell", "permission denied", true) },
			wantType: "tool_result",
			want: map[string]any{
				"id": "call-1", "name": "shell", "output": "permission denied", "error": true,
			},
		},
		{
			name:     "subagent started",
			write:    func(s *jsonSink) { s.SubagentStarted("reviewer") },
			wantType: "subagent_started",
			want:     map[string]any{"name": "reviewer"},
		},
		{
			name:     "subagent activity",
			write:    func(s *jsonSink) { s.SubagentActivity("reviewer", "read a file") },
			wantType: "subagent_activity",
			want:     map[string]any{"name": "reviewer", "activity": "read a file"},
		},
		{
			name:     "subagent failed",
			write:    func(s *jsonSink) { s.SubagentFailed("reviewer", fmt.Errorf("it died")) },
			wantType: "subagent_failed",
			want:     map[string]any{"name": "reviewer", "error": "it died"},
		},
		{
			name:     "run failure",
			write:    func(s *jsonSink) { s.Failure(fmt.Errorf("the model is down")) },
			wantType: "error",
			want:     map[string]any{"error": "the model is down"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := newJSONSink(&out, "sess-1", false)
			tt.write(sink)

			events := parseEvents(t, out.String())
			assertVersionOne(t, events)
			if len(events) != 1 {
				t.Fatalf("the events = %v, want one", eventTypes(events))
			}
			if got := events[0]["type"]; got != tt.wantType {
				t.Fatalf("the event type = %v, want %s", got, tt.wantType)
			}
			for key, want := range tt.want {
				if got := events[0][key]; got != want {
					t.Errorf("%s = %v, want %v", key, got, want)
				}
			}
		})
	}
}

// TestJSONSinkToolArgs checks how the arguments of a completed call are
// emitted.
func TestJSONSinkToolArgs(t *testing.T) {
	tests := []struct {
		name         string
		args         map[string]any
		wantArgsErr  bool
		wantEmptyObj bool
	}{
		{
			name: "a nested object round-trips",
			args: map[string]any{"path": "a.txt", "options": map[string]any{"recursive": true}},
		},
		{
			name:         "nil arguments are an empty object",
			args:         nil,
			wantEmptyObj: true,
		},
		{
			name:        "arguments that cannot be marshaled report args_error",
			args:        map[string]any{"value": math.NaN()},
			wantArgsErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := newJSONSink(&out, "sess-1", false)
			sink.ToolCallCompleted("call-1", "write_file", tt.args)

			events := parseEvents(t, out.String())
			assertVersionOne(t, events)
			if len(events) != 1 || events[0]["type"] != "tool_completed" {
				t.Fatalf("the events = %v, want one tool_completed", eventTypes(events))
			}
			event := events[0]

			if tt.wantArgsErr {
				if _, ok := event["args"]; ok {
					t.Errorf("the event carries args = %v, want none", event["args"])
				}
				if msg, ok := event["args_error"].(string); !ok || msg == "" {
					t.Errorf("the event args_error = %v, want a non-empty string", event["args_error"])
				}
				return
			}

			if _, ok := event["args_error"]; ok {
				t.Errorf("the event carries args_error = %v, want none", event["args_error"])
			}
			args, ok := event["args"].(map[string]any)
			if !ok {
				t.Fatalf("the args = %v, want an object", event["args"])
			}
			if tt.wantEmptyObj {
				if len(args) != 0 {
					t.Errorf("the args = %v, want an empty object", args)
				}
				return
			}
			if args["path"] != "a.txt" {
				t.Errorf("the path = %v, want a.txt", args["path"])
			}
			options, ok := args["options"].(map[string]any)
			if !ok || options["recursive"] != true {
				t.Errorf("the nested options = %v, want recursive true", args["options"])
			}
		})
	}
}

// TestJSONSinkRedactsToolArguments checks that the arguments of a completed
// call are redacted before they reach the stream, without changing the map
// the model handed over.
func TestJSONSinkRedactsToolArguments(t *testing.T) {
	// Assembled at run time so no secret-shaped literal stands in the
	// tree (the repository rule for fixtures; the scanner refuses them).
	secret := "sk-ant-" + "api03-" + strings.Repeat("abcdefghij", 3)
	apiKey := "api_" + "key=" + strings.Repeat("abcdefghij", 2)
	arguments := map[string]any{
		"command":  "curl -H 'x-key: " + secret + "' https://example.invalid",
		"env":      map[string]any{"note": apiKey, "plain": "keep me"},
		"lines":    []any{secret, "plain line"},
		"argv":     []string{"--token=" + secret, "benign"},
		"benign":   "write a.txt",
		"count":    float64(2),
		"flag":     true,
		"nullable": nil,
	}

	var out bytes.Buffer
	sink := newJSONSink(&out, "sess-1", false)
	sink.ToolCallCompleted("call-1", "shell", arguments)

	events := parseEvents(t, out.String())
	if len(events) != 1 {
		t.Fatalf("the events = %v, want one tool_completed", eventTypes(events))
	}
	args, ok := events[0]["args"].(map[string]any)
	if !ok {
		t.Fatalf("the args = %v, want an object", events[0]["args"])
	}
	text, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal the emitted args: %v", err)
	}
	if strings.Contains(string(text), secret) || strings.Contains(string(text), strings.Repeat("abcdefghij", 2)) {
		t.Errorf("the event leaked a secret: %s", text)
	}
	if !strings.Contains(string(text), session.Redacted) {
		t.Errorf("the event = %s, want the redaction marker", text)
	}
	if args["benign"] != "write a.txt" || args["count"] != float64(2) || args["flag"] != true {
		t.Errorf("the benign arguments changed: %v", args)
	}
	env, _ := args["env"].(map[string]any)
	if env["plain"] != "keep me" {
		t.Errorf("the benign nested argument changed: %v", env)
	}
	lines, _ := args["lines"].([]any)
	if len(lines) != 2 || lines[1] != "plain line" {
		t.Errorf("the array arguments = %v, want the benign item intact", lines)
	}
	argv, _ := args["argv"].([]any)
	if len(argv) != 2 || argv[1] != "benign" {
		t.Errorf("the string slice arguments = %v, want the benign item intact", argv)
	}

	// The caller's map still holds the real values.
	if got, _ := arguments["command"].(string); !strings.Contains(got, secret) {
		t.Errorf("the live arguments were modified: %q", got)
	}
}

// TestRunPrintJSONWritesTheStream checks the headless run in JSON mode from
// runPrintJSON: the stream on stdout and the session id on stderr.
func TestRunPrintJSONWritesTheStream(t *testing.T) {
	prov := &stubProvider{response: &provider.Response{
		Model:   "stub-model",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer"}},
	}}

	var out, errOut bytes.Buffer
	sess := stubSession(t, prov, "20260101-120000-abc")

	if err := runPrintJSON(context.Background(), &out, &errOut, sess, "the task", "", false); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	events := parseEvents(t, out.String())
	assertVersionOne(t, events)
	want := []string{"session", "step_start", "text", "step_finish", "run_finished"}
	got := eventTypes(events)
	if len(got) != len(want) {
		t.Fatalf("the event types = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %q, want %q", i, got[i], want[i])
		}
	}
	if got := events[2]["text"]; got != "the answer" {
		t.Errorf("the text = %v, want the answer", got)
	}
	if got := errOut.String(); got != "session 20260101-120000-abc\n" {
		t.Errorf("the log = %q, want the identifier of the session", got)
	}
}

// TestRunPrintJSONEmitsTheFinalAnswerOfAProviderThatStreamsNothing checks
// the fallback of a provider that returned its text without a stream event,
// which is also the path of a command of the session.
func TestRunPrintJSONEmitsTheFinalAnswerOfAProviderThatStreamsNothing(t *testing.T) {
	prov := &streamingProvider{stubProvider{response: &provider.Response{
		Model:   "stub-model",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer"}},
	}}}

	var out, errOut bytes.Buffer
	sess := stubSession(t, prov, "20260101-120000-abc")

	if err := runPrintJSON(context.Background(), &out, &errOut, sess, "the task", "", false); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	events := parseEvents(t, out.String())
	assertVersionOne(t, events)
	want := []string{"session", "step_start", "text", "run_finished"}
	got := eventTypes(events)
	if len(got) != len(want) {
		t.Fatalf("the event types = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %q, want %q", i, got[i], want[i])
		}
	}
	if got := events[2]["text"]; got != "the answer" {
		t.Errorf("the text = %v, want the answer", got)
	}
}

// TestRunPrintJSONEndsAFailedRunWithAnError checks that a failed run ends
// its stream with one error event and no run_finished.
func TestRunPrintJSONEndsAFailedRunWithAnError(t *testing.T) {
	prov := &stubProvider{err: fmt.Errorf("the model is down")}

	var out, errOut bytes.Buffer
	sess := stubSession(t, prov, "20260101-120000-abc")

	err := runPrintJSON(context.Background(), &out, &errOut, sess, "the task", "", false)
	if err == nil {
		t.Fatal("the run returned no error")
	}
	if !strings.Contains(err.Error(), "the model is down") {
		t.Errorf("the error %q does not carry the failure of the model", err)
	}

	events := parseEvents(t, out.String())
	assertVersionOne(t, events)
	want := []string{"session", "error"}
	got := eventTypes(events)
	if len(got) != len(want) {
		t.Fatalf("the event types = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %q, want %q", i, got[i], want[i])
		}
	}
	if msg, _ := events[1]["error"].(string); !strings.Contains(msg, "the model is down") {
		t.Errorf("the error event = %v, want it to carry the failure of the model", events[1]["error"])
	}
	if !strings.Contains(errOut.String(), "session 20260101-120000-abc") {
		t.Errorf("the log does not name the session: %q", errOut.String())
	}
}

// TestRunRefusesAnInvalidFormat checks the defense of the API surface: an
// unknown format and JSON without a print task are both refused before the
// session is built.
func TestRunRefusesAnInvalidFormat(t *testing.T) {
	tests := []struct {
		name    string
		opts    Options
		wantErr string
	}{
		{
			name:    "an unknown format",
			opts:    Options{Format: "yaml", Print: "the task"},
			wantErr: "unknown --format",
		},
		{
			name:    "json without a print task",
			opts:    Options{Format: "json"},
			wantErr: "--format json requires --print",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := Run(&out, &errOut, tt.opts)
			if err == nil {
				t.Fatal("the run returned no error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("the error = %q, want it to contain %q", err, tt.wantErr)
			}
			if out.Len() != 0 || errOut.Len() != 0 {
				t.Errorf("the run wrote output (%q, %q) although it refused the format", out.String(), errOut.String())
			}
		})
	}
}

// TestRunWritesTheJSONStreamToStdout checks the JSON mode from the top: the
// configuration, the provider, the session and the event stream.
func TestRunWritesTheJSONStreamToStdout(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"message_start","message":{"model":"stub-model","usage":{"input_tokens":11}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the answer"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer server.Close()

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"MINIMAX_API_KEY"}}}`,
		server.URL))
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	var out, errOut bytes.Buffer
	if err := Run(&out, &errOut, Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		TrustedProject: true,
		Print:          "the task",
		Format:         "json",
	}); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	events := parseEvents(t, out.String())
	assertVersionOne(t, events)
	if len(events) < 4 {
		t.Fatalf("the events = %v, want a full stream", eventTypes(events))
	}
	if events[0]["type"] != "session" || events[len(events)-1]["type"] != "run_finished" {
		t.Errorf("the stream starts with %v and ends with %v, want session and run_finished",
			events[0]["type"], events[len(events)-1]["type"])
	}

	var text strings.Builder
	for _, event := range events {
		if event["type"] == "text" {
			text.WriteString(event["text"].(string))
		}
	}
	if text.String() != "the answer" {
		t.Errorf("the text events spell %q, want %q", text.String(), "the answer")
	}
	if !strings.HasPrefix(errOut.String(), "session ") {
		t.Errorf("the log does not name the session: %q", errOut.String())
	}
}
