package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
)

// Client speaks to one MCP server.
//
// The client is bound to one transport and to one protocol era. The era is
// decided when the client is made: the modern era has no handshake and
// declares the version in every request, the legacy era opens with the
// initialize handshake.
type Client struct {
	transport transport

	// version is the protocol version of the requests.
	version string

	// modern reports whether the server speaks the modern era.
	modern bool

	// info is what the server said about itself.
	info serverInfo

	// instructions is the guidance the server gave for the model.
	instructions string

	seq atomic.Int64
}

// NewClient connects to a server and agrees with it on the protocol.
//
// The era is detected with "server/discover": a server that answers it
// speaks the modern era, and a server that does not answer it speaks the
// legacy era. A server that answers with a version error is modern and
// does not support the version this build asks for; the versions it
// supports are tried.
func NewClient(ctx context.Context, t transport) (*Client, error) {
	c := &Client{transport: t, version: VersionModern}

	msg, err := c.callModern(ctx, methodDiscover, nil)
	if err != nil {
		// The connection broke. The legacy handshake will fail the
		// same way, and its error is the better one.
		return c.legacyHandshake(ctx)
	}

	if msg.Error == nil && msg.Result != nil {
		return c.adoptModern(msg)
	}

	if msg.Error != nil && msg.Error.Code == CodeUnsupportedVersion {
		return c.retryWithSupportedVersion(ctx, msg)
	}

	// Any other error: the server does not know the method. It speaks
	// the legacy era.
	return c.legacyHandshake(ctx)
}

// adoptModern reads the answer of the discovery request.
func (c *Client) adoptModern(msg *message) (*Client, error) {
	var res discoverResult
	if err := decodeJSON(msg.Result, &res); err != nil {
		return nil, err
	}

	c.modern = true
	c.version = chooseVersion(res.SupportedVersions)
	c.instructions = res.Instructions
	c.info = serverInfoOf(res.Meta)
	c.transport.setProtocolVersion(c.version)

	return c, nil
}

// retryWithSupportedVersion asks again with a version the server named.
//
// The server is modern: it answered with a version error. The versions it
// supports are in the error, and one of them is the version of the
// requests.
func (c *Client) retryWithSupportedVersion(ctx context.Context, msg *message) (*Client, error) {
	var data unsupportedVersionData
	if err := decodeJSON(msg.Error.Data, &data); err != nil {
		return nil, fmt.Errorf("the MCP server does not support the protocol version %s: %w",
			c.version, msg.Error)
	}

	version := chooseVersion(data.Supported)
	if version == "" {
		return nil, fmt.Errorf("the MCP server does not support the protocol version %s, and it names no other",
			c.version)
	}

	c.version = version

	again, err := c.callModern(ctx, methodDiscover, nil)
	if err != nil {
		return nil, err
	}
	if again.Error != nil {
		return nil, fmt.Errorf("the MCP server refused the protocol version %s: %w", c.version, again.Error)
	}

	return c.adoptModern(again)
}

// legacyHandshake opens the session of a legacy server.
func (c *Client) legacyHandshake(ctx context.Context) (*Client, error) {
	c.modern = false
	c.version = VersionLegacy

	msg, err := c.call(ctx, methodInitialize, map[string]any{
		"protocolVersion": VersionLegacy,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    implementation.Name,
			"version": implementation.Version,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("the MCP server refused the handshake: %w", err)
	}
	if msg.Error != nil {
		return nil, fmt.Errorf("the MCP server refused the handshake: %w", msg.Error)
	}

	var res initializeResult
	if err := decodeJSON(msg.Result, &res); err != nil {
		return nil, err
	}

	if res.ProtocolVersion != "" {
		c.version = res.ProtocolVersion
	}
	c.info = res.ServerInfo
	c.instructions = res.Instructions
	c.transport.setProtocolVersion(c.version)

	// The server waits for this notification before it serves anything.
	if err := c.transport.notify(ctx, methodInitialized, map[string]any{}); err != nil {
		return nil, fmt.Errorf("the MCP server refused the handshake: %w", err)
	}

	return c, nil
}

// call sends a request and returns the answer.
//
// A JSON-RPC error is an answer with an error in it and not a Go error: the
// probe treats one as "this server speaks the legacy era", and the other
// calls turn it into an error.
func (c *Client) call(ctx context.Context, method string, params map[string]any) (*message, error) {
	return c.callWith(ctx, method, params, c.modern)
}

// callModern sends a request with the metadata of the modern era.
//
// The probe is sent this way even before the era is known: the metadata is
// what tells the server that the client speaks the modern protocol, and a
// server that answers with a version error is modern while a server that
// does not answer at all is not.
func (c *Client) callModern(ctx context.Context, method string, params map[string]any) (*message, error) {
	return c.callWith(ctx, method, params, true)
}

// callWith sends a request and returns the answer.
func (c *Client) callWith(ctx context.Context, method string, params map[string]any, modern bool) (*message, error) {
	req := &message{
		JSONRPC: "2.0",
		ID:      json.RawMessage(strconv.FormatInt(c.seq.Add(1), 10)),
		Method:  method,
		Params:  params,
	}

	if modern {
		if req.Params == nil {
			req.Params = map[string]any{}
		}
		req.Params["_meta"] = c.meta()
	}

	msg, err := c.transport.request(ctx, req)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, fmt.Errorf("the MCP server answered %s with nothing", method)
	}
	if idKey(msg.ID) != idKey(req.ID) {
		return nil, fmt.Errorf("the MCP server answered the wrong request: got id %s, want %s",
			string(msg.ID), string(req.ID))
	}
	return msg, nil
}

// meta returns the metadata a modern request carries.
//
// The version and the capabilities of the client are declared in every
// request: the protocol is stateless, and a server may not rely on what an
// earlier request said.
func (c *Client) meta() map[string]any {
	return map[string]any{
		metaProtocolVersion: c.version,
		metaClientInfo: map[string]any{
			"name":    implementation.Name,
			"version": implementation.Version,
		},
		metaClientCaps: map[string]any{},
	}
}

// Tools returns the tools of the server.
//
// The list is paged: a server that has many tools answers with a cursor and
// is asked again.
func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	var out []Tool
	cursor := ""

	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}

		msg, err := c.call(ctx, methodToolsList, params)
		if err != nil {
			return nil, fmt.Errorf("list the tools of the MCP server: %w", err)
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("list the tools of the MCP server: %w", msg.Error)
		}

		var res listResult
		if err := decodeJSON(msg.Result, &res); err != nil {
			return nil, err
		}

		out = append(out, res.Tools...)

		if res.NextCursor == "" || res.NextCursor == cursor {
			return out, nil
		}
		cursor = res.NextCursor
	}
}

// Call runs a tool of the server.
//
// The result of a tool is a list of content blocks. The text of the blocks
// is what the model reads; a block of another kind is described by its
// type, so nothing is silently dropped.
func (c *Client) Call(ctx context.Context, name string, args map[string]any) (string, error) {
	text, isError, err := c.callTool(ctx, name, args)
	if err != nil {
		return "", err
	}
	// A tool that failed reports it in the result, and the model has to
	// read the failure as a failure.
	if isError {
		return "", fmt.Errorf("the tool %q of the MCP server failed: %s", name, strings.TrimSpace(text))
	}
	return text, nil
}

// callTool runs a tool of the server and returns its text and whether the
// server reported the call as an error.
//
// The distinction matters to a hook: a handler that calls a tool as a
// permission request or a guard reads an error result as a refusal (exit
// status 1) and a transport failure as a failed hook.
func (c *Client) callTool(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	if args == nil {
		args = map[string]any{}
	}

	msg, err := c.call(ctx, methodToolsCall, map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		return "", false, fmt.Errorf("call the tool %q of the MCP server: %w", name, err)
	}
	if msg.Error != nil {
		return "", false, fmt.Errorf("call the tool %q of the MCP server: %w", name, msg.Error)
	}

	var res callResult
	if err := decodeJSON(msg.Result, &res); err != nil {
		return "", false, err
	}

	text := renderContent(res.Content)
	if text == "" && res.StructuredContent != nil {
		if data, err := json.MarshalIndent(res.StructuredContent, "", "  "); err == nil {
			text = string(data)
		}
	}

	return text, res.IsError, nil
}

// Info returns what the server said about itself.
func (c *Client) Info() serverInfo { return c.info }

// Version returns the protocol version the session speaks.
func (c *Client) Version() string { return c.version }

// Instructions returns the guidance the server gave for the model.
func (c *Client) Instructions() string { return c.instructions }

// Logs returns the lines the server wrote that were not protocol messages.
func (c *Client) Logs() []string { return c.transport.logs() }

// Close releases the connection.
func (c *Client) Close() error { return c.transport.close() }

// renderContent renders the content blocks of a result.
//
// The text blocks are the content. A block of another kind is described by
// its type and by what identifies it, so the model knows that there was
// something else there.
func renderContent(blocks []contentBlock) string {
	var parts []string

	for _, block := range blocks {
		switch block.Type {
		case "text", "":
			if block.Text != "" {
				parts = append(parts, block.Text)
			}
		case "image", "audio":
			parts = append(parts, fmt.Sprintf("[%s: %s]", block.Type, block.MimeType))
		case "resource_link":
			parts = append(parts, fmt.Sprintf("[resource: %s]", block.URI))
		case "resource":
			if block.Text != "" {
				parts = append(parts, block.Text)
			} else {
				parts = append(parts, fmt.Sprintf("[resource: %s]", block.URI))
			}
		default:
			parts = append(parts, fmt.Sprintf("[%s]", block.Type))
		}
	}

	return strings.Join(parts, "\n")
}

// chooseVersion picks the version of the requests.
//
// The version this build knows comes first. A server that names only
// versions this build does not know is served with the newest of them: the
// shape of the protocol is the same, and a server that names a version
// supports it.
func chooseVersion(supported []string) string {
	if len(supported) == 0 {
		return VersionModern
	}

	for _, version := range supported {
		if version == VersionModern {
			return version
		}
	}

	newest := supported[0]
	for _, version := range supported[1:] {
		if version > newest {
			newest = version
		}
	}
	return newest
}

// serverInfoOf reads the identity of a server from the metadata of a
// result.
func serverInfoOf(meta map[string]any) serverInfo {
	raw, ok := meta[metaServerInfo].(map[string]any)
	if !ok {
		return serverInfo{}
	}

	info := serverInfo{}
	if name, ok := raw["name"].(string); ok {
		info.Name = name
	}
	if version, ok := raw["version"].(string); ok {
		info.Version = version
	}
	return info
}
