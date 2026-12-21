package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestBuildRequestEncodesAnImageBlock checks that an attached image reaches
// the Anthropic wire format as a base64 source block beside the text.
func TestBuildRequestEncodesAnImageBlock(t *testing.T) {
	data := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	req := provider.Request{
		Model: "claude-test",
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
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if len(decoded.Messages) != 1 {
		t.Fatalf("got %d messages, want 1", len(decoded.Messages))
	}
	content := decoded.Messages[0].Content
	if len(content) != 2 {
		t.Fatalf("got %d content blocks, want 2: %v", len(content), content)
	}

	if content[0]["type"] != "text" || content[0]["text"] != "look at this" {
		t.Errorf("the text block = %v, want the prompt", content[0])
	}
	if content[1]["type"] != "image" {
		t.Fatalf("the second block = %v, want an image block", content[1])
	}
	source, ok := content[1]["source"].(map[string]any)
	if !ok {
		t.Fatalf("the image source = %T, want an object", content[1]["source"])
	}
	if source["type"] != "base64" {
		t.Errorf("the source type = %v, want base64", source["type"])
	}
	if source["media_type"] != "image/png" {
		t.Errorf("the media type = %v, want image/png", source["media_type"])
	}
	if source["data"] != base64.StdEncoding.EncodeToString(data) {
		t.Errorf("the data = %v, want the base64 bytes", source["data"])
	}
}
