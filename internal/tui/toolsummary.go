package tui

// The one-line summary of a tool call's arguments: what the call
// is about (a path, a command, a count) without dumping bodies,
// patches or prompts into the conversation.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/patchparse"
)

// renderArgs renders the argument summary of a tool call: muted text,
// except a double-quoted span, which keeps its quotes and takes the quote
// color.
func (c *conversation) renderArgs(text string) string {
	var b strings.Builder
	rest := text
	for len(rest) > 0 {
		start := strings.IndexByte(rest, '"')
		if start < 0 {
			b.WriteString(c.theme.dim.Render(rest))
			break
		}
		if start > 0 {
			b.WriteString(c.theme.dim.Render(rest[:start]))
		}
		after := rest[start+1:]
		end := strings.IndexByte(after, '"')
		if end < 0 {
			b.WriteString(c.theme.dim.Render(rest[start:]))
			break
		}
		b.WriteString(c.theme.quote.Render(rest[start : start+end+2]))
		rest = after[end+1:]
	}
	return b.String()
}

// summarizeArgs returns the one primary display value of a tool call's
// arguments.
//
// The line of a tool call shows what the call is about, not the whole
// argument object: a patch, a file body or a prompt would flood the
// conversation.
func summarizeArgs(name string, args map[string]any) string {
	return summarizeArgsIn("", name, args)
}

// summarizeArgsIn is summarizeArgs with the working directory of the
// session: paths under it are shown relative to it.
func summarizeArgsIn(workDir, name string, args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	rel := func(path string) string { return relativePath(workDir, path) }

	switch name {
	case "read_file", "write_file", "edit_file":
		return rel(scalarText(args, "path"))
	case "read_files":
		paths := scalarList(args, "paths", "files")
		for i, path := range paths {
			paths[i] = rel(path)
		}
		return strings.Join(paths, ", ")
	case "apply_patch":
		paths := patchparse.Paths(scalarText(args, "patch"))
		first := ""
		if len(paths) > 0 {
			first = paths[0]
		}
		return rel(first)
	case "grep":
		summary := `"` + scalarText(args, "pattern") + `"`
		if path := scalarText(args, "path"); path != "" && path != "." {
			if shown := rel(path); shown != "" && shown != "." {
				summary += " in " + shown
			}
		}
		return summary
	case "glob":
		return rel(scalarText(args, "pattern"))
	case "ls":
		if path := scalarText(args, "path"); path != "." {
			if shown := rel(path); shown != "." {
				return shown
			}
			return ""
		}
		return ""
	case "shell":
		return strings.Join(strings.Fields(scalarText(args, "command")), " ")
	case "web_fetch":
		return scalarText(args, "url")
	case "web_search":
		return `"` + scalarText(args, "query") + `"`
	case "todo":
		return plural(todoItemCount(args), "task")
	case "task", "agent_spawn":
		if desc := scalarText(args, "description"); desc != "" {
			return desc
		}
		if sub := scalarText(args, "subagent_type"); sub != "" {
			return sub
		}
		return scalarText(args, "name")
	case "memory_read", "memory_write":
		return scalarText(args, "section")
	case "plan", "factory_step", "factory_show", "factory_brief":
		return scalarText(args, "name")
	}

	preferred := []string{"path", "file_path", "file", "filename", "command", "cmd", "url", "pattern", "query"}
	for _, key := range preferred {
		if isDumpArg(key) {
			continue
		}
		if value, ok := args[key]; ok {
			if text, ok := scalarArg(value); ok {
				return text
			}
		}
	}

	keys := make([]string, 0, len(args))
	for key := range args {
		if !isDumpArg(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if text, ok := scalarArg(args[key]); ok {
			return text
		}
	}
	return ""
}

// relativePath shows a path under the working directory relative to it,
// with forward slashes. A relative path, or a path outside the directory,
// stays as it was written.
func relativePath(workDir, path string) string {
	if workDir == "" || path == "" || !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(workDir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.ToSlash(rel)
}

// isDumpArg reports whether an argument holds a body that must never be
// shown in the one-line form of a tool call.
func isDumpArg(key string) bool {
	switch key {
	case "content", "patch", "prompt", "todos":
		return true
	default:
		return false
	}
}

// scalarArg renders one scalar argument. Maps, slices and nil are not
// scalars.
func scalarArg(value any) (string, bool) {
	switch v := value.(type) {
	case nil:
		return "", false
	case string:
		return v, true
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprintf("%v", v), true
	default:
		return "", false
	}
}

// scalarText returns the scalar argument of a key, or "".
func scalarText(args map[string]any, key string) string {
	text, _ := scalarArg(args[key])
	return text
}

// scalarList returns the items of the first list argument under keys,
// each rendered as a scalar.
func scalarList(args map[string]any, keys ...string) []string {
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch items := value.(type) {
		case []any:
			out := make([]string, 0, len(items))
			for _, item := range items {
				if text, ok := scalarArg(item); ok {
					out = append(out, text)
				}
			}
			return out
		case []string:
			return append([]string(nil), items...)
		case string:
			if items != "" {
				return []string{items}
			}
		}
	}
	return nil
}

// todoItemCount returns the length of the todo list argument.
func todoItemCount(args map[string]any) int {
	switch items := args["todos"].(type) {
	case []any:
		return len(items)
	case []map[string]any:
		return len(items)
	case []string:
		return len(items)
	default:
		return 0
	}
}
