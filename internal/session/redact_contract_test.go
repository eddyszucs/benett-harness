package session

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestTheTranscriptRedactsEveryPlaceACredentialCanReach checks that the
// redaction covers the three places a credential can reach a transcript:
// the text of a message, the arguments of a tool and the output of a tool.
//
// A secret that reaches the transcript through the output of a tool is as
// much a secret as one that reaches it through an argument, and the
// transcript is read by anyone who can read the file.
func TestTheTranscriptRedactsEveryPlaceACredentialCanReach(t *testing.T) {
	secret := fakeCredential("sk-ant-api03-", 32)

	tests := []struct {
		name  string
		event Event
		check func(t *testing.T, transcript *Transcript)
	}{
		{
			name: "the text of a message",
			event: Event{
				Type:    EventUserMessage,
				Message: &MessageInfo{Blocks: []string{"my key is " + secret}},
			},
			check: func(t *testing.T, transcript *Transcript) {
				got := transcript.Events[1].Message.Blocks[0]
				want := "my key is " + Redacted
				if got != want {
					t.Errorf("the block = %q, want %q", got, want)
				}
			},
		},
		{
			name: "the arguments of a tool",
			event: Event{
				Type: EventToolCall,
				Tool: &ToolInfo{
					ID:   "call-1",
					Name: "shell",
					Input: map[string]any{
						"command": "export KEY=" + secret,
						"nested": map[string]any{
							"token": secret,
							"list":  []any{secret},
						},
					},
				},
			},
			check: func(t *testing.T, transcript *Transcript) {
				input := transcript.Events[1].Tool.Input

				command, ok := input["command"].(string)
				if !ok {
					t.Fatalf("the command = %v, want a string", input["command"])
				}
				if want := "export KEY=" + Redacted; command != want {
					t.Errorf("the command = %q, want %q", command, want)
				}

				nested, ok := input["nested"].(map[string]any)
				if !ok {
					t.Fatalf("the nested arguments = %v, want an object", input["nested"])
				}
				if token, ok := nested["token"].(string); !ok || strings.Contains(token, secret) {
					t.Errorf("the nested token = %v, want the credential to be gone", nested["token"])
				}

				list, ok := nested["list"].([]any)
				if !ok || len(list) == 0 {
					t.Fatalf("the nested list = %v, want a list", nested["list"])
				}
				if item, ok := list[0].(string); !ok || strings.Contains(item, secret) {
					t.Errorf("the item of the list = %v, want the credential to be gone", list[0])
				}
			},
		},
		{
			name: "the output of a tool",
			event: Event{
				Type: EventToolResult,
				Tool: &ToolInfo{
					ID:     "call-1",
					Name:   "shell",
					Output: "the key is " + secret,
				},
			},
			check: func(t *testing.T, transcript *Transcript) {
				got := transcript.Events[1].Tool.Output
				want := "the key is " + Redacted
				if got != want {
					t.Errorf("the output = %q, want %q", got, want)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := testStore(t)
			writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{tt.event})
			if err := writer.Close("completed"); err != nil {
				t.Fatalf("Close: %v", err)
			}

			transcript, err := store.Open("20261122-153000-a3f1")
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			if len(transcript.Events) < 2 {
				t.Fatalf("the transcript holds %d events, want the session_start and the event", len(transcript.Events))
			}

			tt.check(t, transcript)
		})
	}
}

// TestRecordKeepsTheEventOfTheCallerIntact checks that the redaction
// touches the transcript and not the event of the caller.
//
// The transcript is the thing that may be shared, so it holds the redacted
// text. The live conversation shows what the tool said: the user is
// looking at his own session, and a marker in the middle of a line of
// output is a lie about what happened.
func TestRecordKeepsTheEventOfTheCallerIntact(t *testing.T) {
	secret := fakeUpperCredential("AKIA", 16)

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)

	event := Event{
		Type:    EventUserMessage,
		Message: &MessageInfo{Blocks: []string{"my key is " + secret}},
	}
	if err := writer.Record(event); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := event.Message.Blocks[0]
	want := "my key is " + secret
	if got != want {
		t.Errorf("the block of the caller = %q, want %q: the live conversation shows the real text", got, want)
	}

	// The transcript holds the redacted text.
	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, ev := range transcript.Events {
		if ev.Message == nil {
			continue
		}
		for _, block := range ev.Message.Blocks {
			if strings.Contains(block, secret) {
				t.Fatalf("the transcript holds the credential: %q", block)
			}
		}
	}
}

// TestRedactKeepsTheNumbersAndTheBooleans checks that a value that is not a
// string survives the redaction.
//
// The arguments of a tool are not only strings, and a number that became
// the string "42" would change the call the model made.
func TestRedactKeepsTheNumbersAndTheBooleans(t *testing.T) {
	input := map[string]any{
		"count":   42,
		"ratio":   1.5,
		"enabled": true,
		"nothing": nil,
	}

	got, ok := redactValue(input).(map[string]any)
	if !ok {
		t.Fatal("redactValue did not return a map")
	}

	if got["count"] != 42 {
		t.Errorf("the count = %v (%T), want 42", got["count"], got["count"])
	}
	if got["ratio"] != 1.5 {
		t.Errorf("the ratio = %v (%T), want 1.5", got["ratio"], got["ratio"])
	}
	if got["enabled"] != true {
		t.Errorf("the flag = %v (%T), want true", got["enabled"], got["enabled"])
	}
	if got["nothing"] != nil {
		t.Errorf("the empty value = %v, want nil", got["nothing"])
	}
}

// TestRedactValueWalksAListOfStrings checks that a list of strings is
// redacted.
//
// The arguments of a tool carry lists, and a list of strings is a list of
// strings.
func TestRedactValueWalksAListOfStrings(t *testing.T) {
	secret := fakeUpperCredential("AKIA", 16)

	got, ok := redactValue([]string{"harmless", secret}).([]string)
	if !ok {
		t.Fatal("redactValue did not return a list of strings")
	}
	if got[0] != "harmless" {
		t.Errorf("the first item = %q, want it to be left alone", got[0])
	}
	if strings.Contains(got[1], secret) {
		t.Errorf("the second item = %q, want the credential to be gone", got[1])
	}
}

// TestTheSummaryOfACompactionIsRedacted checks that the summary of a
// compaction is redacted.
//
// The summary is a text of the user, and it goes through the same door as
// every other text of the transcript.
func TestTheSummaryOfACompactionIsRedacted(t *testing.T) {
	secret := fakeCredential("sk-cp-", 24)

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the key is " + secret,
			Replaced: 2,
			Kept:     1,
		}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	got := transcript.Events[1].Compaction.Summary
	want := "the key is " + Redacted
	if got != want {
		t.Errorf("the summary = %q, want %q", got, want)
	}
}

// TestReasoningContentIsRedacted checks that the reasoning text of an
// assistant message goes through the same door as its blocks.
//
// The reasoning text is persisted for replay, and a provider that quotes a
// tool result in its reasoning can carry a credential shape into the file.
func TestReasoningContentIsRedacted(t *testing.T) {
	secret := fakeUpperCredential("AKIA", 16)

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks:           []string{"the answer"},
			ReasoningContent: "the tool returned " + secret,
		}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	got := transcript.Events[1].Message.ReasoningContent
	if strings.Contains(got, secret) {
		t.Errorf("the reasoning = %q, want the credential to be gone", got)
	}
	if !strings.Contains(got, Redacted) {
		t.Errorf("the reasoning = %q, want it to contain %q", got, Redacted)
	}
}

// TestToolExtraContentIsRedactedStructurally checks that a credential inside
// the provider extension object is redacted while the JSON stays parseable
// and the sibling fields survive.
//
// extra_content is an opaque object replayed on resume, so it is walked
// structurally rather than as a flat string.
func TestToolExtraContentIsRedactedStructurally(t *testing.T) {
	secret := fakeUpperCredential("AKIA", 16)
	signature := "opaque-thought-signature-7f3a9c"

	extra := `{"thought_signature":"` + signature + `","nested":{"leak":"` + secret + `"}}`

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:           "call-1",
			Name:         "shell",
			ExtraContent: json.RawMessage(extra),
		}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	stored := transcript.Events[1].Tool.ExtraContent
	var decoded map[string]any
	if err := json.Unmarshal(stored, &decoded); err != nil {
		t.Fatalf("the stored extra_content = %q, want valid JSON: %v", stored, err)
	}

	if strings.Contains(string(stored), secret) {
		t.Errorf("the stored extra_content = %s, want the credential to be gone", stored)
	}
	if got, _ := decoded["thought_signature"].(string); got != signature {
		t.Errorf("the thought_signature = %q, want %q preserved verbatim", got, signature)
	}
	nested, ok := decoded["nested"].(map[string]any)
	if !ok {
		t.Fatalf("the nested value = %v, want an object", decoded["nested"])
	}
	leak, _ := nested["leak"].(string)
	if strings.Contains(leak, secret) {
		t.Errorf("the nested leak = %q, want the credential to be gone", leak)
	}
	if !strings.Contains(leak, Redacted) {
		t.Errorf("the nested leak = %q, want it to contain %q", leak, Redacted)
	}
}

// TestUnparseableExtraContentIsDropped checks that an extra_content which is
// not valid JSON never reaches the transcript verbatim.
//
// Failing closed is the only safe choice: a value the redactor cannot walk
// could hide a credential in a form the string patterns cannot see.
func TestUnparseableExtraContentIsDropped(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:           "call-1",
			Name:         "shell",
			ExtraContent: json.RawMessage(`{"broken":`),
		}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if got := transcript.Events[1].Tool.ExtraContent; len(got) != 0 {
		t.Errorf("the stored extra_content = %q, want it dropped", got)
	}
}

// TestToolExtraContentPreservesLargeIntegers checks that a number in the
// provider extension object keeps its exact value through redaction.
//
// Decoding into any would turn 2^53+1 into a float64 and lose the low bit on
// re-marshal; the decoder uses json.Number so the integer round-trips exactly
// while a credential in a sibling string is still redacted.
func TestToolExtraContentPreservesLargeIntegers(t *testing.T) {
	secret := fakeUpperCredential("AKIA", 16)
	large := "9007199254740993"
	extra := `{"big":` + large + `,"nested":{"leak":"` + secret + `"},"list":[` + large + `,` + large + `]}`

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:           "call-1",
			Name:         "shell",
			ExtraContent: json.RawMessage(extra),
		}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	stored := transcript.Events[1].Tool.ExtraContent
	decoder := json.NewDecoder(strings.NewReader(string(stored)))
	decoder.UseNumber()
	var decoded map[string]any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("the stored extra_content = %q, want valid JSON: %v", stored, err)
	}

	big, ok := decoded["big"].(json.Number)
	if !ok {
		t.Fatalf("the big value = %v (%T), want a json.Number", decoded["big"], decoded["big"])
	}
	if big.String() != large {
		t.Errorf("the big value = %q, want %q preserved exactly", big.String(), large)
	}

	list, ok := decoded["list"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("the list value = %v, want two items", decoded["list"])
	}
	for i, item := range list {
		number, ok := item.(json.Number)
		if !ok || number.String() != large {
			t.Errorf("the list[%d] = %v (%T), want %q preserved exactly", i, item, item, large)
		}
	}

	nested, ok := decoded["nested"].(map[string]any)
	if !ok {
		t.Fatalf("the nested value = %v, want an object", decoded["nested"])
	}
	leak, _ := nested["leak"].(string)
	if strings.Contains(leak, secret) {
		t.Errorf("the nested leak = %q, want the credential to be gone", leak)
	}
	if !strings.Contains(leak, Redacted) {
		t.Errorf("the nested leak = %q, want it to contain %q", leak, Redacted)
	}
}

// TestCleanReasoningAndExtraContentPassThrough checks that text with no
// credential shape is left semantically intact.
//
// extra_content is compared semantically rather than byte-for-byte because
// redaction re-marshals it through a generic map and json.Marshal sorts keys;
// key order is not semantic for the object.
func TestCleanReasoningAndExtraContentPassThrough(t *testing.T) {
	reasoning := "I should check the file first."
	extra := `{"z_last":1,"thought_signature":"opaque-thought-signature-7f3a9c","a_first":{"ok":true,"items":["one","two"]}}`

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks:           []string{"done"},
			ReasoningContent: reasoning,
		}},
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:           "call-1",
			Name:         "shell",
			ExtraContent: json.RawMessage(extra),
		}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if got := transcript.Events[1].Message.ReasoningContent; got != reasoning {
		t.Errorf("the reasoning = %q, want %q unchanged", got, reasoning)
	}

	var want, got any
	if err := json.Unmarshal([]byte(extra), &want); err != nil {
		t.Fatalf("unmarshal the original extra_content: %v", err)
	}
	if err := json.Unmarshal(transcript.Events[2].Tool.ExtraContent, &got); err != nil {
		t.Fatalf("unmarshal the stored extra_content: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the stored extra_content = %#v, want %#v semantically equal", got, want)
	}
}
