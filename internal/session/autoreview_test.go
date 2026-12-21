package session

import (
	"strings"
	"testing"
)

func TestPermissionReviewEventIsAuditTrailNotConversation(t *testing.T) {
	store := testStore(t)
	secret := "sk-" + "or-v1-" + strings.Repeat("b", 24)
	writeRawTranscript(t, store, forkSourceID, []Event{
		{Type: EventSessionStart, Session: &SessionInfo{ID: forkSourceID, Model: "test/model"}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"run the tests"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"running"}}},
		{Type: EventPermissionReview, PermissionReview: &PermReviewInfo{
			Tool:     "shell",
			Category: "shell",
			Outcome:  "allowed",
			Reason:   "routine command with " + secret,
		}},
	})

	transcript, err := store.Open(forkSourceID)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	live := LiveEvents(transcript.Events)
	reviews := 0
	for _, ev := range live {
		if ev.Type == EventPermissionReview {
			reviews++
		}
	}
	if reviews != 1 {
		t.Errorf("live permission_review events = %d, want 1 kept by the fold", reviews)
	}
	if msgs := transcript.Messages(); len(msgs) != 2 {
		t.Errorf("transcript messages = %d, want 2: the audit event is not a message", len(msgs))
	}

	summary, err := store.GetSummary(forkSourceID)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Messages != 2 {
		t.Errorf("summary messages = %d, want 2: the audit event does not count as a message", summary.Messages)
	}

	exported, err := store.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	found := false
	for _, ev := range exported.Events {
		if ev.Type != EventPermissionReview {
			continue
		}
		found = true
		if ev.PermissionReview == nil {
			t.Fatal("the exported permission_review lost its payload")
		}
		if strings.Contains(ev.PermissionReview.Reason, secret) {
			t.Error("the exported audit reason carries the credential unredacted")
		}
		if !strings.Contains(ev.PermissionReview.Reason, Redacted) {
			t.Errorf("exported audit reason = %q, want the credential redacted", ev.PermissionReview.Reason)
		}
	}
	if !found {
		t.Error("the export does not keep the permission_review event")
	}

	data, err := exported.JSON()
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if strings.Contains(string(data), secret) {
		t.Error("the JSON export carries the credential unredacted")
	}
	if !strings.Contains(exported.Markdown(), "Auto-review: allowed shell (shell)") {
		t.Errorf("the Markdown export does not render the audit event:\n%s", exported.Markdown())
	}
}

func TestPermissionReviewSurvivesARewind(t *testing.T) {
	events := []Event{
		{Type: EventUserMessage, Seq: 1, Message: &MessageInfo{Blocks: []string{"first"}}},
		{Type: EventPermissionReview, Seq: 2, PermissionReview: &PermReviewInfo{
			Tool: "shell", Category: "shell", Outcome: "denied", Reason: "risky",
		}},
		{Type: EventAssistantMessage, Seq: 3, Message: &MessageInfo{Blocks: []string{"answer"}}},
		{Type: EventRewind, Seq: 4, Rewind: &RewindInfo{TargetSeq: 0, Scope: ScopeConversation}},
	}

	live := LiveEvents(events)
	found := false
	for _, ev := range live {
		if ev.Type == EventPermissionReview {
			found = true
		}
	}
	if !found {
		t.Errorf("LiveEvents hid the permission_review event: %+v", live)
	}
}
