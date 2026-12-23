// Package mcp connects the harness to the tools of the Model Context
// Protocol servers.
//
// A server is a program that speaks JSON-RPC 2.0 over one of two
// transports: a subprocess whose standard streams carry the messages
// (stdio), or an HTTP endpoint (streamable HTTP). The harness reads the
// tools of a server and exposes them to the model as "server/tool".
//
// The protocol has two eras, and a client that speaks only one of them
// fails against half the servers in the wild:
//
//   - The modern era (revision 2026-07-28) has no handshake. Every request
//     carries the protocol version in its "_meta", and the version is
//     negotiated per request. The era is detected with "server/discover".
//   - The legacy era (revision 2025-11-25 and earlier) opens with an
//     "initialize" handshake, followed by the "notifications/initialized"
//     notification.
//
// The client probes with "server/discover" and falls back to the handshake
// when the server does not answer it, which is the pattern the
// specification describes for a client that speaks both.
//
// The tools of a server are the tools of the model, and a tool of a third
// party is a tool the harness cannot reason about: it asks for the
// approval of the user like any other unknown tool.
package mcp

import (
	"encoding/json"
	"fmt"
)

// The protocol versions this build speaks.
//
// The modern version is the one the client asks for; the legacy version is
// the one the handshake negotiates, and the server may answer with a
// different one, which the client accepts as long as it is one it knows.
const (
	// VersionModern is the current revision of the protocol.
	VersionModern = "2026-07-28"

	// VersionLegacy is the last revision that uses the initialize
	// handshake.
	VersionLegacy = "2025-11-25"
)

// The reserved keys of the "_meta" field of the modern era.
const (
	metaProtocolVersion = "io.modelcontextprotocol/protocolVersion"
	metaClientInfo      = "io.modelcontextprotocol/clientInfo"
	metaClientCaps      = "io.modelcontextprotocol/clientCapabilities"
	metaServerInfo      = "io.modelcontextprotocol/serverInfo"
)

// The methods of the protocol this build uses.
const (
	methodDiscover    = "server/discover"
	methodInitialize  = "initialize"
	methodInitialized = "notifications/initialized"
	methodToolsList   = "tools/list"
	methodToolsCall   = "tools/call"

	// methodToolsListChanged is the notification a server sends when the
	// set of its tools changed.
	methodToolsListChanged = "notifications/tools/list_changed"
)

// The JSON-RPC error codes this build reasons about.
const (
	// CodeMethodNotFound is the JSON-RPC code of an unknown method.
	CodeMethodNotFound = -32601

	// CodeInvalidParams is the JSON-RPC code of a malformed request.
	CodeInvalidParams = -32602

	// CodeUnsupportedVersion is the MCP code of a protocol version the
	// server does not implement. The error carries the versions the
	// server does support.
	CodeUnsupportedVersion = -32022
)

// message is one JSON-RPC message.
//
// The ID is kept raw because the protocol allows a string and a number, and
// the server answers with the very same representation it was given.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  map[string]any  `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is a JSON-RPC error.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s (code %d)", e.Message, e.Code)
}

// unsupportedVersionData is the payload of a version error: the versions the
// server supports and the one that was asked for.
type unsupportedVersionData struct {
	Supported []string `json:"supported"`
	Requested string   `json:"requested"`
}

// decodeJSON decodes a JSON object into a value.
func decodeJSON(data []byte, v any) error {
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("decode the MCP answer: %w", err)
	}
	return nil
}

// idKey returns the key of a request id.
//
// The comparison is on the representation, so a server that echoes the id it
// was given matches, and a server that answers with the number 1 for the
// string "1" does not.
func idKey(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}

	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		return "n:" + number.String()
	}

	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return "s:" + text
	}

	return "r:" + string(raw)
}

// serverInfo is what a server says about itself.
type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// clientInfo is what this client says about itself.
type clientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// implementation is the name and the version of this harness.
var implementation = clientInfo{Name: "benett", Version: "0.1.0"}

// ToolAnnotations are the hints a server gives about a tool.
//
// A hint is not a permission: the read-only hint only says that a tool may
// be scheduled beside another call, and it never bypasses the approval of
// the user.
type ToolAnnotations struct {
	// ReadOnlyHint reports whether the tool only reads.
	ReadOnlyHint bool `json:"readOnlyHint,omitempty"`
}

// Tool is one tool of a server.
type Tool struct {
	// Name is the name of the tool inside its server.
	Name string `json:"name"`

	// Title is the human-readable name of the tool. It is optional.
	Title string `json:"title,omitempty"`

	// Description is what the model reads to decide whether to call the
	// tool.
	Description string `json:"description,omitempty"`

	// InputSchema is the JSON Schema of the arguments.
	InputSchema map[string]any `json:"inputSchema,omitempty"`

	// OutputSchema is the JSON Schema of the result. It is optional.
	OutputSchema map[string]any `json:"outputSchema,omitempty"`

	// Annotations are the optional hints of the server about the tool.
	Annotations ToolAnnotations `json:"annotations,omitempty"`
}

// contentBlock is one block of the result of a tool.
//
// The protocol has more kinds of blocks than the harness renders; the ones
// it does not know are described by their type and nothing else.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`

	// The fields of the kinds the harness does not render.
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	URI      string `json:"uri,omitempty"`
}

// callResult is the result of a call of a tool.
type callResult struct {
	ResultType        string         `json:"resultType,omitempty"`
	Content           []contentBlock `json:"content,omitempty"`
	StructuredContent map[string]any `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
}

// listResult is the result of a list of tools.
type listResult struct {
	ResultType string `json:"resultType,omitempty"`
	Tools      []Tool `json:"tools,omitempty"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// discoverResult is the result of the modern discovery request.
type discoverResult struct {
	ResultType        string         `json:"resultType,omitempty"`
	SupportedVersions []string       `json:"supportedVersions,omitempty"`
	Capabilities      map[string]any `json:"capabilities,omitempty"`
	Instructions      string         `json:"instructions,omitempty"`
	Meta              map[string]any `json:"_meta,omitempty"`
}

// initializeResult is the result of the legacy handshake.
type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion,omitempty"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ServerInfo      serverInfo     `json:"serverInfo,omitempty"`
	Instructions    string         `json:"instructions,omitempty"`
}
