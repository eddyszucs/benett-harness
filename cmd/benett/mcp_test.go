package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsMCPCommand(t *testing.T) {
	tests := []struct {
		name       string
		positional []string
		printMode  bool
		want       bool
	}{
		{name: "mcp list", positional: []string{"mcp", "list"}, want: true},
		{name: "mcp alone", positional: []string{"mcp"}, want: true},
		{name: "with --print it is a task", positional: []string{"mcp", "list"}, printMode: true, want: false},
		{name: "another task", positional: []string{"write the file"}, want: false},
		{name: "no positional arguments", positional: nil, want: false},
		{name: "a different case is a task", positional: []string{"MCP", "list"}, want: false},
		{name: "sessions is not mcp", positional: []string{"sessions"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isMCPCommand(tt.positional, tt.printMode); got != tt.want {
				t.Errorf("isMCPCommand(%v, %v) = %v, want %v",
					tt.positional, tt.printMode, got, tt.want)
			}
		})
	}
}

func TestMCPCommandLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENETT_PROFILE", "")

	t.Run("list on an empty home", func(t *testing.T) {
		code, stdout, stderr := runMainInput(t, "", "mcp", "list")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if stdout != "no MCP servers\n" {
			t.Errorf("stdout = %q, want %q", stdout, "no MCP servers\n")
		}
	})

	t.Run("list --json on an empty home", func(t *testing.T) {
		code, stdout, stderr := runMainInput(t, "", "--json", "mcp", "list")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		var rows []any
		if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
		}
		if len(rows) != 0 {
			t.Errorf("the JSON list = %v, want empty", rows)
		}
	})

	t.Run("add writes the user .mcp.json and list shows it", func(t *testing.T) {
		code, stdout, stderr := runMainInput(t, "", "mcp", "add", "docs", "https://docs.example/mcp")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if stdout != "added docs\n" {
			t.Errorf("stdout = %q, want %q", stdout, "added docs\n")
		}
		data, err := os.ReadFile(filepath.Join(home, ".benett", ".mcp.json"))
		if err != nil {
			t.Fatalf("read the user MCP servers: %v", err)
		}
		var doc struct {
			MCPServers map[string]struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("decode the user MCP servers: %v\n%s", err, data)
		}
		if doc.MCPServers["docs"].Type != "http" || doc.MCPServers["docs"].URL != "https://docs.example/mcp" {
			t.Errorf("the added server = %+v", doc.MCPServers["docs"])
		}

		code, stdout, stderr = runMainInput(t, "", "mcp", "list")
		if code != 0 {
			t.Fatalf("list exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		for _, want := range []string{"docs", "http", "https://docs.example/mcp", "none"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("the list does not contain %q:\n%s", want, stdout)
			}
		}

		code, stdout, stderr = runMainInput(t, "", "--json", "mcp", "list")
		if code != 0 {
			t.Fatalf("list --json exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
			t.Fatalf("decode the JSON list: %v\n%s", err, stdout)
		}
		if len(rows) != 1 || rows[0]["name"] != "docs" || rows[0]["type"] != "http" ||
			rows[0]["endpoint"] != "https://docs.example/mcp" || rows[0]["auth"] != "none" {
			t.Errorf("the JSON list = %v", rows)
		}
	})

	t.Run("logout is idempotent", func(t *testing.T) {
		code, stdout, stderr := runMainInput(t, "", "mcp", "logout", "docs")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if stdout != "logged out docs\n" {
			t.Errorf("stdout = %q, want %q", stdout, "logged out docs\n")
		}
	})

	t.Run("usage errors exit 2", func(t *testing.T) {
		cases := []struct {
			name       string
			args       []string
			wantStderr string
		}{
			{name: "no verb", args: []string{"mcp"}, wantStderr: "usage: benett mcp"},
			{name: "unknown verb", args: []string{"mcp", "nosuch"}, wantStderr: "unknown mcp command"},
			{name: "add without url", args: []string{"mcp", "add", "docs"}, wantStderr: "usage: benett mcp add"},
			{name: "auth without name", args: []string{"mcp", "auth"}, wantStderr: "usage: benett mcp auth"},
			{name: "json with auth", args: []string{"--json", "mcp", "auth", "docs"}, wantStderr: "--json is only for the mcp list command"},
			{name: "format with mcp", args: []string{"--format", "json", "mcp", "list"}, wantStderr: "--format is only for --print"},
			{name: "sessions flag with mcp", args: []string{"--all", "mcp", "list"}, wantStderr: "not for the mcp command"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				code, _, stderr := runMainInput(t, "", tc.args...)
				if code != 2 {
					t.Fatalf("exit code = %d, want 2 (stderr %q)", code, stderr)
				}
				if !strings.Contains(stderr, tc.wantStderr) {
					t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantStderr)
				}
			})
		}
	})

	t.Run("operational errors exit 1", func(t *testing.T) {
		code, _, stderr := runMainInput(t, "", "mcp", "auth", "missing")
		if code != 1 {
			t.Fatalf("exit code = %d, want 1 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stderr, "not configured") {
			t.Errorf("stderr = %q, want it to say the server is not configured", stderr)
		}
	})
}
