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
