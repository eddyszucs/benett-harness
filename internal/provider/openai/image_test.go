package openai

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestBuildRequestEncodesAnImageBlock checks that an attached image reaches
// the OpenAI wire format as an image_url content part with a data URI.
func TestBuildRequestEncodesAnImageBlock(t *testing.T) {
	data := []byte{0x89, 'P', 'N', 'G'}
	req := provider.Request{
		Model: "gpt-test",
		Messages: []provider.Message{{
			Role: provider.RoleUser,
			Content: []provider.Content{
				{Type: provider.BlockText, Text: "look at this"},
				{Type: provider.BlockImage, MediaType: "image/png", Data: data, Text: "shot.png"},
			},
		}},
	}

	raw, err := (&Client{}).buildRequest(req, false)
	if err != nil {
		t.Fatalf("buildRequest: %v", err)
	}

	var decoded struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if len(decoded.Messages) != 1 {
		t.Fatalf("got %d messages, want 1", len(decoded.Messages))
	}
	parts := decoded.Messages[0].Content
	if len(parts) != 2 {
		t.Fatalf("got %d content parts, want 2: %+v", len(parts), parts)
	}
	if parts[0].Type != "text" || parts[0].Text != "look at this" {
		t.Errorf("the text part = %+v, want the prompt", parts[0])
	}
	if parts[1].Type != "image_url" || parts[1].ImageURL == nil {
		t.Fatalf("the second part = %+v, want an image_url part", parts[1])
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	if parts[1].ImageURL.URL != want {
		t.Errorf("the image url = %q, want %q", parts[1].ImageURL.URL, want)
	}
}

// TestBuildMessagesKeepsTextOnlyUserMessagesAsStrings checks that a user
// message without an image still travels as a plain content string.
func TestBuildMessagesKeepsTextOnlyUserMessagesAsStrings(t *testing.T) {
	msgs, err := buildMessages(provider.Request{Messages: []provider.Message{{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}},
	}}})
	if err != nil {
		t.Fatalf("buildMessages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Content == nil || *msgs[0].Content != "hi" {
		t.Fatalf("messages = %+v, want one plain text message", msgs)
	}
	if len(msgs[0].Parts) != 0 {
		t.Errorf("the message carries %d parts, want none", len(msgs[0].Parts))
	}
}

// TestBuildMessagesMergesConsecutiveUserMessagesWithParts checks that a user
// message that carries an image merges with the preceding user message into
// one parts array, keeping the earlier text first.
func TestBuildMessagesMergesConsecutiveUserMessagesWithParts(t *testing.T) {
	data := []byte{0x89, 'P', 'N', 'G'}
	msgs, err := buildMessages(provider.Request{Messages: []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "first"}}},
		{Role: provider.RoleUser, Content: []provider.Content{
			{Type: provider.BlockText, Text: "look"},
			{Type: provider.BlockImage, MediaType: "image/png", Data: data, Text: "shot.png"},
		}},
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "last"}}},
	}})
	if err != nil {
		t.Fatalf("buildMessages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1 merged user message", len(msgs))
	}
	if msgs[0].Content != nil {
		t.Errorf("the merged message carries string content %q, want parts only", *msgs[0].Content)
	}
	parts := msgs[0].Parts
	if len(parts) != 4 {
		t.Fatalf("got %d parts, want 4: %+v", len(parts), parts)
	}
	if parts[0].Type != "text" || parts[0].Text != "first" {
		t.Errorf("part 0 = %+v, want the first user text", parts[0])
	}
	if parts[1].Type != "text" || parts[1].Text != "look" {
		t.Errorf("part 1 = %+v, want the image message text", parts[1])
	}
	if parts[2].Type != "image_url" || parts[2].ImageURL == nil {
		t.Errorf("part 2 = %+v, want the image part", parts[2])
	}
	if parts[3].Type != "text" || parts[3].Text != "last" {
		t.Errorf("part 3 = %+v, want the trailing text", parts[3])
	}
}
