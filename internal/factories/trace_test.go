package factories

import (
	"strings"
	"testing"
	"time"
)

// Direct characterization of the trace store: conversion per kind,
// redaction, control sanitizing, the cap, and the fixture round-trip
// helpers (eventOfTrace) the replay tests exercise only indirectly.

func TestTraceStoreConvertsEachKind(t *testing.T) {
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	store := NewTraceStore(0, nil)
	store.Add(Observed{Kind: KindPrompt, At: at, Text: "fix the bug", Origin: "user"})
	store.Add(Observed{Kind: KindTool, At: at, Tool: "write_file", Phase: "before", CallID: "c1", Paths: []string{"a.go"}})
	store.Add(Observed{Kind: KindShell, At: at, Command: "go test", Cwd: "/repo", CallID: "c2"})
	store.Add(Observed{Kind: KindResult, At: at, Command: "go test", Exit: 1, Output: "FAIL", CallID: "c2"})
	store.Add(Observed{Kind: KindVCS, At: at, Branch: "main", Dirty: true})
	store.Add(Observed{Kind: KindTurn, At: at, TurnPhase: "end", Action: "compact"})
	store.Add(Observed{Kind: KindFactory, At: at, FactoryID: "coding", Action: "engaged", Detail: "step 1"})
	store.Add(Observed{Kind: "bogus", At: at})

	events := store.Events()
	if len(events) != 7 {
		t.Fatalf("events = %d, want 7 (unknown kind skipped)", len(events))
	}
	wantSummaries := []string{
		"fix the bug", "write_file before a.go", "go test", "go test -> exit 1",
		"main dirty", "end compact", "coding engaged",
	}
	for i, want := range wantSummaries {
		if events[i].Summary != want {
			t.Errorf("event %d summary = %q, want %q", i, events[i].Summary, want)
		}
	}
	if events[5].Data != nil {
		t.Errorf("turn event data = %v, want nil", events[5].Data)
	}
	if got := events[3].Data["exit"]; got != 1 {
		t.Errorf("result exit data = %v, want 1", got)
	}
}

func TestTraceStoreRedactsAndSanitizesAndCaps(t *testing.T) {
	redact := func(s string) string { return strings.ReplaceAll(s, "SECRET", "[x]") }
	store := NewTraceStore(2, redact)
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	store.Add(Observed{Kind: KindPrompt, At: at, Text: "one SECRET"})
	store.Add(Observed{Kind: KindPrompt, At: at, Text: "two\x1b[31mred"})
	store.Add(Observed{Kind: KindPrompt, At: at, Text: "three"})

	events := store.Events()
	if len(events) != 2 {
		t.Fatalf("capped events = %d, want 2", len(events))
	}
	if events[0].Summary != "two?[31mred" {
		t.Errorf("sanitized summary = %q, want controls replaced", events[0].Summary)
	}
	store2 := NewTraceStore(0, redact)
	store2.Add(Observed{Kind: KindPrompt, At: at, Text: "the SECRET plan"})
	if got := store2.Events()[0].Summary; got != "the [x] plan" {
		t.Errorf("redacted summary = %q, want redaction applied", got)
	}
	// Events returns a copy: mutating it must not reach the store.
	got := store2.Events()
	got[0].Summary = "mutated"
	if store2.Events()[0].Summary == "mutated" {
		t.Error("Events() shares the store's slice")
	}
}

func TestTraceAsTextAndJSONLRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	store := NewTraceStore(0, nil)
	store.Add(Observed{Kind: KindPrompt, At: at, Text: "hello", Origin: "user"})
	store.Add(Observed{Kind: KindVCS, At: at, Branch: "feat/x", Dirty: false})

	text := TraceAsText(store.Events())
	if !strings.Contains(text, "prompt: hello") || !strings.Contains(text, "vcs: feat/x clean") {
		t.Errorf("TraceAsText = %q", text)
	}
	if got := TraceAsText(nil); got != "" {
		t.Errorf("TraceAsText(nil) = %q, want empty", got)
	}

	jsonl := TraceToJSONL(store.Events())
	parsed, errs := ParseTraceJSONL(jsonl)
	if len(errs) != 0 || len(parsed) != 2 || parsed[0].Summary != "hello" || parsed[1].Kind != KindVCS {
		t.Errorf("round trip = %+v errs=%v", parsed, errs)
	}
	if got := TraceToJSONL(nil); got != "" {
		t.Errorf("TraceToJSONL(nil) = %q, want empty", got)
	}
}

func TestParseTraceJSONLLines(t *testing.T) {
	text := strings.Join([]string{
		`{"at":"2026-12-28T10:00:00Z","kind":"prompt","summary":"ok"}`,
		`not json`,
		`{"kind":"prompt","summary":"no at"}`,
		`{"at":"1735689600000","kind":"prompt","summary":"millis"}`,
		`{"at":"2026-12-28T10:00:00Z","kind":"bogus","summary":"x"}`,
		`{"at":"2026-12-28T10:00:00Z","kind":"prompt","summary":""}`,
		``,
	}, "\n")
	events, errs := ParseTraceJSONL(text)
	if len(events) != 2 {
		t.Fatalf("events = %+v, want the ok and millis lines", events)
	}
	if events[1].Summary != "millis" || events[1].At.UnixMilli() != 1735689600000 {
		t.Errorf("millis event = %+v", events[1])
	}
	if len(errs) != 4 {
		t.Fatalf("errs = %v, want 4 (bad json, no at, bad kind, no summary)", errs)
	}
	for i, want := range []string{"line 2:", "line 3:", "line 5:", "line 6:"} {
		if !strings.HasPrefix(errs[i].Error(), want) {
			t.Errorf("err %d = %q, want prefix %q", i, errs[i], want)
		}
	}
}

func TestEventOfTrace(t *testing.T) {
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		entry TraceEvent
		check func(t *testing.T, ev Observed)
	}{
		{"prompt defaults origin user", TraceEvent{At: at, Kind: KindPrompt, Summary: "hi"},
			func(t *testing.T, ev Observed) {
				if ev.Text != "hi" || ev.Origin != "user" {
					t.Errorf("ev = %+v", ev)
				}
			}},
		{"tool", TraceEvent{At: at, Kind: KindTool, Data: map[string]any{"callID": "c1", "tool": "ls", "paths": []any{"a", "b"}}},
			func(t *testing.T, ev Observed) {
				if ev.CallID != "c1" || ev.Tool != "ls" || ev.Phase != "before" || len(ev.Paths) != 2 {
					t.Errorf("ev = %+v", ev)
				}
			}},
		{"result exit", TraceEvent{At: at, Kind: KindResult, Data: map[string]any{"command": "go test", "exit": float64(3), "output": "FAIL"}},
			func(t *testing.T, ev Observed) {
				if ev.Exit != 3 || ev.Output != "FAIL" {
					t.Errorf("ev = %+v", ev)
				}
			}},
		{"vcs dirty", TraceEvent{At: at, Kind: KindVCS, Summary: "main dirty"},
			func(t *testing.T, ev Observed) {
				if ev.Branch != "main" || !ev.Dirty {
					t.Errorf("ev = %+v", ev)
				}
			}},
		{"vcs clean", TraceEvent{At: at, Kind: KindVCS, Summary: "feat clean"},
			func(t *testing.T, ev Observed) {
				if ev.Branch != "feat" || ev.Dirty {
					t.Errorf("ev = %+v", ev)
				}
			}},
		{"turn start", TraceEvent{At: at, Kind: KindTurn, Summary: "start x"},
			func(t *testing.T, ev Observed) {
				if ev.TurnPhase != "start" {
					t.Errorf("ev = %+v", ev)
				}
			}},
		{"turn end default", TraceEvent{At: at, Kind: KindTurn, Summary: "end"},
			func(t *testing.T, ev Observed) {
				if ev.TurnPhase != "end" {
					t.Errorf("ev = %+v", ev)
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := eventOfTrace(tc.entry)
			if !ok {
				t.Fatal("eventOfTrace not ok")
			}
			tc.check(t, ev)
		})
	}
	if _, ok := eventOfTrace(TraceEvent{Kind: KindFactory}); ok {
		t.Error("factory kind converts, want false (no observation shape)")
	}
	if _, ok := eventOfTrace(TraceEvent{Kind: "bogus"}); ok {
		t.Error("bogus kind converts, want false")
	}
}

func TestTracePayloadHelpers(t *testing.T) {
	data := map[string]any{
		"s": "v", "empty": "", "n": float64(7),
		"list": []any{"a", 1, "b"}, "strs": []string{"x"},
	}
	if stringOf(data, "s", "d") != "v" || stringOf(data, "empty", "d") != "d" || stringOf(data, "missing", "d") != "d" {
		t.Error("stringOf defaults wrong")
	}
	if got := stringsOf(data, "list"); len(got) != 2 || got[1] != "b" {
		t.Errorf("stringsOf(mixed) = %v, want [a b]", got)
	}
	if got := stringsOf(data, "strs"); len(got) != 1 || got[0] != "x" {
		t.Errorf("stringsOf([]string) = %v", got)
	}
	if stringsOf(data, "missing") != nil {
		t.Error("stringsOf(missing) != nil")
	}
	if intOf(data, "n", 0) != 7 || intOf(data, "missing", 9) != 9 {
		t.Error("intOf wrong")
	}
}
