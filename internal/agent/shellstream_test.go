package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// noticeRecordingSink is an EventSink that also takes session remarks:
// the shell stream reaches the user through Notice.
type noticeRecordingSink struct {
	notices []string
}

func (s *noticeRecordingSink) TextDelta(string)                                 {}
func (s *noticeRecordingSink) ToolCallStarted(string, string)                   {}
func (s *noticeRecordingSink) ToolCallDelta(string, string)                     {}
func (s *noticeRecordingSink) ToolCallCompleted(string, string, map[string]any) {}
func (s *noticeRecordingSink) ToolResult(string, string, string, bool)          {}
func (s *noticeRecordingSink) TokenUsage(provider.Usage)                        {}
func (s *noticeRecordingSink) Notice(text string)                               { s.notices = append(s.notices, text) }

func TestShellOutputStreamsToTheSink(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "shell", map[string]any{"command": "echo stream-marker-7321"}),
		textResponse("done"),
	}}
	sink := &noticeRecordingSink{}
	shell := tools.NewShell(10 * time.Second)
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(shell),
		Permission: fixedManager{decision: permission.Allow},
		Sink:       sink,
	})

	if _, err := loop.Run(context.Background(), "echo the marker"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	joined := strings.Join(sink.notices, "\n")
	if !strings.Contains(joined, "stream-marker-7321") {
		t.Errorf("the sink notices = %q, want the streamed shell line", joined)
	}
	// The final bounded result still reached the model.
	if !strings.Contains(requestText(prov.requests[1]), "stream-marker-7321") {
		t.Errorf("the second request did not carry the shell result:\n%s", requestText(prov.requests[1]))
	}
}
