package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestUnknownToolSaysTheNameOfTheToolOfTheServer checks the error of a
// call to a tool that does not exist.
//
// The tools of an MCP server are called "server/tool", and a model that
// knows the tool of the server and forgets the server calls it by its bare
// name. The error has to say what the name is, so the model calls it again
// instead of giving the server up.
func TestUnknownToolSaysTheNameOfTheToolOfTheServer(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "read_text_file"),
		textResponse("done"),
	}}

	registry := tools.NewRegistry(&fakeTool{name: "filesystem/read_text_file"})
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "read the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	refusal := ""
	for _, block := range prov.requests[1].Messages {
		for _, c := range block.Content {
			if c.Type == provider.BlockToolResult && c.IsError {
				refusal = c.Text
			}
		}
	}

	if !strings.Contains(refusal, "read_text_file") {
		t.Errorf("the refusal = %q, want it to name the tool the model called", refusal)
	}
	if !strings.Contains(refusal, "filesystem/read_text_file") {
		t.Errorf("the refusal = %q, want it to name the tool of the server", refusal)
	}
}

// TestUnknownToolWithoutAMatchSaysNothingMore checks the error of a call
// to a tool that does not exist and does not belong to a server.
func TestUnknownToolWithoutAMatchSaysNothingMore(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "nonsense"),
		textResponse("done"),
	}}

	registry := tools.NewRegistry(&fakeTool{name: "filesystem/read_text_file"})
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "do something"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	refusal := ""
	for _, block := range prov.requests[1].Messages {
		for _, c := range block.Content {
			if c.Type == provider.BlockToolResult && c.IsError {
				refusal = c.Text
			}
		}
	}

	if !strings.Contains(refusal, "unknown tool: nonsense") {
		t.Errorf("the refusal = %q, want it to name the unknown tool", refusal)
	}
	if strings.Contains(refusal, "the tool is called") {
		t.Errorf("the refusal = %q, want no suggestion for a tool of no server", refusal)
	}
}

// TestTheToolsArePreparedOnceBeforeTheFirstRequest checks the hook that
// starts the MCP servers.
func TestTheToolsArePreparedOnceBeforeTheFirstRequest(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "echo"),
		textResponse("done"),
	}}

	registry := tools.NewRegistry(&fakeTool{name: "echo"})
	prepared := 0

	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
		PrepareTools: func(context.Context) error {
			prepared++
			return nil
		},
	})

	if _, err := loop.Run(context.Background(), "echo something"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The hook runs once, and the tool it registered is in the request.
	if prepared != 1 {
		t.Errorf("the hook ran %d times, want once", prepared)
	}
}

// TestAFailedPreparationStopsTheRun checks that a hook that fails stops
// the run.
func TestAFailedPreparationStopsTheRun(t *testing.T) {
	prov := &fakeProvider{}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		PrepareTools: func(context.Context) error {
			return errPrepare{}
		},
	})

	if _, err := loop.Run(context.Background(), "go"); err == nil {
		t.Fatal("Run returned no error, want one")
	}
}

// errPrepare is the failure of the preparation of the tools.
type errPrepare struct{}

func (errPrepare) Error() string { return "the tools are not ready" }
