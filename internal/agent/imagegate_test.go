package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

func imageGateLoop(t *testing.T, prov provider.Provider, model string) *Loop {
	t.Helper()
	dir := t.TempDir()
	writeAttachmentFile(t, dir, "shot.png", []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	return New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		WorkDir:    dir,
		Model:      model,
	})
}

func TestImageRejectedForKnownTextOnlyModel(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := imageGateLoop(t, prov, "deepseek-chat")

	_, err := loop.Run(context.Background(), "look at @shot.png")
	if err == nil || !strings.Contains(err.Error(), "does not accept images") {
		t.Fatalf("Run error = %v, want the loud text-only refusal", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want 0 for a refused image", len(prov.requests))
	}
}

func TestImagePassesForVisionAndUnknownModels(t *testing.T) {
	for _, model := range []string{"claude-sonnet-4-5", "MiniMax-M3"} {
		prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
		loop := imageGateLoop(t, prov, model)

		if _, err := loop.Run(context.Background(), "look at @shot.png"); err != nil {
			t.Fatalf("Run(%s): %v", model, err)
		}
		if len(prov.requests) != 1 {
			t.Fatalf("Run(%s): the model was called %d times, want once", model, len(prov.requests))
		}
		content := prov.requests[0].Messages[0].Content
		found := false
		for _, block := range content {
			if block.Type == provider.BlockImage {
				found = true
			}
		}
		if !found {
			t.Errorf("Run(%s): no image block reached the request: %+v", model, content)
		}
	}
}
