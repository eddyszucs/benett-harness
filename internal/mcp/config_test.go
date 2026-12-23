package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeServers writes a file of MCP servers into a directory.
func writeServers(t *testing.T, dir, content string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadReadsTheServersOfBothRoots(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeServers(t, project, `{
		"mcpServers": {
			"filesystem": {"command": "node", "args": ["server.js"], "env": {"ROOT": "/tmp"}}
		}
	}`)
	writeServers(t, user, `{
		"mcpServers": {
			"remote": {"type": "http", "url": "https://example.com/mcp"}
		}
	}`)

	servers, warnings, err := Load(project, user)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("the warnings = %v, want none", warnings)
	}

	if len(servers) != 2 {
		t.Fatalf("the servers = %v, want two", servers)
	}

	// The servers are sorted by name.
	if servers[0].Name != "filesystem" || servers[1].Name != "remote" {
		t.Fatalf("the servers = %v, want them sorted by name", servers)
	}

	if servers[0].Command != "node" {
		t.Errorf("the command = %q, want %q", servers[0].Command, "node")
	}
	if len(servers[0].Args) != 1 || servers[0].Args[0] != "server.js" {
		t.Errorf("the arguments = %v, want [server.js]", servers[0].Args)
	}
	if servers[0].Env["ROOT"] != "/tmp" {
		t.Errorf("the environment = %v, want the ROOT of the server", servers[0].Env)
	}
	if !servers[0].Stdio() {
		t.Error("the server is not a stdio server")
	}
	if servers[1].URL != "https://example.com/mcp" {
		t.Errorf("the url = %q, want %q", servers[1].URL, "https://example.com/mcp")
	}
	if servers[1].Stdio() {
		t.Error("the server is a stdio server, want an http one")
	}
}

func TestLoadPrefersTheProjectServer(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeServers(t, project, `{"mcpServers": {"one": {"command": "project"}}}`)
	writeServers(t, user, `{"mcpServers": {"one": {"command": "user"}}}`)

	servers, _, err := Load(project, user)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(servers) != 1 {
		t.Fatalf("the servers = %v, want one", servers)
	}
	if servers[0].Command != "project" {
		t.Errorf("the command = %q, want %q", servers[0].Command, "project")
	}
	if servers[0].User {
		t.Error("the server of the project is marked as one of the user")
	}
}

func TestLoadReportsABrokenFileAndKeepsTheOthers(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeServers(t, project, `{"mcpServers": {"one": {"command": "node"}}}`)
	writeServers(t, user, `{"mcpServers": `)

	servers, warnings, err := Load(project, user)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(servers) != 1 {
		t.Fatalf("the servers = %v, want the one of the project", servers)
	}
	if len(warnings) != 1 {
		t.Fatalf("the warnings = %v, want one", warnings)
	}
	if !strings.Contains(warnings[0].Error(), FileName) {
		t.Errorf("the warning = %q, want it to name the file", warnings[0])
	}
}

func TestLoadWithoutAnyServer(t *testing.T) {
	servers, warnings, err := Load(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(servers) != 0 {
		t.Errorf("the servers = %v, want none", servers)
	}
	if len(warnings) != 0 {
		t.Errorf("the warnings = %v, want none", warnings)
	}
}

func TestParseRejectsAServerThatCannotBeUsed(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "no name",
			content: `{"mcpServers": {"": {"command": "node"}}}`,
			want:    "no name",
		},
		{
			name:    "an unknown type",
			content: `{"mcpServers": {"one": {"type": "carrier-pigeon"}}}`,
			want:    "unknown type",
		},
		{
			name:    "a stdio server without a command",
			content: `{"mcpServers": {"one": {"args": ["x"]}}}`,
			want:    "no command",
		},
		{
			name:    "an http server without an url",
			content: `{"mcpServers": {"one": {"type": "http"}}}`,
			want:    "no url",
		},
		{
			name:    "a file that is not json",
			content: `not json at all`,
			want:    "parse",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse("mcp.json", []byte(tt.content))
			if err == nil {
				t.Fatal("parse returned no error, want one")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("the error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestParseReadsADisabledServer(t *testing.T) {
	servers, err := parse("mcp.json", []byte(`{"mcpServers": {"one": {"command": "node", "disabled": true}}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("the servers = %v, want one", servers)
	}
	if !servers[0].Disabled {
		t.Error("the server is not marked as disabled")
	}
}

func TestParseReadsAlwaysLoad(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{
			name:    "always_load true",
			content: `{"mcpServers": {"one": {"command": "node", "always_load": true}}}`,
			want:    true,
		},
		{
			name:    "always_load false",
			content: `{"mcpServers": {"one": {"command": "node", "always_load": false}}}`,
			want:    false,
		},
		{
			name:    "always_load absent",
			content: `{"mcpServers": {"one": {"command": "node"}}}`,
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			servers, err := parse("mcp.json", []byte(tt.content))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(servers) != 1 {
				t.Fatalf("the servers = %v, want one", servers)
			}
			if servers[0].AlwaysLoad != tt.want {
				t.Errorf("AlwaysLoad = %v, want %v", servers[0].AlwaysLoad, tt.want)
			}
		})
	}
}

func TestServerStdio(t *testing.T) {
	tests := []struct {
		name string
		typ  string
		want bool
	}{
		{name: "no type at all", typ: "", want: true},
		{name: "the stdio type", typ: "stdio", want: true},
		{name: "the http type", typ: "http", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Server{Type: tt.typ}).Stdio(); got != tt.want {
				t.Errorf("Stdio() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoadReportsAFileItCannotRead(t *testing.T) {
	project := t.TempDir()

	// A directory named like the file of the servers cannot be read as a
	// file: the file is reported and the other servers are still loaded.
	if err := os.MkdirAll(filepath.Join(project, FileName), 0o755); err != nil {
		t.Fatal(err)
	}

	servers, warnings, err := Load(project, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(servers) != 0 {
		t.Errorf("the servers = %v, want none", servers)
	}
	if len(warnings) != 1 {
		t.Fatalf("the warnings = %v, want one", warnings)
	}
	if !strings.Contains(warnings[0].Error(), FileName) {
		t.Errorf("the warning = %q, want it to name the file", warnings[0])
	}
}

func TestLoadWithoutARoot(t *testing.T) {
	// A session without a user directory and without a project directory
	// has no server, and it is not a failure.
	servers, warnings, err := Load("", "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(servers) != 0 {
		t.Errorf("the servers = %v, want none", servers)
	}
	if len(warnings) != 0 {
		t.Errorf("the warnings = %v, want none", warnings)
	}
}

// TestLoadDoesNotMarkTheServersOfTheUser documents the current behavior:
// the User flag of a server is never set, not even for a server that comes
// from the user directory.
//
// The field is documented as "reports whether the server comes from the
// user directory", so this is a defect: the loader knows which root it
// read the file from and does not say it. The test names the defect
// instead of hiding it, and it fails when the loader is fixed.
func TestLoadMarksTheServersOfTheUser(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeServers(t, user, `{"mcpServers": {"remote": {"type": "http", "url": "https://example.com/mcp"}}}`)
	writeServers(t, project, `{"mcpServers": {"local": {"command": "helper"}}}`)

	servers, _, err := Load(project, user)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("the servers = %v, want two", servers)
	}

	for _, server := range servers {
		switch server.Name {
		case "remote":
			if !server.User {
				t.Error("the server of the user is not marked as one of the user")
			}
		case "local":
			if server.User {
				t.Error("the server of the project is marked as one of the user")
			}
		}
	}
}
