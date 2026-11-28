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
