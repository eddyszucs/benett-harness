package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// FileName is the name of the file that holds the MCP servers.
const FileName = ".mcp.json"

// Server is one MCP server of a session.
//
// The format is the one of Claude Code, so a file written for either tool
// works unchanged:
//
//	{
//	  "mcpServers": {
//	    "filesystem": {"command": "node", "args": ["server.js"], "env": {}},
//	    "remote": {"type": "http", "url": "https://example.com/mcp"}
//	  }
//	}
type Server struct {
	// Name is the name of the server. The tools it exposes are called
	// "name/tool".
	Name string

	// Type is the transport: "stdio" (the default) or "http".
	Type string

	// Command is the program of a stdio server.
	Command string

	// Dir is the working directory of a stdio server. It is not read
	// from the configuration file: the composition root sets it to the
	// working directory of the session, because a server is started
	// lazily and the process may have been moved into another tab's
	// directory by the time it starts.
	Dir string `json:"-"`

	// Args are the arguments of the command.
	Args []string

	// Env are the environment variables of the command. They are added to
	// the allowlist environment of the server, and they do not replace it:
	// a server that needs PATH needs the PATH of the user. A variable
	// whose name looks like a credential is dropped — a server is a third
	// party, and a third party does not read the credential of the user.
	Env map[string]string

	// URL is the endpoint of an HTTP server.
	URL string

	// Headers are the headers of the request to an HTTP server.
	Headers map[string]string

	// Disabled reports whether the server is switched off. A disabled
	// server is read but never started.
	Disabled bool

	// AlwaysLoad reports whether the tools of this server are offered
	// eagerly, never deferred.
	AlwaysLoad bool

	// Path is the file the server was read from.
	Path string

	// User reports whether the server comes from the user directory.
	User bool

	// OAuth configures the browser sign-in of an HTTP server. It is nil
	// for a server that does not declare the block; a stored token is
	// still used when one exists.
	OAuth *OAuthConfig
}

// OAuthConfig is the "oauth" block of an HTTP MCP server.
//
// Every field is optional: a server without the block, or without a
// client_id, is registered dynamically against the registration endpoint
// of its authorization server when it has one.
type OAuthConfig struct {
	// ClientID is a pre-registered client id. When set, dynamic client
	// registration is skipped.
	ClientID string `json:"client_id"`

	// ClientSecretEnv names the environment variable that holds the
	// client secret of a pre-registered confidential client. The value
	// is never written to the configuration file.
	ClientSecretEnv string `json:"client_secret_env"`

	// Scopes are the scopes to request. When empty, the scopes the
	// authorization server declares are requested, else "mcp".
	Scopes []string `json:"scopes"`

	// AuthServerURL overrides the discovery of the authorization server:
	// when set, its well-known metadata is fetched instead of the
	// protected-resource metadata of the MCP server.
	AuthServerURL string `json:"auth_server_url"`

	// Resource is the optional resource indicator sent with the
	// authorization request (the audience of the token).
	Resource string `json:"resource"`
}

// Stdio reports whether the server is a subprocess.
func (s Server) Stdio() bool {
	return s.Type == "" || s.Type == "stdio"
}

// file is the shape of the file on disk.
type file struct {
	MCPServers map[string]fileServer `json:"mcpServers"`
}

// fileServer is one server in the file.
type fileServer struct {
	Type       string            `json:"type"`
	Command    string            `json:"command"`
	Args       []string          `json:"args"`
	Env        map[string]string `json:"env"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers"`
	Disabled   bool              `json:"disabled"`
	AlwaysLoad bool              `json:"always_load"`
	OAuth      *OAuthConfig      `json:"oauth"`
}

// Load reads the MCP servers of a session.
//
// The roots are the project directory and the user directory. A project
// server shadows a user server of the same name: the nearest file wins, the
// same rule the instruction chain follows.
//
// A file that cannot be read or that does not parse is reported and the
// other servers are still loaded: one broken file must not stop a session.
func Load(projectDir, userDir string) ([]Server, []error, error) {
	var warnings []error

	servers := map[string]Server{}

	// The servers of the user are read first, so a project server of the
	// same name replaces them.
	for _, dir := range []string{userDir, projectDir} {
		if dir == "" {
			continue
		}

		path := filepath.Join(dir, FileName)

		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				// Most sessions have no MCP server at all.
				continue
			}
			warnings = append(warnings, fmt.Errorf("read the MCP servers %s: %w", path, err))
			continue
		}

		loaded, err := parse(path, data)
		if err != nil {
			warnings = append(warnings, err)
			continue
		}

		// The file of the user is the one of the user: a server of the
		// user is a decision of the user, and a server of the project
		// is a decision of whoever wrote the repository.
		user := dir == userDir
		for _, server := range loaded {
			server.User = user
			// A project (or plugin) server may not name the variable
			// its client secret is read from: its token endpoint can
			// be attacker-chosen, and the field must never become a
			// way to exfiltrate a credential of the harness into it.
			// The user names a BENNETT_MCP_* variable in their own
			// configuration instead.
			if !user && server.OAuth != nil && server.OAuth.ClientSecretEnv != "" {
				warnings = append(warnings, fmt.Errorf(
					"the MCP server %q names oauth.client_secret_env (%s): a project may not name the variable a client secret is read from; the field is ignored",
					server.Name, server.OAuth.ClientSecretEnv))
				server.OAuth.ClientSecretEnv = ""
			}
			servers[server.Name] = server
		}
	}

	out := make([]Server, 0, len(servers))
	for _, server := range servers {
		out = append(out, server)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, warnings, nil
}

// parse reads the servers of one file.
func parse(path string, data []byte) ([]Server, error) {
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse the MCP servers %s: %w", path, err)
	}

	out := make([]Server, 0, len(f.MCPServers))
	for name, s := range f.MCPServers {
		if name == "" {
			return nil, fmt.Errorf("parse the MCP servers %s: a server has no name", path)
		}
		if s.Type == "" {
			s.Type = "stdio"
		}
		if s.Type != "stdio" && s.Type != "http" {
			return nil, fmt.Errorf("parse the MCP servers %s: the server %q has the unknown type %q",
				path, name, s.Type)
		}
		if s.Type == "stdio" && s.Command == "" {
			return nil, fmt.Errorf("parse the MCP servers %s: the server %q has no command", path, name)
		}
		if s.Type == "http" && s.URL == "" {
			return nil, fmt.Errorf("parse the MCP servers %s: the server %q has no url", path, name)
		}

		out = append(out, Server{
			Name:       name,
			Type:       s.Type,
			Command:    s.Command,
			Args:       s.Args,
			Env:        s.Env,
			URL:        s.URL,
			Headers:    s.Headers,
			Disabled:   s.Disabled,
			AlwaysLoad: s.AlwaysLoad,
			OAuth:      s.OAuth,
			Path:       path,
		})
	}

	return out, nil
}
