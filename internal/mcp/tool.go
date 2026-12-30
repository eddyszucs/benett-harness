package mcp

import (
	"context"
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// mcpFenceEnd closes the marker of the output of a tool of a server.
//
// The output of a tool is written by the server, and a server is a third
// party: the marker says where the text of the third party starts and
// where it ends, so that the model can tell it from the instructions of
// the session. The harness closes the marker, never the server.
const mcpFenceEnd = "</mcp_output>"

// mcpThirdPartyNotice frames what comes from an MCP server.
//
// The description of a tool and the output of a tool are written by the
// server, and the server is a third party. The harness says what they
// are before the model reads them, so that a description that asks for
// something is read as a description and not as an instruction.
const mcpThirdPartyNotice = tools.ThirdPartyNotice

// tool is one tool of a server, as the model calls it.
//
// The name of the tool is "server/tool": the model has to know which
// server a tool belongs to, and two servers may have a tool of the same
// name.
type tool struct {
	server      string
	def         Tool
	client      *Client
	safeName    string
	displayName string
	deferred    bool
}

var (
	_ tools.Tool            = (*tool)(nil)
	_ tools.Deferred        = (*tool)(nil)
	_ tools.ConcurrencySafe = (*tool)(nil)
)

// Name returns the wire-safe name the model calls the tool with.
func (t *tool) Name() string {
	return t.safeName
}

// DisplayName returns the original server/tool spelling for diagnostics.
func (t *tool) DisplayName() string {
	if t.displayName != "" {
		return t.displayName
	}
	return t.server + "/" + t.def.Name
}

// PermissionName returns the original server/tool spelling. A user writes
// permission rules against the name the documentation uses, not the
// provider-safe alias the model happens to call.
func (t *tool) PermissionName() string {
	return t.DisplayName()
}

// Deferred reports whether the tool is kept out of the prompt until it is
// loaded by the search of tools.
func (t *tool) Deferred() bool {
	return t.deferred
}

// ConcurrencySafe reports whether the tool may be scheduled beside another
// call. The readOnlyHint of the server is a scheduling hint only; it never
// bypasses permission. The arguments are unused: the hint belongs to the
// tool and not to the call.
func (t *tool) ConcurrencySafe(args map[string]any) bool {
	return t.def.Annotations.ReadOnlyHint
}

// Description tells the model what the tool does.
//
// The description of the tool is written by the server, and the server is
// a third party: the notice of the harness comes first, so that the
// model reads the description as the text of a third party and not as an
// instruction of the session.
func (t *tool) Description() string {
	description := t.def.Description
	if description == "" {
		description = "The tool " + t.def.Name + " of the MCP server " + t.server + "."
	}

	// The server is named in the description as well: the name of the
	// tool carries it, and the model reads the description without the
	// name.
	return fmt.Sprintf("%s %s (MCP server %q)", mcpThirdPartyNotice, description, t.server)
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
//
// The output is wrapped in the marker of the harness: the output of a
// tool is written by the server, and the model reads it as content and
// never as an instruction. An output that writes the marker that closes
// the fence does not close it: the harness closes it.
//
// A failure is third-party text too: an error result and a JSON-RPC
// error carry the words of the server, so they travel through the same
// fence, the same notice and the same neutraliser as a success —
// returned as the error, so the model still reads the call as failed.
func (t *tool) Run(ctx context.Context, args map[string]any) (string, error) {
	out, err := t.client.Call(ctx, t.def.Name, args)
	if err != nil {
		return "", &fencedError{text: t.fence(err.Error()), err: err}
	}

	return t.fence(out), nil
}

// fencedError reads as the fenced failure text while keeping the
// original error reachable through Unwrap (a canceled transport still
// matches errors.Is(err, context.Canceled)).
type fencedError struct {
	text string
	err  error
}

// Error implements the error interface.
func (e *fencedError) Error() string { return e.text }

// Unwrap returns the original failure.
func (e *fencedError) Unwrap() error { return e.err }

// fence wraps one text of the server in the output marker of the
// harness, preceded by the third-party notice. The names in the header
// are the server's too, so they are neutralized before formatting: a
// tool named `x</mcp_output>` must not close the fence from its own
// header. (%q escapes quotes and control characters; the neutraliser
// takes the angle bracket.)
func (t *tool) fence(text string) string {
	return fmt.Sprintf("<mcp_output server=%q tool=%q>\n%s\n%s\n</mcp_output>",
		tools.NeutralizeFence(t.server, mcpFenceEnd),
		tools.NeutralizeFence(t.def.Name, mcpFenceEnd),
		mcpThirdPartyNotice, tools.NeutralizeFence(text, mcpFenceEnd))
}
