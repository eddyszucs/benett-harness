// The sessions command: the session library from the command line.
//
// It is the same store the interactive session uses, so a name given here
// is the name the picker shows, an archive here hides the session in the
// picker, and a delete here removes it for good.

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// ErrSessionsUsage marks a usage error of the sessions command: the
// arguments are wrong and the caller exits with status 2. Operational
// failures (a live session that cannot be deleted, an unknown name) do not
// wrap it and exit with status 1.
var ErrSessionsUsage = errors.New("usage")

// sessionsUsage builds a usage error of the sessions command.
func sessionsUsage(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrSessionsUsage, fmt.Sprintf(format, args...))
}

// SessionsOptions configures RunSessions: the flags that belong to the
// sessions command.
type SessionsOptions struct {
	// IncludeArchived is the --all flag: include archived sessions in a
	// listing.
	IncludeArchived bool

	// JSON is the --json flag: print a listing or an entry as JSON, the
	// fork result as a JSON object, or the export as JSON instead of
	// Markdown.
	JSON bool

	// Out is the --out flag: with export, the file to write the export
	// to instead of stdout.
	Out string

	// NoTools is the --no-tools flag: with export, leave out tool calls
	// and their results and keep only the conversation.
	NoTools bool

	// CodeOnly is the --code-only flag: with rewind, restore the files
	// and leave the conversation as it is.
	CodeOnly bool

	// ConversationOnly is the --conversation-only flag: with rewind, roll
	// back the conversation and leave the files as they are.
	ConversationOnly bool
}

// RunSessions runs the sessions subcommand: listing and searching the
// library, renaming, archiving, pinning, deleting and forking sessions,
// exporting and importing one, and showing one session entry.
//
// workDir is the working directory the command was started in; the user
// library lives at ~/.benett/sessions and does not depend on it, but the
// paths are resolved the same way as a session's, and an imported session
// falls back to it when the workdir recorded in the export does not exist.
func RunSessions(out io.Writer, workDir string, args []string, opts SessionsOptions) error {
	paths, err := config.ResolvePaths(workDir)
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	store := session.NewStore(paths.SessionsDir())

	command := "list"
	rest := args
	if len(args) > 0 {
		command = args[0]
		rest = args[1:]
	}

	// --out and --no-tools are options of the export verb alone. The
	// command line refuses them elsewhere with exit 2; a direct caller of
	// RunSessions gets the same refusal as a usage error.
	if (opts.Out != "" || opts.NoTools) && command != "export" {
		return sessionsUsage("--out and --no-tools are only for sessions export")
	}
	if opts.CodeOnly && opts.ConversationOnly {
		return sessionsUsage("--code-only and --conversation-only cannot be used together")
	}
	if (opts.CodeOnly || opts.ConversationOnly) && command != "rewind" {
		return sessionsUsage("--code-only and --conversation-only are only for sessions rewind")
	}

	switch command {
	case "list":
		if len(rest) > 0 {
			return sessionsUsage("list takes no arguments (use search <query> to filter)")
		}
		return writeSessionList(out, store, session.ListOptions{IncludeArchived: opts.IncludeArchived}, opts.JSON)

	case "search":
		query := strings.TrimSpace(strings.Join(rest, " "))
		if query == "" {
			return sessionsUsage("search needs a query")
		}
		return writeSessionList(out, store, session.ListOptions{
			Query:           query,
			IncludeArchived: opts.IncludeArchived,
		}, opts.JSON)

	case "rename":
		if len(rest) < 1 {
			return sessionsUsage("rename needs a session (an id or a name) and the new name")
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		if err := store.Rename(id, strings.Join(rest[1:], " ")); err != nil {
			return err
		}
		return nil

	case "archive", "unarchive", "pin", "unpin", "delete":
		if len(rest) != 1 {
			return sessionsUsage("%s needs one session (an id or a name)", command)
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		switch command {
		case "archive":
			return store.SetArchived(id, true)
		case "unarchive":
			return store.SetArchived(id, false)
		case "pin":
			return store.SetPinned(id, true)
		case "unpin":
			return store.SetPinned(id, false)
		default:
			return store.Delete(id)
		}

	case "show":
		if len(rest) != 1 {
			return sessionsUsage("show needs one session (an id or a name)")
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		summary, err := store.GetSummary(id)
		if err != nil {
			return err
		}
		return writeSessionShow(out, summary, opts.JSON)

	case "fork":
		if len(rest) < 1 || len(rest) > 2 {
			return sessionsUsage("fork needs a session (an id or a name) and optionally a user-message number")
		}
		at := 0
		if len(rest) == 2 {
			n, parseErr := strconv.Atoi(rest[1])
			if parseErr != nil || n < 1 {
				return sessionsUsage("the user-message number to fork at is a positive integer, got %q", rest[1])
			}
			at = n
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		newID, err := store.Fork(id, at)
		if err != nil {
			return err
		}
		if opts.JSON {
			atUserMessage := at
			if atUserMessage == 0 {
				// A fork from the end records the user-message count of
				// the source plus one: the first message not included.
				points, pointErr := store.ForkPoints(id)
				if pointErr != nil {
					return pointErr
				}
				atUserMessage = len(points) + 1
			}
			return writeSessionForkJSON(out, sessionForkResult{
				ForkedFrom:    id,
				ID:            newID,
				AtUserMessage: atUserMessage,
			})
		}
		_, err = fmt.Fprintf(out, "forked %s -> %s\n", id, newID)
		return err

	case "export":
		if len(rest) != 1 {
			return sessionsUsage("export needs one session (an id or a name)")
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		return writeSessionExport(out, store, id, opts)

	case "undo":
		if len(rest) != 1 {
			return sessionsUsage("undo needs one session (an id or a name)")
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		n, err := offlineUndo(store, paths, id)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "undid %s to before prompt %d\n", id, n)
		return err

	case "redo":
		if len(rest) != 1 {
			return sessionsUsage("redo needs one session (an id or a name)")
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		if err := offlineRedo(store, paths, id); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "redid %s\n", id)
		return err

	case "rewind":
		if len(rest) != 2 {
			return sessionsUsage("rewind needs a session (an id or a name) and the user-message number to rewind to before")
		}
		at, parseErr := strconv.Atoi(rest[1])
		if parseErr != nil || at < 1 {
			return sessionsUsage("the user-message number to rewind to is a positive integer, got %q", rest[1])
		}
		id, err := store.FindByNameOrID(rest[0])
		if err != nil {
			return err
		}
		scope := session.ScopeBoth
		if opts.CodeOnly {
			scope = session.ScopeCode
		} else if opts.ConversationOnly {
			scope = session.ScopeConversation
		}
		if _, err := offlineRewind(store, paths, id, at, scope); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "rewound %s to before prompt %d\n", id, at)
		return err

	case "import":
		if len(rest) != 1 {
			return sessionsUsage("import needs one file (a session export)")
		}
		data, err := os.ReadFile(rest[0])
		if err != nil {
			return fmt.Errorf("read the export %s: %w", rest[0], err)
		}
		newID, err := store.Import(data, workDir)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "imported %s -> %s\n", rest[0], newID)
		return err

	default:
		return sessionsUsage("unknown sessions command %q (want list, search, rename, archive, unarchive, pin, unpin, delete, show, fork, export, import, undo, redo or rewind)", command)
	}
}

// writeSessionExport writes a session export, as Markdown or as JSON, to
// stdout or to the file named by --out.
func writeSessionExport(out io.Writer, store *session.Store, id string, opts SessionsOptions) error {
	exported, err := store.Export(id, session.ExportOptions{IncludeTools: !opts.NoTools})
	if err != nil {
		return err
	}

	var data []byte
	if opts.JSON {
		data, err = exported.JSON()
		if err != nil {
			return err
		}
	} else {
		data = []byte(exported.Markdown())
	}

	if opts.Out != "" {
		if err := os.WriteFile(opts.Out, data, 0o600); err != nil {
			return fmt.Errorf("write the export %s: %w", opts.Out, err)
		}
		_, err := fmt.Fprintf(out, "wrote %s (%d bytes)\n", opts.Out, len(data))
		return err
	}

	if _, err := out.Write(data); err != nil {
		return fmt.Errorf("write the export: %w", err)
	}
	return nil
}

// sessionForkResult is the JSON output of the fork command.
type sessionForkResult struct {
	// ForkedFrom is the identifier of the source session.
	ForkedFrom string `json:"forked_from"`

	// ID is the identifier of the new session.
	ID string `json:"id"`

	// AtUserMessage is the 1-based index of the first user message the
	// fork excludes; for a fork from the end it is the source count + 1.
	AtUserMessage int `json:"at_user_message"`
}

// writeSessionForkJSON writes the result of a fork as one JSON object.
func writeSessionForkJSON(out io.Writer, result sessionForkResult) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		return fmt.Errorf("write the fork as JSON: %w", err)
	}
	return nil
}

// writeSessionList writes a list of session summaries, as a table or as a
// JSON array.
func writeSessionList(out io.Writer, store *session.Store, opts session.ListOptions, jsonOut bool) error {
	summaries, err := store.ListSummaries(opts)
	if err != nil {
		return err
	}

	if jsonOut {
		return writeSessionsJSON(out, summaries)
	}

	if len(summaries) == 0 {
		if strings.TrimSpace(opts.Query) != "" {
			_, err := fmt.Fprintf(out, "no sessions match %q\n", opts.Query)
			return err
		}
		_, err := fmt.Fprintln(out, "no sessions")
		return err
	}

	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, summary := range summaries {
		label := summary.Name
		if label == "" {
			label = summary.Title
		}
		label = singleLine(label)
		if label == "" {
			label = "(untitled)"
		}

		var state []string
		if summary.Pinned {
			state = append(state, "[pinned]")
		}
		if summary.Archived {
			state = append(state, "[archived]")
		}

		_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
			summary.Updated.Local().Format("2006-01-02 15:04"),
			summary.ID,
			label,
			singleLine(summary.WorkDir),
			strings.Join(state, " "),
		)
		if err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("write the sessions: %w", err)
	}
	return nil
}

// writeSessionShow writes one session summary, human-readable or as one
// JSON object.
func writeSessionShow(out io.Writer, summary session.Summary, jsonOut bool) error {
	if jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(summary); err != nil {
			return fmt.Errorf("write the session as JSON: %w", err)
		}
		return nil
	}

	name := summary.Name
	if name == "" {
		name = "(none)"
	}
	title := singleLine(summary.Title)
	if title == "" {
		title = "(none)"
	}
	var state []string
	if summary.Pinned {
		state = append(state, "[pinned]")
	}
	if summary.Archived {
		state = append(state, "[archived]")
	}
	stateText := "(none)"
	if len(state) > 0 {
		stateText = strings.Join(state, " ")
	}

	_, err := fmt.Fprintf(out, "id: %s\nname: %s\ntitle: %s\nmodel: %s\nworkdir: %s\nupdated: %s\nmessages: %d\nstate: %s\n",
		summary.ID,
		singleLine(name),
		title,
		singleLine(summary.Model),
		singleLine(summary.WorkDir),
		summary.Updated.Local().Format("2006-01-02 15:04"),
		summary.Messages,
		stateText,
	)
	return err
}

// writeSessionsJSON writes summaries as an indented JSON array.
func writeSessionsJSON(out io.Writer, summaries []session.Summary) error {
	if summaries == nil {
		summaries = []session.Summary{}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(summaries); err != nil {
		return fmt.Errorf("write the sessions as JSON: %w", err)
	}
	return nil
}

// singleLine folds a text into one line, so a title or a path with a
// newline in it cannot break a table row.
func singleLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
