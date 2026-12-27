// The mcp command and the OAuth management of the remote MCP servers.
//
// `benett mcp list | add | auth | logout` covers the lifecycle of a remote
// server: add it to the user configuration, sign in through the browser
// (with a paste-the-code fallback for SSH and containers), log out by
// deleting the stored token, and list what is configured with its sign-in
// state. Tokens live in ~/.benett/mcp-auth/, never in a project file, and
// are never printed.

package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/eddyszucs/benett-harness/internal/atomicfile"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/frontmatter"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/trust"
)

// ErrMCPUsage marks a usage error of the mcp command: the arguments are
// wrong and the caller exits with status 2. Operational failures (a server
// that is not configured, a sign-in that failed) do not wrap it and exit
// with status 1.
var ErrMCPUsage = errors.New("usage")

// mcpUsage builds a usage error of the mcp command.
func mcpUsage(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMCPUsage, fmt.Sprintf(format, args...))
}

// LoadMCPServers reads the MCP servers of the user and, when the project is
// trusted, of the project.
//
// It is the one loader the session, the doctor check and the mcp command
// share: an untrusted project contributes no server at all, so a project
// .mcp.json with an oauth block or a server URL is never read and never
// starts a sign-in.
func LoadMCPServers(paths config.Paths, trusted bool) ([]mcp.Server, []error, error) {
	projectDir := ""
	if trusted {
		projectDir = paths.ProjectDir
	}
	servers, warnings, err := mcp.Load(projectDir, paths.UserDir)
	if err != nil {
		return servers, warnings, err
	}
	// A stdio server starts lazily, when the model first calls it, and
	// the process may have been moved into another tab's directory by
	// then: every server runs in the working directory of the session.
	for i := range servers {
		servers[i].Dir = paths.WorkDir
	}
	return servers, warnings, nil
}

// MCPServerRow is one row of `benett mcp list` and the /mcp modal.
type MCPServerRow struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Endpoint      string `json:"endpoint"`
	Auth          string `json:"auth"`
	Status        string `json:"status"`
	Authenticated bool   `json:"authenticated"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`
}

// hasAuthorizationHeader reports whether the server carries a static
// Authorization header.
func hasAuthorizationHeader(headers map[string]string) bool {
	for key := range headers {
		if strings.EqualFold(key, "Authorization") {
			return true
		}
	}
	return false
}

// MCPRowFor derives the sign-in state of one server. It never reads a token
// value into the row.
func MCPRowFor(server mcp.Server, store *mcp.TokenStore, now time.Time) MCPServerRow {
	row := MCPServerRow{Name: server.Name, Type: server.Type, Disabled: server.Disabled}
	if server.Stdio() {
		row.Type = "stdio"
		endpoint := server.Command
		if len(server.Args) > 0 {
			endpoint += " " + strings.Join(server.Args, " ")
		}
		row.Endpoint = endpoint
		row.Auth = "none"
		row.Status = "none"
		return row
	}

	row.Type = "http"
	row.Endpoint = server.URL
	row.Auth = "none"
	row.Status = "none"

	if ts, err := store.Load(server.Name); err == nil && strings.TrimSpace(ts.AccessToken) != "" {
		row.Auth = "oauth"
		switch {
		case !ts.ExpiresAt.IsZero() && now.After(ts.ExpiresAt):
			row.Status = "expired"
		default:
			row.Status = "authenticated"
			row.Authenticated = true
			if !ts.ExpiresAt.IsZero() {
				row.ExpiresAt = ts.ExpiresAt.UTC().Format(time.RFC3339)
			}
		}
		return row
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		row.Auth = "oauth"
		row.Status = "unreadable"
		return row
	}

	if hasAuthorizationHeader(server.Headers) {
		row.Auth = "static_header"
		row.Status = "static_header"
		return row
	}
	if server.OAuth != nil {
		row.Auth = "oauth"
		row.Status = "not_authenticated"
		return row
	}
	return row
}

// mcpAuthText renders the AUTH column of a row.
func mcpAuthText(row MCPServerRow) string {
	switch row.Status {
	case "authenticated":
		if row.ExpiresAt != "" {
			return "authenticated (expires " + row.ExpiresAt + ")"
		}
		return "authenticated"
	case "expired":
		return "expired"
	case "not_authenticated":
		return "not authenticated"
	case "static_header":
		return "static header"
	case "unreadable":
		return "unreadable sign-in"
	default:
		return "none"
	}
}

// mcpCommandOptions are the interactive seams of the mcp command. The
// command line installs the real browser and the terminal paste prompt; a
// test installs its own.
type mcpCommandOptions struct {
	openBrowser func(url string) error
	pasteCode   func(out io.Writer, in io.Reader) func(authURL string) (string, error)
}

// RunMCPCommand runs the mcp subcommand: list, add, auth or logout.
func RunMCPCommand(out io.Writer, in io.Reader, workDir string, args []string, jsonOut bool) error {
	return runMCPCommand(out, in, workDir, args, jsonOut, mcpCommandOptions{
		openBrowser: mcp.OpenBrowser,
		pasteCode:   terminalPasteCode,
	})
}

// terminalPasteCode prints the authorization URL and reads the pasted
// redirect URL or code from the terminal.
func terminalPasteCode(out io.Writer, in io.Reader) func(authURL string) (string, error) {
	return func(authURL string) (string, error) {
		if _, err := fmt.Fprintf(out, "Open this URL in your browser to sign in:\n\n  %s\n\nThen paste the redirect URL or code here: ", authURL); err != nil {
			return "", err
		}
		line, readErr := bufio.NewReader(in).ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", fmt.Errorf("read the pasted code: %w", readErr)
		}
		return line, nil
	}
}

// runMCPCommand runs the mcp subcommand with the given interactive seams.
func runMCPCommand(out io.Writer, in io.Reader, workDir string, args []string, jsonOut bool, cmdOpts mcpCommandOptions) error {
	paths, err := config.ResolvePaths(workDir)
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	if len(args) == 0 {
		return mcpUsage("benett mcp list | add <name> <url> | auth <name> | logout <name>")
	}
	verb, rest := args[0], args[1:]

	if verb != "list" && jsonOut {
		return mcpUsage("--json is only for the mcp list command")
	}

	trusted := trust.NewStore(paths.UserDir).IsTrusted(paths.WorkDir)
	store := mcp.NewTokenStore(paths.MCPAuthDir())

	switch verb {
	case "list":
		if len(rest) != 0 {
			return mcpUsage("list takes no arguments")
		}
		servers, warnings, err := LoadMCPServers(paths, trusted)
		if err != nil {
			return err
		}
		now := time.Now()
		rows := make([]MCPServerRow, 0, len(servers))
		for _, server := range servers {
			rows = append(rows, MCPRowFor(server, store, now))
		}
		if jsonOut {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(rows); err != nil {
				return fmt.Errorf("write the MCP servers as JSON: %w", err)
			}
			return nil
		}
		for _, warning := range warnings {
			if _, err := fmt.Fprintf(out, "warning: %v\n", warning); err != nil {
				return err
			}
		}
		if len(rows) == 0 {
			_, err := fmt.Fprintln(out, "no MCP servers")
			return err
		}
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintln(w, "NAME\tTYPE\tURL/CMD\tAUTH"); err != nil {
			return err
		}
		for _, row := range rows {
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
				singleLine(row.Name),
				row.Type,
				singleLine(row.Endpoint),
				mcpAuthText(row),
			); err != nil {
				return err
			}
		}
		if err := w.Flush(); err != nil {
			return fmt.Errorf("write the MCP servers: %w", err)
		}
		return nil

	case "add":
		if len(rest) != 2 {
			return mcpUsage("benett mcp add <name> <url>")
		}
		name, rawURL := rest[0], rest[1]
		// The token store encodes any server name safely, so a slash or
		// another character is not a path escape; only a blank name is
		// not a server.
		if strings.TrimSpace(name) == "" {
			return mcpUsage("no server name")
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return mcpUsage("the url %q is not an http or https URL", rawURL)
		}
		path := paths.UserMCPServersFile()
		if err := addMCPServer(path, name, rawURL); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "added %s\n", name)
		return err

	case "auth":
		if len(rest) != 1 {
			return mcpUsage("benett mcp auth <name>")
		}
		name := rest[0]
		servers, _, err := LoadMCPServers(paths, trusted)
		if err != nil {
			return err
		}
		var target *mcp.Server
		for i := range servers {
			if servers[i].Name == name {
				target = &servers[i]
				break
			}
		}
		if target == nil {
			return fmt.Errorf("the MCP server %q is not configured", name)
		}
		if target.Stdio() {
			return fmt.Errorf("the MCP server %q is a stdio server: only HTTP servers support OAuth sign-in", name)
		}
		paste := func(authURL string) (string, error) { return "", fmt.Errorf("no paste prompt") }
		if cmdOpts.pasteCode != nil {
			paste = cmdOpts.pasteCode(out, in)
		}
		openBrowser := cmdOpts.openBrowser
		if openBrowser == nil {
			openBrowser = mcp.OpenBrowser
		}
		ts, err := mcp.Authorize(context.Background(), store, *target, mcp.AuthorizeOptions{
			OpenBrowser: openBrowser,
			PasteCode:   paste,
		})
		if err != nil {
			return err
		}
		if ts.ExpiresAt.IsZero() {
			_, err = fmt.Fprintf(out, "authenticated %s (expires unknown)\n", name)
			return err
		}
		_, err = fmt.Fprintf(out, "authenticated %s (expires %s)\n", name, ts.ExpiresAt.UTC().Format(time.RFC3339))
		return err

	case "logout":
		if len(rest) != 1 {
			return mcpUsage("benett mcp logout <name>")
		}
		name := rest[0]
		if strings.TrimSpace(name) == "" {
			return mcpUsage("no server name")
		}
		if err := store.Delete(name); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "logged out %s\n", name)
		return err

	default:
		return mcpUsage("unknown mcp command %q (want list, add, auth or logout)", verb)
	}
}

// addMCPServer adds one HTTP server to the user .mcp.json.
//
// The file is read as a generic object so the other servers and unknown
// fields are preserved, the new entry is added, and the file is replaced
// atomically with mode 0600: the file may hold environment variables of a
// stdio server.
func addMCPServer(path, name, rawURL string) error {
	doc, err := readMCPServersDoc(path)
	if err != nil {
		return err
	}

	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		if existing, exists := doc["mcpServers"]; exists && existing != nil {
			return fmt.Errorf("the MCP servers %s: mcpServers must be an object", path)
		}
		servers = map[string]any{}
		doc["mcpServers"] = servers
	}
	if existing, exists := servers[name]; exists && existing != nil {
		return fmt.Errorf("the MCP server %q already exists in %s", name, path)
	}
	servers[name] = map[string]any{"type": "http", "url": rawURL}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create the MCP servers directory: %w", err)
	}
	if err := atomicfile.WriteJSON(path, doc, 0o600); err != nil {
		return fmt.Errorf("write the MCP servers %s: %w", path, err)
	}
	return nil
}

// readMCPServersDoc reads an .mcp.json as a generic object. A missing or
// empty file is an empty object.
func readMCPServersDoc(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("read the MCP servers %s: %w", path, err)
	}
	data = frontmatter.TrimByteOrderMark(data)
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse the MCP servers %s: %w", path, err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}
