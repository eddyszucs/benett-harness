package mcp

import (
	"context"
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// tool is one tool of a server, as the model calls it.
//
// The name of the tool is "server/tool": the model has to know which
// server a tool belongs to, and two servers may have a tool of the same
// name.
type tool struct {
	server string
	def    Tool
	client *Client
}

var _ tools.Tool = (*tool)(nil)

// Name returns the name the model calls the tool with.
func (t *tool) Name() string {
	return t.server + "/" + t.def.Name
}

// Description tells the model what the tool does.
func (t *tool) Description() string {
	description := t.def.Description
	if description == "" {
		description = "The tool " + t.def.Name + " of the MCP server " + t.server + "."
	}

	// The server is named in the description as well: the name of the
	// tool carries it, and the model reads the description without the
	// name.
	return fmt.Sprintf("%s (MCP server %q)", description, t.server)
}

// Schema returns the JSON Schema of the arguments.
//
// The schema is the one of the server: the harness does not know what the
// arguments mean, and a schema it invented would be a lie.
func (t *tool) Schema() map[string]any {
	if len(t.def.InputSchema) > 0 {
		return t.def.InputSchema
	}
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}

// Run calls the tool on the server.
func (t *tool) Run(ctx context.Context, args map[string]any) (string, error) {
	return t.client.Call(ctx, t.def.Name, args)
}
