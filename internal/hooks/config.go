package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// FileName is the name of the file the hooks of a directory live in.
const FileName = "hooks.json"

// Config is the parsed content of a hooks.json.
type Config struct {
	// Hooks are the commands of the file.
	Hooks []Hook
	// Warnings are the entries that could not be read. A broken entry
	// does not take the file down: the other hooks still run.
	Warnings []error
}

// file is the shape of a hooks.json.
type file struct {
	Hooks map[string][]entry `json:"hooks"`
}

// entry is one command of an event.
type entry struct {
	// Matcher selects the calls the command runs for.
	Matcher string `json:"matcher"`
	// Command is the command line the command runs.
	Command string `json:"command"`
	// MCP is the "server/tool" name of an MCP tool to call instead of a
	// command.
	MCP string `json:"mcp"`
	// Async runs the hook in the background on a non-blocking event.
	Async bool `json:"async"`
	// Timeout is the number of seconds the command may run. It is an
	// extension: a file without it uses the default of the executor.
	Timeout int `json:"timeout"`
}

// Load reads the hooks of one file.
//
// A missing file is not an error: a session without hooks is the normal
// case. A file that cannot be read or parsed is an error, and the caller
// reports it and carries on: a broken hooks.json must not take the session
// down.
//
// The source says who wrote the hooks, and the plugin is the name of the
// plugin they come from. It is empty for the hooks of the user and of the
// project.
func Load(path string, source Source, plugin string) (Config, error) {
	var cfg Config

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read hooks %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return cfg, nil
	}

	var parsed file
	if err := json.Unmarshal(trimByteOrderMark(data), &parsed); err != nil {
		return cfg, fmt.Errorf("parse hooks %s: %w", path, err)
	}

	for name, entries := range parsed.Hooks {
		event := Event(name)
		if !knownEvent(event) {
			cfg.Warnings = append(cfg.Warnings, fmt.Errorf("the hooks of %s name the unknown event %q", path, name))
			continue
		}
		for i, item := range entries {
			command := strings.TrimSpace(item.Command)
			mcpTool := strings.TrimSpace(item.MCP)
			switch {
			case command != "" && mcpTool != "":
				cfg.Warnings = append(cfg.Warnings, fmt.Errorf(
					"the %s hook %d of %s has both a command and an mcp tool: use one handler", name, i, path))
				continue
			case command == "" && mcpTool == "":
				cfg.Warnings = append(cfg.Warnings, fmt.Errorf("the %s hook %d of %s has no command", name, i, path))
				continue
			}
			cfg.Hooks = append(cfg.Hooks, Hook{
				Event:   event,
				Matcher: item.Matcher,
				Command: command,
				MCP:     mcpTool,
				Async:   item.Async,
				Timeout: time.Duration(item.Timeout) * time.Second,
				Source:  source,
				Plugin:  plugin,
				Path:    path,
			})
		}
	}

	// The events of a file are read from a map, so their order is the
	// order of the map and it changes from run to run. The hooks are
	// sorted, because the first hook that refuses a call is the one the
	// model reads, and a refusal that depends on the order of a map is
	// not a fact.
	sort.SliceStable(cfg.Hooks, func(i, j int) bool {
		if cfg.Hooks[i].Event != cfg.Hooks[j].Event {
			return cfg.Hooks[i].Event < cfg.Hooks[j].Event
		}
		if cfg.Hooks[i].Matcher != cfg.Hooks[j].Matcher {
			return cfg.Hooks[i].Matcher < cfg.Hooks[j].Matcher
		}
		if cfg.Hooks[i].Command != cfg.Hooks[j].Command {
			return cfg.Hooks[i].Command < cfg.Hooks[j].Command
		}
		return cfg.Hooks[i].MCP < cfg.Hooks[j].MCP
	})

	return cfg, nil
}

// LoadDir reads the hooks of a directory.
//
// The hooks live in the hooks.json of the directory. A directory without
// the file has no hooks.
func LoadDir(dir string, source Source, plugin string) (Config, error) {
	return Load(filepath.Join(dir, FileName), source, plugin)
}

// knownEvent reports whether the harness knows the event.
func knownEvent(event Event) bool {
	for _, known := range Events() {
		if event == known {
			return true
		}
	}
	return false
}

// trimByteOrderMark removes the byte order mark of a file.
//
// An editor on Windows writes one without asking, and the JSON parser
// refuses a file that starts with it. The mark says how the file is
// encoded, not what it holds, so it is skipped.
func trimByteOrderMark(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}
