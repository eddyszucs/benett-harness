// Package app is the composition root.
//
// It is the only package that knows every other package: it reads the
// configuration, builds the providers, the tools, the permission policy and
// the agent loop, and hands them to the interface that runs them. Nothing
// else wires anything together, and nothing is registered globally.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/memory"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/plugins"
	"github.com/eddyszucs/benett-harness/internal/prompt"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/provider/anthropic"
	"github.com/eddyszucs/benett-harness/internal/provider/openai"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/todo"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/trust"
	"github.com/eddyszucs/benett-harness/internal/tui"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// DefaultShellTimeout is the timeout of the shell tool when the
// configuration does not set one.
const DefaultShellTimeout = 120 * time.Second

// Headless output formats.
const (
	// formatText writes the plain answer on stdout. It is the default.
	formatText = "text"

	// formatJSON writes one JSON event per line on stdout.
	formatJSON = "json"
)

// Options configures a run.
type Options struct {
	// Version is the version string shown in the UI.
	Version string

	// Model overrides the configured model.
	Model string

	// Effort overrides the configured reasoning effort level: "off",
	// "none", "minimal", "low", "medium", "high", "xhigh" or "max". Empty
	// means no flag override.
	Effort string

	// Profile selects a named configuration profile from the user
	// directory, layered over the user configuration. Empty falls back to
	// BENNETT_PROFILE or a profile named by a configuration file.
	Profile string

	// WorkDir is the directory the session runs in. Empty means the
	// current directory.
	WorkDir string

	// Print runs one task non-interactively and writes the answer to
	// stdout. Empty means the interactive session.
	Print string

	// Agent names the subagent --agent runs on the print task: the task
	// is the brief of that agent, and its result is printed like the
	// answer of the model. Empty runs the main model as usual.
	Agent string

	// Format selects the output format of a headless run: formatText
	// ("text", the default when empty) writes the answer of the model,
	// and formatJSON ("json") writes one JSON event per line. Any other
	// value, or JSON without Print, is an error.
	Format string

	// PermissionMode overrides the configured permission mode. It is one
	// of default, acceptEdits, plan or bypass.
	PermissionMode string

	// Sandbox overrides the configured OS sandbox level of the shell tool:
	// readonly (or read-only), workspace-write or full. Empty uses the
	// configuration. Full is the explicit escape hatch from the fence.
	Sandbox string

	// Prompt is the file that replaces the built-in system prompt.
	Prompt string

	// Resume names the session to resume. A nil value starts a new
	// session; an empty string resumes the most recent one.
	Resume *string

	// Fork names the session to fork before the run. The conversation up
	// to the end of that session is copied into a new session, which the
	// run then continues; the source is left untouched. A nil value does
	// not fork; an empty string forks the most recent session for the
	// working directory. Fork and Resume are mutually exclusive, and
	// Run consumes Fork before Build sees the new session as Resume.
	//
	// A fork copies the conversation only: files on disk are whatever
	// they currently are, because forking does not roll back file
	// changes.
	Fork *string

	// Worktree runs the session in a fresh git worktree of the working
	// directory, on a branch of its own. A nil value runs in the working
	// directory as usual; an empty string names the worktree "session".
	// The worktree is created from the working directory, so it cannot be
	// combined with an explicit --workdir. The project must be a git
	// repository with at least one commit.
	Worktree *string

	// worktree and worktreeManager carry the worktree that Run created
	// for this session to Build and Session.Close. They are not part of
	// the public options.
	worktree        *Worktree
	worktreeManager *WorktreeManager

	// MCPEager starts the MCP servers at the startup of the session
	// instead of when the session first needs their tools.
	MCPEager bool

	// TrustProject is the explicit user decision to trust the project's
	// configuration, hooks, MCP servers, plugins, skills and agents. It is
	// set by the command line flag, never by a project file.
	TrustProject bool

	// TrustedProject reports the effective trust decision to Build. It is
	// set by Run after consulting the user trust store.
	TrustedProject bool

	// Quiet suppresses tool results in the headless output, leaving the
	// model's answer on stdout. It is opt-in; the default text contract is
	// unchanged.
	Quiet bool
}

// Run executes a benett session.
func Run(stdout, stderr io.Writer, opts Options) error {
	if opts.Fork != nil && opts.Resume != nil {
		return fmt.Errorf("--fork and --resume cannot be used together")
	}
	if opts.Worktree != nil && opts.WorkDir != "" {
		return fmt.Errorf("--worktree and --workdir cannot be used together: the worktree is created from the working directory")
	}

	format := opts.Format
	if format == "" {
		format = formatText
	}
	switch format {
	case formatText:
	case formatJSON:
		if opts.Print == "" {
			return fmt.Errorf("the %s format requires a print task", formatJSON)
		}
	default:
		return fmt.Errorf("unknown output format %q (want %s or %s)",
			opts.Format, formatText, formatJSON)
	}
	if opts.Agent != "" && opts.Print == "" {
		return fmt.Errorf("--agent requires a print task")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// The working directory named on the command line is the one the
	// command line's trust decision applies to. A session opened from the
	// picker may belong to another directory, and it is trusted only when
	// the user trusted that project before.
	originalWorkDir := opts.WorkDir
	explicitTrust := opts.TrustedProject

	// The directory the process starts in is remembered before the first
	// session moves the process: a later session that records no working
	// directory falls back to where the user started, not to where the
	// previous session happened to run.
	initialDir := ""
	if opts.WorkDir == "" {
		dir, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("resolve paths: %w", err)
		}
		initialDir = dir
	}

	// Trust is a user decision. The project cannot create or alter its own
	// trust entry, and an explicit flag only ever grants trust for the
	// directory that was named on the command line.
	paths, err := config.ResolvePaths(opts.WorkDir)
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	invokedWorkDir := paths.WorkDir
	trustStore := trust.NewStore(paths.UserDir)

	// The session runs in the directory it declares. The process moves
	// there for the foreground session, and the tools resolve relative
	// paths against the captured working directory of their own session:
	// a background tab runs in its project whatever directory the process
	// stands in.
	//
	// The trust decision of the initial session is made once, here: the
	// picker opens subsequent sessions as tabs, and the opener applies the
	// trust decision of their own project from the store.
	prepare := func(applyUserDecision bool) error {
		opts.WorkDir = originalWorkDir
		dirs, err := config.ResolvePaths(opts.WorkDir)
		if err != nil {
			return fmt.Errorf("resolve paths: %w", err)
		}
		if err := restoreResumeWorkDir(&opts, dirs); err != nil {
			return err
		}

		// A named fork resolves its source before the configuration
		// probe: the source's recorded working directory decides which
		// project's configuration is loaded, exactly as --resume does. A
		// bare fork waits until after the probe, so a configuration error
		// is still reported before a missing session could be.
		namedFork := ""
		if opts.Fork != nil && *opts.Fork != "" {
			store := session.NewStore(dirs.SessionsDir())
			source, err := prepareForkSource(store, &opts)
			if err != nil {
				return err
			}
			namedFork = source
		}

		if opts.WorkDir == "" {
			opts.WorkDir = initialDir
		}
		dirs, err = config.ResolvePaths(opts.WorkDir)
		if err != nil {
			return fmt.Errorf("resolve paths: %w", err)
		}
		opts.TrustedProject = trustStore.IsTrusted(dirs.WorkDir)
		if applyUserDecision {
			// The explicit decision belongs to the directory the user
			// invoked benett in. A resumed session recorded in another
			// directory (or a fork of one) moves dirs.WorkDir there, and
			// the flag must neither grant trust nor persist an entry for
			// that other project. The gate sits before the worktree
			// substitution so --worktree in the invoked project still
			// grants and persists for the invoked project.
			if sameCanonicalWorkDir(dirs.WorkDir, invokedWorkDir) {
				opts.TrustedProject = opts.TrustedProject || explicitTrust
				if opts.TrustProject {
					if err := trustStore.Trust(dirs.WorkDir); err != nil {
						return fmt.Errorf("trust the project: %w", err)
					}
					opts.TrustedProject = true
				}
			}
		}

		// A session that asked for a worktree is created before the
		// configuration probe of the working directory: the checkout is
		// based on the project the user pointed at, and the configuration
		// of the session is then the configuration of the worktree
		// itself, read from its own .benett directory.
		if opts.Worktree != nil {
			label := *opts.Worktree
			if strings.TrimSpace(label) == "" {
				label = "session"
			}
			baseCfg, err := loadConfig(dirs, opts.TrustedProject, opts.Profile)
			if err != nil {
				return err
			}
			manager := newWorktreeManager(baseCfg, dirs)
			wt, err := manager.Create(ctx, dirs.WorkDir, label)
			if err != nil {
				return fmt.Errorf("create the worktree: %w", err)
			}
			opts.worktree = wt
			opts.worktreeManager = manager
			opts.WorkDir = wt.Dir
		}
		if err := enterWorkDir(opts); err != nil {
			if opts.worktree != nil {
				_, finishErr := opts.worktreeManager.Finish(opts.worktree)
				opts.worktree = nil
				opts.worktreeManager = nil
				if finishErr != nil {
					return fmt.Errorf("%w (worktree cleanup also failed: %w)", err, finishErr)
				}
			}
			return err
		}

		// The fork is written only after the configuration probe passed:
		// a missing profile or a bad configuration fails before anything
		// is copied. The new session is then resumed through the normal
		// path. A fork copies the conversation only: files on disk are
		// not rolled back.
		if opts.Fork != nil {
			store := session.NewStore(dirs.SessionsDir())
			source := namedFork
			if source == "" {
				source, err = prepareForkSource(store, &opts)
				if err != nil {
					return err
				}
			}
			newID, err := store.Fork(source, 0)
			if err != nil {
				return err
			}
			opts.Resume = &newID
			opts.Fork = nil
		}
		return nil
	}
	if err := prepare(true); err != nil {
		return err
	}

	// The session picker opens another session as a new tab of the same
	// interface: the initial session stays alive while the chosen one is
	// built beside it. The opener owns every session it builds and closes
	// them after the interface returns; the initial session is closed by
	// runSession.
	fallbackDir := originalWorkDir
	if fallbackDir == "" {
		fallbackDir = initialDir
	}
	opener := newSessionOpener(ctx, opts, stderr, trustStore, fallbackDir)
	worktreeReport, runErr := runSession(ctx, stdout, stderr, opts, format, opener)
	opener.closeAll()
	if worktreeReport != "" {
		fmt.Fprintf(stderr, "benett: %s\n", worktreeReport)
	}
	return runErr
}

// runSession builds one session, runs it and closes it before returning.
//
// The first session is the initial one; any other session the user opens
// from the picker is built by the opener and lives as long as its tab.
//
// The report of the worktree of the session, when it has one, is returned
// after the session was closed: the caller shows it once the run is over,
// when the alternate screen of the TUI is gone.
func runSession(ctx context.Context, stdout, stderr io.Writer, opts Options, format string, opener *sessionOpener) (worktreeReport string, err error) {
	sess, err := Build(opts)
	if err != nil {
		// The worktree was created by Run before Build saw the options;
		// a session that could not be built does not own it yet, so it
		// is cleaned up here.
		if opts.worktree != nil && opts.worktreeManager != nil {
			report, finishErr := opts.worktreeManager.Finish(opts.worktree)
			opts.worktree = nil
			opts.worktreeManager = nil
			if finishErr != nil {
				return report, fmt.Errorf("%w (worktree cleanup also failed: %w)", err, finishErr)
			}
			return report, err
		}
		return "", err
	}

	// Runtime reports of hooks and MCP servers belong in the conversation
	// in the interactive session; raw stderr would land behind the
	// alternate screen. Headless mode keeps them on stderr.
	var notices *noticeRelay
	if opts.Print == "" {
		notices = newNoticeRelay()
	}

	// The session is closed once: a tab closed by the user releases it
	// early so the picker can open it again, and the deferred close of
	// this function then leaves it alone.
	var closeOnce sync.Once
	var closeErr error
	closeSession := func(reason string) error {
		closeOnce.Do(func() {
			closeErr = sess.Close(reason)
			if notices != nil {
				notices.close()
			}
		})
		return closeErr
	}

	// Every session-owned resource is closed on every path, including a
	// failure after Build. The defers are registered before the first
	// operation that can fail.
	//
	// Session.Close is the one teardown of the session: it ends the agents
	// and fires the SessionEnd hooks while the shell jobs and the MCP
	// servers still exist, then closes both itself. Closing them in a
	// defer of this function would run before Close (LIFO) and break that
	// contract.
	defer func() {
		reason := "completed"
		if err != nil {
			reason = "failed"
		}
		if closeErr := closeSession(reason); closeErr != nil {
			fmt.Fprintf(stderr, "benett: close the session: %v\n", closeErr)
		}
		worktreeReport = sess.WorktreeReport()
	}()

	// The transcripts of the old sessions are removed here, and the
	// count is reported: deleting the memory of a session is not
	// something that happens quietly.
	pruned, err := sess.Store.Prune(sess.Config.Sessions.MaxCount, sess.SessionID)
	if err != nil {
		fmt.Fprintf(stderr, "benett: %v\n", err)
	} else if pruned > 0 {
		fmt.Fprintf(stderr, "benett: removed %d old session transcripts\n", pruned)
	}

	// The startup warnings collected by Build are reported once, where the
	// user can see them: the conversation in the interactive session and
	// stderr in the headless modes. Printing them unconditionally would
	// show every warning twice in the interactive session, because
	// sessionNotices feeds the same list to the conversation.
	writeStartupWarnings(stderr, sess, startupWarningsHeadless(opts))

	// Runtime reports of hooks and MCP servers belong in the conversation
	// in the interactive session; raw stderr would land behind the
	// alternate screen. Headless mode keeps them on stderr.
	report := func(failure error) {
		fmt.Fprintf(stderr, "benett: %v\n", failure)
	}
	var runtimeNotices <-chan string
	if notices != nil {
		runtimeNotices = notices.channel()
		report = notices.report
	}

	// A hook that fails while it runs is reported as it happens: the user
	// has to know that a check of the session did not happen.
	sess.Hooks.SetReport(report)

	// The hooks of the session start with the session: they run before
	// the first request.
	sess.Loop.StartSession(ctx)

	// A server that does not come up is reported as it happens, wherever
	// it happens: the user has to know that a tool the model may ask for
	// is not there.
	sess.MCP.SetReport(report)

	// An eager session starts the MCP servers before the first request,
	// so their tools are there from the first one.
	if opts.MCPEager {
		if err := sess.MCP.Start(ctx); err != nil {
			return "", err
		}
	}

	if opts.Print != "" {
		if format == formatJSON {
			return "", runPrintJSON(ctx, stdout, stderr, sess, opts.Print, opts.Agent, opts.Quiet)
		}
		return "", runPrint(ctx, stdout, stderr, sess, opts.Print, opts.Agent, opts.Quiet)
	}
	agentsFn, steerAgentFn, closeAgentFn, spawnAgentFn := sessionAgentWiring(sess.Loop, ctx)
	loopsFn, createLoopFn, deleteLoopFn := sessionLoopWiring(sess.Scheduler)
	themeName := sess.Config.UI.Theme
	if themeName == "" {
		themeName = "default"
	}
	themeMode := sess.Config.UI.ThemeMode
	if themeMode == "" {
		themeMode = "auto"
	}
	showThinking := sess.Config.UI.ShowThinking != nil && *sess.Config.UI.ShowThinking
	vimMode := sess.Config.UI.VimMode != nil && *sess.Config.UI.VimMode
	statusLineCommand := strings.TrimSpace(sess.Config.UI.StatusLine.Command)
	return "", tui.Run(ctx, tui.Options{
		Loop:             sess.Loop,
		Model:            sess.Model,
		WorkDir:          sess.WorkDir,
		Branch:           sess.Branch,
		ContextWindow:    sess.ContextWindow,
		SessionID:        sess.SessionID,
		Title:            sessionTitle(sess.Store, sess.SessionID),
		Sessions:         sess.Store,
		CurrentSessionID: sess.SessionID,
		Usage:            sess.Loop.Usage(),
		Preview:          toolPreview(sess.Tools),
		IsEditTool: func(name string) bool {
			return registryToolFlag(sess.Tools, name, func(p tools.ToolPolicy) bool { return p.Edit })
		},
		IsPatchTool: func(name string) bool {
			return registryToolFlag(sess.Tools, name, func(p tools.ToolPolicy) bool { return p.Scope.Patch })
		},
		Skills:             sess.Skills.List(),
		Commands:           sess.Commands.List(),
		Subagents:          sess.Subagents.List(),
		Plugins:            sess.Plugins.List(),
		MCPSessions:        sess.MCP.Sessions,
		MCPServers:         sess.MCPServers,
		MCPAuthenticate:    sess.MCPAuthenticate,
		MCPLogout:          sess.MCPLogout,
		Todos:              sess.Todos.Items,
		Files:              sess.Files,
		Mode:               sess.Mode,
		ProjectTrust:       projectTrustLabel(sess.ProjectTrusted, projectNeedsTrust(sess.Paths, sess.Config.ProjectWarnings)),
		Profile:            sess.Config.Profile,
		ThemeName:          themeName,
		ThemeMode:          themeMode,
		ThemeCustoms:       sess.ThemeCustoms,
		SaveTheme:          SaveUITheme,
		KeybindingsPath:    sess.Paths.UserKeybindingsFile(),
		ShowThinking:       showThinking,
		VimMode:            vimMode,
		StatusLineCommand:  statusLineCommand,
		StatusLineInterval: statusLineInterval(sess.Config.UI.StatusLine),
		Notifications:      resolveNotificationOptions(sess.Config.UI.Notifications),
		PlanApprover:       sess.PlanApprover,
		History:            resumedHistory(sess.Transcript),
		Notices:            sessionNotices(sess),
		RuntimeNotices:     runtimeNotices,
		OpenSession:        opener.Open,
		Undo:               sess.Undo,
		Redo:               sess.Redo,
		RewindTo:           sess.RewindTo,
		Diff:               sess.Diff,
		CompactNow:         sess.Loop.Compact,
		FactoryCommand: func(text string) (string, string, error) {
			result, err := sess.Factories.Command(text)
			return result.Output, result.Prompt, err
		},
		ApproveLast:      sess.ApproveLast,
		Agents:           agentsFn,
		SteerAgent:       steerAgentFn,
		CloseAgent:       closeAgentFn,
		SpawnAgent:       spawnAgentFn,
		Loops:            loopsFn,
		CreateLoop:       createLoopFn,
		DeleteLoop:       deleteLoopFn,
		ModelList:        sess.ModelList,
		SetModel:         sess.SetModel,
		SetMode:          sess.SetMode,
		SetEffort:        sess.SetEffort,
		Effort:           sess.Effort,
		EffortInfo:       sess.EffortInfo,
		SetContextWindow: sess.SetContextWindow,
		ContextOverride:  sess.ContextOverride,
		Connect:          sess.Connect,
		Providers:        sess.Providers,
		Close: func() {
			if closeErr := closeSession("completed"); closeErr != nil {
				fmt.Fprintf(stderr, "benett: close the session: %v\n", closeErr)
			}
		},
		Memory:          sess.MemoryState,
		ToggleMemory:    sess.ToggleMemory,
		WipeMemory:      sess.WipeMemory,
		PermissionsInfo: sess.PermissionsInfo,
		SessionUsage:    sess.SessionUsage,
		SessionCost:     sess.Cost,
		Doctor:          sess.Doctor,
		HooksInfo:       sess.HooksInfo,
		ApproveHook:     sess.ApproveHook,
		HookNotify:      sess.HookNotify,
	})
}

// enterWorkDir moves the process into the working directory of the
// session.
//
// The paths are resolved and the configuration is read before the move, so
// the configuration of the directory the user pointed at is the one that is
// used. The move happens before the session is built, so the environment
// the prompt describes and the user shell match where the session runs.
//
// A directory that cannot be entered is an error the user sees: a session
// that runs somewhere else than it says is worse than a session that does
// not start.
//
// The tools and the shell of every session carry their own working
// directory, so the move is for the foreground session and correctness
// does not depend on it.
func enterWorkDir(opts Options) error {
	paths, err := config.ResolvePaths(opts.WorkDir)
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}

	// The configuration is read here and not only in Build, because the
	// read has to happen while the process still stands in the directory
	// the user pointed at. It uses the same trust decision and profile as
	// the real load in Build: the probe must accept exactly what a run
	// accepts, so an untrusted project's profile field is ignored here too
	// and a selected profile that is missing or invalid still fails.
	if _, err := loadConfig(paths, opts.TrustedProject, opts.Profile); err != nil {
		return err
	}

	if err := os.Chdir(paths.WorkDir); err != nil {
		return fmt.Errorf("enter the working directory %s: %w", paths.WorkDir, err)
	}
	return nil
}

// sameCanonicalWorkDir reports whether two directories name the same location
// under the canonicalization the trust store uses.
//
// Any failure — an empty path, a directory that no longer exists — reports
// false, so an explicit trust decision never falls through to another
// directory.
func sameCanonicalWorkDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	resolverA, err := workspace.New(a, nil)
	if err != nil {
		return false
	}
	resolverB, err := workspace.New(b, nil)
	if err != nil {
		return false
	}
	rootA := workspace.ExpandShortPath(resolverA.Root())
	rootB := workspace.ExpandShortPath(resolverB.Root())
	return workspace.SamePath(rootA, rootB)
}

// restoreResumeWorkDir gives an explicitly resumed session its recorded
// working directory when the user did not name one. An explicit different
// directory is refused rather than silently mixing two projects.
//
// The resume value may be an id or a session name: a name is resolved to
// the id of the session it names before the transcript is opened.
func restoreResumeWorkDir(opts *Options, paths config.Paths) error {
	if opts.Resume == nil || *opts.Resume == "" {
		return nil
	}
	store := session.NewStore(paths.SessionsDir())
	resume, err := resolveSessionRef(store, *opts.Resume, "")
	if err != nil {
		return err
	}
	*opts.Resume = resume
	transcript, err := store.Open(resume)
	if err != nil {
		return err
	}
	recorded := transcript.WorkDir()
	if recorded == "" {
		return nil
	}
	if opts.WorkDir == "" {
		opts.WorkDir = recorded
		return nil
	}
	if !sameWorkDir(opts.WorkDir, recorded) {
		return fmt.Errorf("session %s belongs to %s, not %s; pass the recorded working directory",
			transcript.ID, recorded, opts.WorkDir)
	}
	return nil
}

// resolveSessionRef resolves a session reference to a session id.
//
// An empty reference is the most recent session for workDir, a valid id is
// itself, and any other string is a session name resolved through the
// library. It is a read-only lookup: the caller decides whether to open,
// resume or fork the session it names.
func resolveSessionRef(store *session.Store, ref, workDir string) (string, error) {
	if ref == "" {
		return store.LatestFor(workDir)
	}
	if session.ValidID(ref) {
		return ref, nil
	}
	return store.FindByNameOrID(ref)
}

// prepareForkSource resolves the session a --fork names (an id, a name, or
// empty for the most recent session of the working directory) and applies
// the same working-directory rule as --resume: an unnamed directory takes
// the source's recorded one, and a different explicit directory is refused.
// It only reads the store; the fork is written after the configuration
// probe passes.
func prepareForkSource(store *session.Store, opts *Options) (string, error) {
	ref := ""
	if opts.Fork != nil {
		ref = *opts.Fork
	}
	source, err := resolveSessionRef(store, ref, opts.WorkDir)
	if err != nil {
		return "", err
	}
	if err := applyForkWorkDir(store, source, opts); err != nil {
		return "", err
	}
	if opts.Fork != nil {
		*opts.Fork = source
	}
	return source, nil
}

// applyForkWorkDir gives a fork its source's recorded working directory
// when the run did not name one, and refuses an explicit different
// directory, the same rule --resume follows.
func applyForkWorkDir(store *session.Store, source string, opts *Options) error {
	transcript, err := store.Open(source)
	if err != nil {
		return err
	}
	recorded := transcript.WorkDir()
	if recorded == "" {
		return nil
	}
	if opts.WorkDir == "" {
		opts.WorkDir = recorded
		return nil
	}
	if !sameWorkDir(opts.WorkDir, recorded) {
		return fmt.Errorf("session %s belongs to %s, not %s; pass the recorded working directory",
			transcript.ID, recorded, opts.WorkDir)
	}
	return nil
}

// sameWorkDir compares two directories after resolving their links.
func sameWorkDir(a, b string) bool {
	return workspace.SamePath(workspace.CanonicalAbs(a), workspace.CanonicalAbs(b))
}

// resumedHistory returns the conversation to draw in a resumed session.
func resumedHistory(transcript *session.Transcript) []provider.Message {
	if transcript == nil {
		return nil
	}
	return transcript.Messages()
}

// warningTexts renders startup warnings for the TUI notice stream.
func warningTexts(warnings []error) []string {
	out := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		out = append(out, warning.Error())
	}
	return out
}

// sessionWarnings collects the startup warnings of the session.
//
// The warnings collected by Build include project settings that were ignored
// because the project is not trusted, skills, subagents, plugins, hooks and
// MCP servers that did not load. A component that is silently absent is a
// trap, so every one of them is reported once.
func sessionWarnings(sess *Session) []error {
	if sess == nil {
		return nil
	}
	set := [][]error{
		sess.Warnings,
		sess.Skills.Warnings(),
		sess.Subagents.Warnings(),
		sess.MCPWarnings,
		sess.Plugins.Warnings(),
		sess.HookWarnings,
		sess.Hooks.Warnings(),
	}
	var out []error
	for _, warnings := range set {
		out = append(out, warnings...)
	}
	return out
}

// sessionNotices collects the startup warnings of the session for the TUI
// notice stream: a warning printed to stderr would land behind the alternate
// screen and the user would never see the missing component.
func sessionNotices(sess *Session) []string {
	return warningTexts(sessionWarnings(sess))
}

// startupWarningsHeadless reports whether the startup warnings belong on
// stderr: a print run has no conversation to show them in.
func startupWarningsHeadless(opts Options) bool {
	return opts.Print != ""
}

// writeStartupWarnings prints the startup warnings of the session to stderr
// in the headless modes. The interactive session shows the same list once
// in the conversation through sessionNotices; stderr is behind the alternate
// screen there.
func writeStartupWarnings(stderr io.Writer, sess *Session, headless bool) {
	if !headless {
		return
	}
	for _, warning := range sessionWarnings(sess) {
		fmt.Fprintf(stderr, "benett: %v\n", warning)
	}
}

// projectTrustLabel renders the project trust state for the status bar.
func projectTrustLabel(trusted, needsTrust bool) string {
	switch {
	case trusted:
		return "project trusted"
	case needsTrust:
		return "project untrusted"
	default:
		return ""
	}
}

// loadConfig reads the configuration according to the project trust
// decision, with an optional configuration profile layered over the user
// configuration.
func loadConfig(paths config.Paths, trusted bool, profile string) (config.Config, error) {
	if trusted {
		return config.LoadWithProfile(paths, profile)
	}
	return config.LoadSafeWithProfile(paths, profile)
}

// projectNeedsTrust reports whether a project contains a component or a
// setting that trust would enable. The check is used only for the warning:
// an untrusted project is disabled whether or not the warning is shown.
func projectNeedsTrust(paths config.Paths, warnings []string) bool {
	if len(warnings) > 0 {
		return true
	}
	for _, path := range []string{
		paths.ProjectConfigFile(),
		paths.ProjectHooksFile(),
		paths.ProjectMCPServersFile(),
		paths.ProjectPluginsDir(),
		paths.ProjectSkillsDir(),
		paths.ProjectAgentsDir(),
		paths.ProjectCommandsDir(),
		paths.ProjectThemesDir(),
	} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// toolPreview renders what a tool call would change.
//
// The tools that change files implement tools.Previewer; the others have
// nothing to show, and the modal falls back to the arguments.
func toolPreview(registry *tools.Registry) func(permission.ToolCall) (string, error) {
	return func(call permission.ToolCall) (string, error) {
		tool, ok := registry.Get(call.Name)
		if !ok {
			return "", fmt.Errorf("unknown tool: %s", call.Name)
		}
		previewer, ok := tool.(tools.Previewer)
		if !ok {
			return "", fmt.Errorf("%s has no preview", call.Name)
		}
		return previewer.Preview(call.Args)
	}
}

// Session holds everything a run needs, already wired.
type Session struct {
	// Loop is the agent loop.
	Loop *agent.Loop

	// Provider reaches the model.
	Provider provider.Provider

	// Tools is the registry the model may call.
	Tools *tools.Registry

	// Shell owns the background jobs of the session.
	Shell *tools.Shell

	// Skills holds the skills of the session. A message that starts
	// with a slash invokes one of them.
	Skills *skills.Registry

	// Commands holds the custom slash commands of the session. A
	// message that starts with the name of one of them is expanded into
	// the prompt of the turn.
	Commands *commands.Registry

	// Subagents holds the subagents of the session. The task tool runs
	// one of them.
	Subagents *subagent.Registry

	// Plugins holds the plugins of the session. Their skills, agents,
	// hooks and MCP servers are mounted into the session.
	Plugins *plugins.Set

	// Hooks holds the hooks of the session. They run around the calls of
	// the model.
	Hooks *hooks.Executor

	// hooksTrust is the trust store that pins the hooks of the project.
	hooksTrust *hooks.TrustStore

	// HookWarnings are the problems found while the hooks were read.
	HookWarnings []error

	// MCP holds the MCP servers of the session. Their tools are
	// registered into the registry of the tools when the servers come
	// up.
	MCP *mcp.Manager

	// MCPWarnings holds the problems found while the MCP servers were
	// read.
	MCPWarnings []error

	// Permission decides whether a tool call may run.
	Permission permission.Manager

	// Todos is the task list of the model. The tool writes it and the
	// interface shows it.
	Todos *todo.List

	// Factories holds the playbooks of the session. The loop carries the
	// block of an active one and checks the closing steps at turn end.
	Factories *factories.Engine

	// Scheduler runs the scheduled and looped prompts of the session. The
	// loop starts and stops it with the session.
	Scheduler *agent.Scheduler

	// Mode returns the permission mode of the session.
	//
	// It is a function and not a value, because the mode changes while
	// the session runs: an approved plan leaves the plan mode.
	Mode func() string

	// PlanApprover asks the user about a plan. The plan tool holds the
	// same object.
	PlanApprover *tui.PlanApprover

	// Warnings are the problems found while the session was built.
	Warnings []error

	// SystemPrompt is the prompt sent with every request.
	SystemPrompt string

	// ModelName is the bare model name, without the provider prefix.
	ModelName string

	// ContextWindow is the context window of the model in tokens,
	// including a session-only override.
	ContextWindow int

	// MaxTurns caps the round-trips of one request, including the
	// wrap-up turn.
	MaxTurns int

	// Model is the model in use.
	Model string

	// WorkDir is the directory the session runs in.
	WorkDir string

	// Prompt is the file that replaces the built-in system prompt.
	Prompt string

	// Branch is the git branch of the working directory, if any.
	Branch string

	// Config is the effective configuration.
	Config config.Config

	// Paths are the resolved locations.
	Paths config.Paths

	// ProjectTrusted reports whether the project's configuration and
	// executable components were enabled by an explicit user decision.
	ProjectTrusted bool

	// SessionID is the identifier of the session. It is what --resume
	// takes.
	SessionID string

	// Version is the version string of the binary that built the session.
	Version string

	// Store holds the transcripts.
	Store *session.Store

	// Transcript is the history of a resumed session. It is nil for a
	// new one.
	Transcript *session.Transcript

	writer *session.Writer

	// checkpointer is the snapshot store of the session, bound to its id
	// and working directory.
	checkpointer *session.Checkpointer

	// memory is the long-term memory of the session: the store file of
	// the project and the switch /memory toggles.
	memory *memorySession

	// worktree is the isolated checkout of the session when it was
	// started with --worktree, and worktreeManager removes it on close.
	// worktreeReport is what Finish said about it.
	worktree        *Worktree
	worktreeManager *WorktreeManager
	worktreeReport  string

	// providers is the registry of the providers configured when the
	// session was built: what is in it is what can be switched to.
	providers *provider.Registry

	// ThemeCustoms are the custom themes read from the user directory and,
	// when the project is trusted, from the project directory.
	ThemeCustoms map[string]tui.ThemeSpec

	// sandboxLevel and sandboxCapability describe the OS sandbox of the
	// shell tool of the session. The level is "full" when the session has
	// no fence.
	sandboxLevel      string
	sandboxCapability string
}

// WorktreeReport returns what happened to the worktree of the session when
// it closed, or "" when the session had no worktree.
func (s *Session) WorktreeReport() string {
	return s.worktreeReport
}

// Close ends the session, stops the processes it owns, and writes the
// session_end event.
func (s *Session) Close(reason string) error {
	var errs []error
	if s.Loop != nil {
		// The scheduled loops stop first: no new loop may fire into a
		// session that is closing.
		s.Loop.CloseScheduler()
		// A background agent outlives the turn that spawned it, so the
		// session ends it: a child still running would call the provider
		// and touch tools that are about to close.
		s.Loop.CloseAgents()
	}
	if s.Hooks != nil {
		// The SessionEnd hooks run while the servers and the tools of the
		// session still exist: a handler may call an MCP server or read
		// the working directory one last time.
		s.Hooks.Fire(context.Background(), hooks.Request{
			Event:     hooks.EventSessionEnd,
			SessionID: s.SessionID,
			WorkDir:   s.WorkDir,
			Reason:    reason,
		})
	}
	if s.Shell != nil {
		if err := s.Shell.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close the shell jobs: %w", err))
		}
	}
	if s.MCP != nil {
		if err := s.MCP.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close the MCP servers: %w", err))
		}
	}
	if s.Factories != nil {
		// The ledger is written one last time: a session that ends keeps
		// the record of the factories it ran, which is what /factory
		// report reads.
		errs = append(errs, s.Factories.Close())
	}
	if s.worktree != nil && s.worktreeManager != nil {
		// The worktree of the session is finished on close: removed when
		// it is clean, kept when it is dirty, and its branch kept when
		// it has commits. The report is kept for the caller to show.
		wt := s.worktree
		s.worktree = nil
		report, err := s.worktreeManager.Finish(wt)
		if report != "" {
			s.worktreeReport = report
		}
		errs = append(errs, err)
	}
	if s.writer != nil {
		errs = append(errs, s.writer.Close(reason))
	}
	return errors.Join(errs...)
}

// Build wires a session from the configuration on disk.
//
// The session owns the transcript of the run, and the transcript is open
// while the session lives: the caller closes the session, which writes the
// session_end event and releases the file.
func Build(opts Options) (result *Session, err error) {
	if opts.Fork != nil && opts.Resume != nil {
		return nil, fmt.Errorf("--fork and --resume cannot be used together")
	}

	var writer *session.Writer
	defer func() {
		if err != nil && writer != nil {
			_ = writer.Close("failed")
		}
	}()

	paths, err := config.ResolvePaths(opts.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("resolve paths: %w", err)
	}

	cfg, err := loadConfig(paths, opts.TrustedProject, opts.Profile)
	if err != nil {
		return nil, err
	}
	// The last mid-session switch of a resumed transcript sits below the
	// --model flag and the environment and above the config model. The
	// effort follows the same order: the --effort flag, then the
	// environment, then the recorded effort, then the config files.
	effort := cfg.Effort
	var contextOverride int
	if opts.Resume != nil {
		if switched := lastModelSwitch(paths, *opts.Resume, paths.WorkDir); switched != nil {
			if opts.Effort == "" && os.Getenv(config.EnvEffort) == "" {
				// A recorded effort is normalized like every other source:
				// the legacy low/medium/high and the extended vocabulary
				// stay valid, and an unreadable old value falls back to
				// the configured effort instead of being sent blindly.
				if normalized, normalizeErr := config.NormalizeEffort(switched.Effort); normalizeErr == nil {
					effort = normalized
				}
			}
			if switched.ContextWindow > 0 {
				contextOverride = switched.ContextWindow
			}
			if opts.Model == "" && os.Getenv(config.EnvModel) == "" && switched.Model != "" {
				cfg.Model = switched.Model
			}
		}
	}
	if opts.Effort != "" {
		normalized, normalizeErr := config.NormalizeEffort(opts.Effort)
		if normalizeErr != nil {
			return nil, fmt.Errorf("--effort: %w", normalizeErr)
		}
		effort = normalized
	}
	if opts.Model != "" {
		cfg.Model = opts.Model
	}
	if opts.PermissionMode != "" {
		cfg.Permissions.Mode = opts.PermissionMode
	}
	// The sandbox level is resolved after the flag override, before the
	// tools and the worktree isolator are built, so every shell tool of
	// the session (the main one and the isolated subagents) carries the
	// same level.
	if opts.Sandbox != "" {
		level, parseErr := sandbox.ParseLevel(opts.Sandbox)
		if parseErr != nil {
			return nil, fmt.Errorf("--sandbox: %w", parseErr)
		}
		cfg.Sandbox.Level = string(level)
	}

	mode, err := permission.ParseMode(cfg.Permissions.Mode)
	if err != nil {
		return nil, fmt.Errorf("permission mode %q: %w", cfg.Permissions.Mode, err)
	}

	prov, providers, modelName, err := buildProviders(cfg)
	if err != nil {
		return nil, err
	}

	// The routing name of the provider of the session. A skill may ask
	// for another model of this provider, and for no other one. A bare
	// model resolves against the configured default provider.
	providerName, err := cfg.ProviderNameForModel(cfg.Model)
	if err != nil {
		return nil, err
	}

	resolver, err := workspace.New(paths.WorkDir, cfg.Permissions.AdditionalDirs)
	if err != nil {
		return nil, err
	}

	// The manager of the worktrees of the session and the isolator of its
	// subagents. The manager is built from the configuration of the
	// session; the isolator builds the tools and the policy of a child
	// confined to the checkout it creates.
	worktreeManager := newWorktreeManager(cfg, paths)
	isolator := newWorktreeIsolator(paths, cfg, opts.TrustedProject, worktreeManager)

	// The snapshot hook has to exist when the edit tools are built, but
	// the checkpoint store is bound to the session id, which is only known
	// once the transcript is opened. The closure delegates to the
	// checkpointer installed right after openSession, before any tool can
	// run.
	var snapshotHook func([]string) error
	snapshot := func(paths []string) error {
		if snapshotHook == nil {
			return nil
		}
		return snapshotHook(paths)
	}

	// The permission policy owns the sensitive-path checks, and the
	// directory walkers read them from here when they run. The policy is
	// built after the tools, so the closures delegate to the policy assigned
	// right after, before any tool can run. The root check is the read-path
	// check; the walk check exempts a directory that holds an allowed entry.
	var policy *permission.Policy
	sensitivePath := func(path string) bool {
		return policy != nil && policy.SensitiveWalkPath(path)
	}
	sensitiveRoot := func(path string) bool {
		return policy != nil && policy.SensitiveReadPath(path)
	}

	registry, shellTool, sandboxEnv, err := buildTools(cfg, resolver, snapshot, sensitivePath, sensitiveRoot)
	if err != nil {
		return nil, err
	}
	policy, err = buildPolicy(paths, mode, resolver, registry, cfg.Permissions, opts.TrustedProject)
	if err != nil {
		return nil, err
	}

	// The task list of the model lives in the memory of the session, and
	// the tool and the panel share it.
	taskList := todo.NewList()

	// The long-term memory of the session: a file per project in the user
	// directory, outside the checkout. The switch starts from the
	// configuration; /memory toggles it while the session runs.
	memoryStore := memory.NewStore(paths.MemoryDir())
	memoryKey := memory.ProjectKey(paths.WorkDir)
	sessionMemory := newMemorySession(memoryStore, memoryKey, paths.WorkDir, cfg.Memory.Disabled, opts.TrustedProject)

	// The warnings of the session are shown before the first request: a
	// tool the model may ask for and that is not there is a tool the user
	// has to know about.
	var warnings []error
	for _, warning := range cfg.ProjectWarnings {
		warnings = append(warnings, fmt.Errorf("%s", warning))
	}
	if !opts.TrustedProject && projectNeedsTrust(paths, cfg.ProjectWarnings) {
		warnings = append(warnings, fmt.Errorf(
			"the project is not trusted: its privileged configuration, skills, commands, agents, hooks, MCP servers and plugins are disabled; run benett --trust-project once to enable them"))
	}

	projectSkillsDir := paths.ProjectSkillsDir()
	projectCommandsDir := paths.ProjectCommandsDir()
	projectAgentsDir := paths.ProjectAgentsDir()
	projectPluginsDir := paths.ProjectPluginsDir()
	projectFactoriesDir := paths.ProjectFactoriesDir()
	projectThemesDir := paths.ProjectThemesDir()
	if !opts.TrustedProject {
		projectSkillsDir = ""
		projectCommandsDir = ""
		projectAgentsDir = ""
		projectPluginsDir = ""
		projectFactoriesDir = ""
		projectThemesDir = ""
	}

	// The custom themes of the session are read here so a malformed theme
	// is reported with the other startup warnings and skipped, not dropped
	// in silence.
	themeCustoms, themeWarnings := loadThemes(projectThemesDir, paths.UserThemesDir())
	warnings = append(warnings, themeWarnings...)

	// The plan tool asks the user in a modal of its own, and the answer
	// leaves the plan mode. The decision is recorded by the policy, which
	// is the one thing every part of the session asks.
	planDecider := &planDecider{policy: policy}
	planApprover := tui.NewPlanApprover()

	if err := registry.Register(tools.NewTodo(taskList)); err != nil {
		return nil, fmt.Errorf("register the todo tool: %w", err)
	}
	if err := registry.Register(tools.NewPlan(planApprover, planDecider)); err != nil {
		return nil, fmt.Errorf("register the plan tool: %w", err)
	}

	// The memory tools exist only when memory is on for the session: with
	// memory switched off the model is not offered a tool that can only
	// refuse. A session that toggles memory off with /memory keeps the
	// tools, and they refuse with the reason.
	if !cfg.Memory.Disabled {
		if err := registry.Register(tools.NewMemoryWrite(
			tools.WithMemory(memoryStore, memoryKey, sessionMemory.enabled))); err != nil {
			return nil, fmt.Errorf("register the memory_write tool: %w", err)
		}
		if err := registry.Register(tools.NewMemoryRead(
			tools.WithMemory(memoryStore, memoryKey, sessionMemory.enabled))); err != nil {
			return nil, fmt.Errorf("register the memory_read tool: %w", err)
		}
	}

	// The search of the harness is the one that works with every
	// provider, and the provider of a session can switch mid-session: the
	// tool is registered whenever the user brought a key, whatever search
	// the initial provider runs, and the loop leaves it out on the
	// requests where the provider searches on its own servers. A search
	// without a key is a request that cannot be answered, and the session
	// says so instead of offering a tool that always fails.
	providerOwnsSearch := providerServesWebSearch(providerName, providerConfigOf(cfg, cfg.Model))
	searcher, err := buildSearcher(cfg)
	if err != nil {
		// A broken configuration of the harness search fails the build only
		// when the session relies on that search: a provider that searches
		// on its own servers keeps the server search and reports the
		// misconfiguration as a warning instead.
		if !providerOwnsSearch {
			return nil, err
		}
		warnings = append(warnings, err)
	} else if searcher != nil {
		if err := registry.Register(tools.NewWebSearch(searcher, cfg.Web.Search.MaxResults)); err != nil {
			return nil, fmt.Errorf("register the web_search tool: %w", err)
		}
	} else if !providerOwnsSearch {
		warnings = append(warnings, fmt.Errorf(
			"the web search of the harness is not configured: set %s in the environment",
			cfg.Web.Search.APIKeyEnv))
	}

	instructionFiles, err := prompt.Files(paths.UserDir, paths.WorkDir)
	if err != nil {
		return nil, err
	}

	// The plugins of the session are discovered before the skills and the
	// subagents: the components of a plugin are mounted into the
	// registries of the session.
	pluginSet, err := plugins.Load(
		projectPluginsDir,
		paths.UserPluginsDir(),
		cfg.Plugins.Disabled,
		cfg.Plugins.ProjectDisabled,
	)
	if err != nil {
		return nil, err
	}

	// The skills of the session are read before the prompt is built:
	// the model has to know which skills exist.
	skillRegistry, err := skills.Load(projectSkillsDir, paths.UserSkillsDir())
	if err != nil {
		return nil, err
	}

	// The skills of the plugins are mounted into the registry of the
	// session, under the namespace of their plugin.
	pluginSet.MountSkills(skillRegistry)

	// The custom commands of the session are read next. The directory of
	// the project is passed only when the project is trusted, exactly as
	// it is for the skills: a project command runs shell blocks when it
	// expands, so an untrusted project contributes none.
	commandRegistry, err := commands.Load(projectCommandsDir, paths.UserCommandsDir())
	if err != nil {
		return nil, err
	}

	// The subagents of the session are read the same way: the model has
	// to know which agents exist before it can call one.
	agentRegistry, err := subagent.Load(projectAgentsDir, paths.UserAgentsDir(), skillRegistry)
	if err != nil {
		return nil, err
	}

	// The agents of the plugins are mounted the same way.
	pluginSet.MountAgents(agentRegistry)

	environment := prompt.Detect(paths.WorkDir)

	// The transcript is opened before the prompt is built: a resumed
	// session has to know which skills it lost the body of, and that is
	// in the transcript. The transcript is opened before the model is
	// asked anything too: a session that cannot be persisted is a session
	// that is not remembered.
	store := session.NewStore(paths.SessionsDir())
	transcript, writer, sessionID, err := openSession(store, opts.Resume, session.SessionInfo{
		Model:   cfg.Model,
		WorkDir: paths.WorkDir,
		Version: opts.Version,
	})
	if err != nil {
		return nil, err
	}
	if transcript != nil {
		if recorded := transcript.WorkDir(); recorded != "" && !sameWorkDir(recorded, paths.WorkDir) {
			return nil, fmt.Errorf("session %s belongs to %s, not %s", transcript.ID, recorded, paths.WorkDir)
		}
	}

	// The snapshots of the session are bound to its identity: the hook of
	// the edit tools can now capture into the checkpoint store.
	checkpointer := session.NewCheckpointer(paths.SnapshotsDir(), sessionID, paths.WorkDir)
	snapshotHook = checkpointer.SnapshotPaths
	if transcript != nil && transcript.Truncated {
		warnings = append(warnings, fmt.Errorf(
			"the session transcript was cut short; the last %d bytes were dropped", transcript.Dropped))
	}

	templatePath, err := prompt.ResolveTemplate(opts.Prompt, paths.UserPromptFile("system"))
	if err != nil {
		return nil, err
	}

	compactionPath, err := prompt.ResolveTemplate("", paths.UserPromptFile("compaction"))
	if err != nil {
		return nil, err
	}

	// The skills that were invoked before the session was resumed are
	// named in the prompt: the body of a skill is part of the system
	// prompt of the turn it was invoked in, and the transcript holds the
	// conversation and not the system prompt.

	// The MCP servers of the session are read before the prompt is built:
	// the prompt tells the model that the text of a server is data, and
	// the rule only makes sense when there is a server. The manager
	// registers their tools into the registry of the tools, and the loop
	// has to know when to start them.
	mcpServers, mcpWarnings, err := loadMCPServers(paths, opts.TrustedProject)
	if err != nil {
		return nil, err
	}

	// The servers of the plugins join them, under the namespace of their
	// plugin. They run in the working directory of the session like the
	// user and project servers: they are started lazily, after a tab may
	// have moved the process.
	pluginServers := pluginSet.Servers()
	for i := range pluginServers {
		pluginServers[i].Dir = paths.WorkDir
	}
	mcpServers = append(mcpServers, pluginServers...)

	mcpManager := mcp.NewManager(mcpServers, registry, nil)
	mcpManager.SetTokenStore(mcp.NewTokenStore(paths.MCPAuthDir()))

	var resumedSkills []string
	if transcript != nil {
		resumedSkills = transcript.InvokedSkills()
	}

	// The names of the servers are in the prompt: the model has to know
	// that the text of a server is data.
	var mcpNames []string
	for _, server := range mcpServers {
		mcpNames = append(mcpNames, server.Name)
	}

	systemPrompt, err := prompt.System(prompt.Options{
		Environment:      environment,
		Files:            instructionFiles,
		Skills:           skillRegistry.List(),
		Agents:           agentRegistry.List(),
		ResumedSkills:    resumedSkills,
		MCPServers:       mcpNames,
		ProjectUntrusted: !opts.TrustedProject,
		Template:         templatePath,
	})
	if err != nil {
		return nil, err
	}

	// The prompt of a subagent is the prompt of the session without the
	// catalogs: a subagent may not invoke a skill by name and may not
	// spawn another subagent, so it has no use for either of them.
	subagentPrompt, err := prompt.System(prompt.Options{
		Environment:      environment,
		Files:            instructionFiles,
		ProjectUntrusted: !opts.TrustedProject,
		Template:         templatePath,
	})
	if err != nil {
		return nil, err
	}

	// The declared window of the configuration wins over the provider's
	// own table: the configuration is what the user declared. A resumed
	// session-only override wins over the resolution.
	windows := windowFor(cfg, providers, prov)
	resolvedWindow := windows(cfg.Model)
	if resolvedWindow <= 0 {
		resolvedWindow = prov.ContextWindow(modelName)
	}
	// The separate input limit of a model published by the snapshot caps
	// the window that drives compaction; the loop takes the min with the
	// context window (override included).
	inputWindows := inputWindowFor(cfg)
	contextWindow := resolvedWindow
	if contextOverride > 0 {
		contextWindow = contextOverride
	}

	// The static part of the prompt is the same from session to session,
	// so it is a cache breakpoint; the environment behind it is not.
	systemBlocks := []provider.SystemBlock{
		{Text: systemPrompt.Static, Cacheable: true},
	}
	if systemPrompt.Dynamic != "" {
		systemBlocks = append(systemBlocks, provider.SystemBlock{Text: systemPrompt.Dynamic})
	}

	// The subagents get the same base: the rules of the session and the
	// instructions of the project. The body of the definition and the
	// bodies of the preloaded skills go behind it, at the end of the
	// system prompt of the turn of the subagent.
	subagentBlocks := []provider.SystemBlock{
		{Text: subagentPrompt.Static, Cacheable: true},
	}
	if subagentPrompt.Dynamic != "" {
		subagentBlocks = append(subagentBlocks, provider.SystemBlock{Text: subagentPrompt.Dynamic})
	}

	// The hooks of the session surround the calls of the model. The hooks
	// of the user and of the project may refuse a call, and the hooks of
	// the plugins may only ask that the user decides.
	hookList, hookWarnings, err := loadHooks(paths, pluginSet, opts.TrustedProject)
	if err != nil {
		return nil, err
	}
	hookTrust := hooks.NewTrustStore(paths.UserDir)
	hookExecutor := hooks.NewExecutor(hookList, nil)
	// A project hook runs only when its entry is approved in the trust
	// store of the user: the project trust decides whether its hooks are
	// loaded, and the hash pin decides whether the entry that is there now
	// is the one the user reviewed.
	hookExecutor.Trust = func(hook hooks.Hook) bool {
		if hook.Source != hooks.SourceProject {
			return true
		}
		return hookTrust.IsApproved(paths.WorkDir, hook.Hash())
	}
	hookExecutor.MCPFunc = mcpManager.CallTool

	// The factories of the session are read before the loop is built: the
	// model has to see the tools of an active playbook in the request, and
	// the loop is what carries the block. The engine owns the ledger, the
	// trace and the approvals, and it outlives a turn.
	factoryEngine, err := factories.New(factories.Options{
		SessionID:      sessionID,
		WorkDir:        paths.WorkDir,
		ProjectDir:     projectFactoriesDir,
		GlobalDir:      paths.UserFactoriesDir(),
		StateDir:       paths.FactoriesStateDir(),
		TrustedProject: opts.TrustedProject,
		KnownSkillIDs:  skillNames(skillRegistry),
		MaxBlockTokens: cfg.Factories.MaxBlockTokens,
		MaxReminders:   cfg.Factories.MaxReminders,
		MaxTraceEvents: cfg.Factories.MaxTraceEvents,
		SamplePrompts:  cfg.Factories.SamplePrompts,
		Disabled:       cfg.Factories.Disabled,
		Redact:         session.Redact,
		VCSSampler:     workingTree(paths.WorkDir),
		SourceTool: func(name string) bool {
			return registryEditTool(registry, name)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("read the factories: %w", err)
	}
	if factoryEngine != nil {
		warnings = append(warnings, factoryEngine.Warnings()...)
	}

	// The factory tools are registered only when the session has a
	// playbook: a tool that always answers "no factory is active" is a
	// tool the model wastes a call on, and a session that never uses a
	// factory does not carry the names either.
	if factoryEngine != nil && len(factoryEngine.Factories()) > 0 {
		for _, name := range []string{"factory_step", "factory_show", "factory_brief"} {
			var tool tools.Tool
			switch name {
			case "factory_step":
				tool = tools.NewFactoryStep(factoryEngine)
			case "factory_show":
				tool = tools.NewFactoryShow(factoryEngine)
			default:
				tool = tools.NewFactoryBrief(factoryEngine)
			}
			if err := registry.Register(tool); err != nil {
				return nil, fmt.Errorf("register the %s tool: %w", name, err)
			}
		}
	}

	// The scheduler of the session owns the scheduled loops. Its jobs are
	// persisted to a file of the user directory keyed by the session id,
	// so a resumed session loads its loops: the scheduler writes the file
	// itself on every change and reads it in Start.
	scheduler := agent.NewScheduler(filepath.Join(paths.SchedulesDir(), sessionID+".json"))

	loop := agent.New(agent.Options{
		Provider:              prov,
		Providers:             providers,
		Tools:                 registry,
		Permission:            policy,
		Recorder:              writer,
		SystemPrompt:          systemPrompt.Text(),
		SystemBlocks:          systemBlocks,
		MemoryBlock:           sessionMemory.mainBlock,
		DeferredBlock:         mcpManager.CatalogBlock,
		Todos:                 taskList,
		SubagentMemory:        subagentMemory(cfg, memoryStore, memoryKey, sessionMemory),
		Isolator:              isolator,
		Sandbox:               sandboxEnv,
		Model:                 modelName,
		Effort:                effort,
		MaxTurns:              cfg.Agent.MaxTurns,
		ContextWindow:         resolvedWindow,
		ContextWindowOverride: contextOverride,
		CompactionThreshold:   cfg.Agent.CompactionThreshold,
		KeepTail:              cfg.Agent.CompactionKeepTail,
		MaxToolResultBytes:    cfg.Agent.MaxToolResultBytes,
		CompactionPrompt:      compactionPath,
		Skills:                skillRegistry,
		Commands:              commandRegistry,
		Subagents:             agentRegistry,
		SubagentBlocks:        subagentBlocks,
		ProviderName:          providerName,
		Windows:               windows,
		InputWindow:           inputWindows,
		PrepareTools:          mcpManager.Start,
		Hooks:                 hookExecutor,
		SessionID:             sessionID,
		WorkDir:               paths.WorkDir,
		Factories:             factoryEngine,
		Verify:                verifyOptions(cfg),
		Checkpointer:          checkpointer,
		AutoReview:            autoReviewOptions(cfg.Permissions.AutoReview),
		Scheduler:             scheduler,
	})

	// The loaded set of the deferred tools belongs to the loop; the
	// manager asks it per request to keep the schemas of these loaded
	// tools out of the catalog.
	mcpManager.SetLoaded(loop.IsLoaded)

	// The failures of asynchronous hooks are remarks of the session, and
	// the loop is what shows them.
	hookExecutor.AsyncNotice = loop.Notice

	// The search tool loads the schemas of deferred MCP tools. It is
	// registered even in a session without MCP servers: its answer then
	// says there are no deferred tools, and the wiring does not depend on
	// whether a server is configured.
	if err := registry.Register(tools.NewSearchTools(
		func() []tools.Tool { return registry.List() },
		loop.MarkLoaded,
		loop.IsLoaded,
	)); err != nil {
		return nil, fmt.Errorf("register the search_tools tool: %w", err)
	}

	// The task tool is registered after the loop is built, because the
	// loop is what runs the subagents. The registry is the same one the
	// loop holds, so the tool is in the list the model sees.
	if len(agentRegistry.List()) > 0 {
		if err := registry.Register(tools.NewTask(loop)); err != nil {
			return nil, fmt.Errorf("register the task tool: %w", err)
		}
	}

	// The background agent tools are always registered on the main
	// session: agent_list reports an empty list, and agent_spawn with an
	// unknown name refuses with the agents of the session. A child never
	// receives them: the depth limit is one.
	for _, tool := range []tools.Tool{
		tools.NewAgentSpawn(loop),
		tools.NewAgentSteer(loop),
		tools.NewAgentWait(loop),
		tools.NewAgentClose(loop),
		tools.NewAgentList(loop),
	} {
		if err := registry.Register(tool); err != nil {
			return nil, fmt.Errorf("register the %s tool: %w", tool.Name(), err)
		}
	}

	// The schedule tools are always registered on the main session: they
	// change the list of scheduled prompts and nothing else, and every
	// scheduled run goes through the same permission checks as a turn. A
	// child never receives them: the schedule belongs to the session.
	for _, tool := range []tools.Tool{
		tools.NewLoopCreate(scheduler, agent.ValidateCron),
		tools.NewLoopList(scheduler),
		tools.NewLoopDelete(scheduler),
		tools.NewLoopMarkDone(scheduler),
	} {
		if err := registry.Register(tool); err != nil {
			return nil, fmt.Errorf("register the %s tool: %w", tool.Name(), err)
		}
	}

	if transcript != nil {
		// The user prompts of the live conversation number the turns of
		// the session: a resumed session continues the numbering it had,
		// and a compaction summary is not a prompt.
		loop.SetUserTurns(liveUserTurns(transcript.Events))

		// A resumed session continues the previous one: the messages,
		// the token accounting and the measurement of the context all
		// come back.
		loop.Restore(agent.History{
			Messages:      transcript.Messages(),
			Usage:         transcript.Usage(),
			UsageByModel:  transcript.UsageByModel(),
			ContextTokens: transcript.ContextTokens(),
		})

		// The task list of the model is rebuilt from the transcript: the
		// calls of the tool are recorded, and a call carries the whole
		// list. The last call wins.
		for _, input := range transcript.TodoCalls("todo") {
			items, ok := todo.ParseItems(input["todos"])
			if !ok {
				continue
			}
			taskList.Set(items)
		}
	}

	sandboxLevel, sandboxCapability := sandboxDescription(sandboxEnv)

	return &Session{
		Loop:              loop,
		Provider:          prov,
		providers:         providers,
		Tools:             registry,
		Shell:             shellTool,
		Skills:            skillRegistry,
		Commands:          commandRegistry,
		Subagents:         agentRegistry,
		Plugins:           pluginSet,
		Hooks:             hookExecutor,
		hooksTrust:        hookTrust,
		HookWarnings:      hookWarnings,
		MCP:               mcpManager,
		MCPWarnings:       mcpWarnings,
		Permission:        policy,
		Todos:             taskList,
		Factories:         factoryEngine,
		Scheduler:         scheduler,
		Mode:              func() string { return string(policy.Mode()) },
		PlanApprover:      planApprover,
		Warnings:          warnings,
		SystemPrompt:      systemPrompt.Text(),
		ModelName:         modelName,
		ContextWindow:     contextWindow,
		MaxTurns:          cfg.Agent.MaxTurns,
		Model:             cfg.Model,
		WorkDir:           paths.WorkDir,
		Branch:            environment.Branch,
		Config:            cfg,
		Paths:             paths,
		ProjectTrusted:    opts.TrustedProject,
		SessionID:         sessionID,
		Version:           opts.Version,
		Store:             store,
		Transcript:        transcript,
		writer:            writer,
		checkpointer:      checkpointer,
		memory:            sessionMemory,
		worktree:          opts.worktree,
		worktreeManager:   opts.worktreeManager,
		ThemeCustoms:      themeCustoms,
		sandboxLevel:      sandboxLevel,
		sandboxCapability: sandboxCapability,
	}, nil
}

// verifyOptions builds the verification gate of the session. The gate is on
// unless the configuration switches it off; a disabled gate is nil.
func verifyOptions(cfg config.Config) *agent.VerifyOptions {
	if cfg.Agent.VerifyDisabled {
		return nil
	}
	return &agent.VerifyOptions{Command: cfg.Agent.VerifyCommand}
}

// loadHooks reads the hooks of the session.
//
// The hooks of the user and of the project are the configuration of the
// user, and they may refuse a call. The hooks of the plugins are a third
// party, and they may only ask that the user decides.
//
// A file that cannot be read is reported and the other hooks still run: a
// broken hooks.json must not take the session down.
func loadHooks(paths config.Paths, pluginSet *plugins.Set, trustedProject bool) ([]hooks.Hook, []error, error) {
	var warnings []error
	var list []hooks.Hook

	sources := []struct {
		path   string
		origin hooks.Source
	}{
		{path: paths.UserHooksFile(), origin: hooks.SourceUser},
	}
	if trustedProject {
		sources = append(sources, struct {
			path   string
			origin hooks.Source
		}{path: paths.ProjectHooksFile(), origin: hooks.SourceProject})
	}

	for _, source := range sources {
		loaded, err := hooks.Load(source.path, source.origin, "")
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		warnings = append(warnings, loaded.Warnings...)
		list = append(list, loaded.Hooks...)
	}

	list = append(list, pluginSet.Hooks()...)

	return list, warnings, nil
}

// openSession starts a new session or continues an existing one.
//
// A resumed session keeps its identity and its file: the history of a
// conversation stays in one transcript, and the events of the resumed part
// follow the events of the part before.
func openSession(store *session.Store, resume *string, info session.SessionInfo) (*session.Transcript, *session.Writer, string, error) {
	if resume == nil {
		writer, id, err := store.CreateNew(info)
		if err != nil {
			return nil, nil, "", err
		}
		return nil, writer, id, nil
	}

	id, err := resolveSessionRef(store, *resume, info.WorkDir)
	if err != nil {
		return nil, nil, "", err
	}

	transcript, err := store.Open(id)
	if err != nil {
		return nil, nil, "", err
	}

	writer, err := store.Reopen(transcript.ID, info)
	if err != nil {
		return nil, nil, "", err
	}

	return transcript, writer, transcript.ID, nil
}

// buildProviders creates the provider that serves the configured model and
// a registry of every configured provider that can be reached in this run.
//
// The provider of the configured model is required: a missing key is an
// error. Any other provider without a key is simply not part of the running
// registry, so the picker shows it unconfigured and a switch to it says to
// run /connect.
func buildProviders(cfg config.Config) (provider.Provider, *provider.Registry, string, error) {
	pc, modelName, err := cfg.ResolveProvider(cfg.Model)
	if err != nil {
		return nil, nil, "", err
	}

	providerName, err := cfg.ProviderNameForModel(cfg.Model)
	if err != nil {
		return nil, nil, "", err
	}

	selected, err := buildProviderClient(cfg, providerName, pc)
	if err != nil {
		return nil, nil, "", err
	}

	built := map[string]provider.Provider{providerName: selected}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		if name != providerName {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		client, err := buildProviderClient(cfg, name, cfg.Providers[name])
		if err != nil {
			// A provider without a key or with an unusable configuration
			// is not available in this run; it stays out of the registry.
			continue
		}
		built[name] = client
	}

	return selected, provider.NewRegistry(built), modelName, nil
}

// buildProviderClient creates the client of one provider from its
// configuration. A required key that is missing is an error, and so is an
// empty effective base URL: a provider without an endpoint cannot serve a
// request, and the failure belongs at build time.
func buildProviderClient(cfg config.Config, providerName string, pc config.ProviderConfig) (provider.Provider, error) {
	apiKey := cfg.APIKey(providerName)
	if apiKey == "" && pc.RequiresAPIKey() {
		return nil, fmt.Errorf(
			"no API key for provider %q: set %s in the environment, or set auth to %q for an unauthenticated local provider",
			providerName, keyEnvName(pc, providerName), config.AuthNone)
	}

	baseURL := pc.BaseURL
	if override := cfg.OverrideBaseURL(providerName); override != "" {
		baseURL = override
	}
	if strings.TrimSpace(baseURL) == "" {
		// A project-only provider may carry api_type and models while its
		// endpoint was stripped (base_url is a user setting). Refuse it
		// here with a clear message instead of failing at the first
		// request with a relative-URL error.
		return nil, fmt.Errorf(
			"provider %q: no base_url configured: base_url is a user setting, not a project setting; set it in the user configuration or a profile, or set %s",
			providerName, config.BaseURLEnvName(providerName))
	}

	// The capability overrides declared in the configuration for this
	// provider's models resolve through the client, since the wire layer
	// is where a clamped effort or a declared level list is applied.
	capabilityOverride := func(model string) (provider.CapabilityOverride, bool) {
		return cfg.CapabilityOverrideFor(providerName, model)
	}

	// The prompt-cache policy is resolved per model from the provider and
	// model declarations: cache_control switches every breakpoint off,
	// cache_ttl selects the one-hour lifetime. The resolver is a pure
	// function of the model because one client serves concurrent calls.
	cachePolicy := func(model string) anthropic.CachePolicy {
		policy := anthropic.CachePolicy{Enabled: true}
		if pc.CacheControl != nil {
			policy.Enabled = *pc.CacheControl
		}
		policy.TTL = cfg.CacheTTLFor(providerName, model)
		return policy
	}

	switch pc.APIType {
	case config.APITypeAnthropic:
		client := anthropic.New(apiKey, baseURL,
			anthropic.WithProviderName(providerName),
			anthropic.WithCapabilityOverride(capabilityOverride),
			anthropic.WithCachePolicy(cachePolicy))
		// The Anthropic API and MiniMax search the web on their own
		// servers, and a gateway that speaks the same format may not:
		// the configuration of the session decides.
		client.SetServerWebSearch(providerServesWebSearch(providerName, pc))
		return client, nil
	case config.APITypeOpenAI:
		return openai.New(apiKey, baseURL,
			openai.WithProviderName(providerName),
			openai.WithCapabilityOverride(capabilityOverride)), nil
	default:
		return nil, fmt.Errorf("provider %q: unknown api_type %q", providerName, pc.APIType)
	}
}

// providerServesWebSearch reports whether a provider runs the web search on
// its own servers, so the session uses that search instead of the one of the
// harness.
//
// An explicit "provider" in the configuration opts in and "harness" opts
// out. An empty value leaves the decision to the default: the Anthropic API
// and MiniMax serve web_search_20250305, a cataloged provider in the
// Anthropic format that is not one of those two does not (Z.ai and Moonshot
// today — their endpoints would receive an unknown tool type), and a custom
// Anthropic-format gateway keeps the historical default because it may
// serve the tool. This is the single rule that decides both the client flag
// and the registration of the harness search tool, so the two agree.
func providerServesWebSearch(providerName string, pc config.ProviderConfig) bool {
	switch pc.WebSearch {
	case config.WebSearchProvider:
		return true
	case config.WebSearchHarness:
		return false
	}
	if pc.APIType != config.APITypeAnthropic {
		return false
	}
	if providerName == "anthropic" || providerName == "minimax" {
		return true
	}
	if cat, ok := provider.CatalogProviderByName(providerName); ok {
		return cat.APIType != config.APITypeAnthropic
	}
	return true
}

// windowFor returns the context window of a model.
//
// The declared window of the configuration always wins over the embedded
// catalog, and the catalog wins over the table of the provider: the
// configuration is what the user declared, and a wrong window would feed
// straight into compaction.
func windowFor(cfg config.Config, providers *provider.Registry, fallback provider.Provider) func(model string) int {
	return func(model string) int {
		if window := cfg.ContextWindowFor(model); window > 0 {
			return window
		}
		if window, ok := provider.CatalogWindow("", model); ok {
			return window
		}
		if providers != nil {
			if p, err := providers.Get(model); err == nil {
				if window := p.ContextWindow(model); window > 0 {
					return window
				}
			}
		}
		if fallback != nil {
			return fallback.ContextWindow(model)
		}
		return 0
	}
}

// inputWindowFor returns the separate input-token limit of a model from the
// resolved capability record (embedded snapshot plus a configuration
// override). Zero means the model does not publish one apart from its
// context window. The loop takes the min with the context window, including
// a session-only override; this function never applies the override itself.
func inputWindowFor(cfg config.Config) func(model string) int {
	return func(model string) int {
		var override *provider.CapabilityOverride
		if o, ok := cfg.CapabilityOverrideFor("", model); ok {
			override = &o
		}
		record, _ := provider.ResolveCapabilities("", model, override)
		return record.InputTokens
	}
}

// keyEnvName returns the environment variable the API key is read from.
func keyEnvName(pc config.ProviderConfig, providerName string) string {
	if pc.APIKeyEnv != "" {
		return pc.APIKeyEnv
	}
	// The name is the one the configuration reads, so the message that
	// tells the user which variable to set names a variable that exists.
	return config.KeyEnvName(providerName)
}

// providerNameOf returns the provider part of a model string.
func providerNameOf(model string) string {
	if idx := strings.Index(model, "/"); idx >= 0 {
		return model[:idx]
	}
	return model
}

// buildTools registers the built-in tools.
//
// The web tools are registered here as well: the fetch is always there, and
// the search of the harness is there when a key is configured and the
// provider of the session does not search on its own servers.
func buildTools(cfg config.Config, resolver *workspace.Resolver, snapshot func(paths []string) error, sensitivePath func(string) bool, sensitiveRoot func(string) bool) (*tools.Registry, *tools.Shell, *sandbox.Sandbox, error) {
	timeout := DefaultShellTimeout
	if cfg.Agent.ShellTimeoutMS > 0 {
		timeout = time.Duration(cfg.Agent.ShellTimeoutMS) * time.Millisecond
	}
	workDir := resolver.Root()

	// The OS sandbox is resolved here and fails the build when this
	// machine cannot enforce the configured level: a session must not run
	// a command unsandboxed when a fence was asked for.
	sandboxEnv, err := resolveSandbox(cfg, workDir)
	if err != nil {
		return nil, nil, nil, err
	}
	shellOptions := []tools.Option{
		tools.WithShellEnv(cfg.Agent.ShellEnvAllow, cfg.Agent.ShellEnv),
		tools.WithWorkDir(workDir),
	}
	if sandboxEnv != nil {
		shellOptions = append(shellOptions, tools.WithSandbox(sandboxEnv))
	}

	// The background tools read and stop the jobs of this shell tool, so
	// they share its job table.
	shell := tools.NewShell(timeout, shellOptions...)

	// Every file tool resolves a relative path against the working
	// directory of the session it was built for, so a session running in
	// a background tab never touches the tree of the active one.
	//
	// One read registry belongs to the tools of this build: read_file and
	// read_files record what they read, and write_file, edit_file and
	// apply_patch refuse to change an existing file the model has not read.
	// A worktree-isolated subagent gets its tools from its own buildTools
	// call, so its read-before-write state is its own; a non-isolated child
	// shares these tool instances and therefore this registry.
	reads := tools.NewReadRegistry()
	readOptions := []tools.Option{tools.WithResolver(resolver), tools.WithWorkDir(workDir), tools.WithReads(reads)}
	writeOptions := []tools.Option{
		tools.WithResolver(resolver), tools.WithWorkDir(workDir), tools.WithSnapshotHook(snapshot), tools.WithReads(reads),
		tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot),
	}
	registry := tools.NewRegistry(
		tools.NewReadFile(readOptions...),
		tools.NewReadFiles(readOptions...),
		tools.NewWriteFile(writeOptions...),
		tools.NewEditFile(writeOptions...),
		tools.NewApplyPatch(writeOptions...),
		tools.NewLs(tools.WithWorkDir(workDir), tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot)),
		tools.NewGlob(tools.WithWorkDir(workDir), tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot)),
		tools.NewGrep(tools.WithWorkDir(workDir), tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot)),
		shell,
		tools.NewShellOutput(shell),
		tools.NewShellStop(shell),
		tools.NewWebFetch(
			fetchTimeout(cfg),
			fetchMaxBytes(cfg),
			fetchMaxTextBytes(cfg),
		),
	)

	return registry, shell, sandboxEnv, nil
}

// fetchTimeout is how long a fetch of the session may take.
func fetchTimeout(cfg config.Config) time.Duration {
	if cfg.Web.Fetch.TimeoutMS > 0 {
		return time.Duration(cfg.Web.Fetch.TimeoutMS) * time.Millisecond
	}
	return tools.DefaultFetchTimeout
}

// fetchMaxBytes is how many bytes of a response the session reads.
func fetchMaxBytes(cfg config.Config) int {
	if cfg.Web.Fetch.MaxBytes > 0 {
		return cfg.Web.Fetch.MaxBytes
	}
	return tools.DefaultMaxBody
}

// fetchMaxTextBytes is how many characters of a page reach the model.
func fetchMaxTextBytes(cfg config.Config) int {
	if cfg.Web.Fetch.MaxTextBytes > 0 {
		return cfg.Web.Fetch.MaxTextBytes
	}
	return tools.DefaultMaxText
}

// buildSearcher returns the searcher of the harness.
//
// It returns nil when the key is not in the environment: the key belongs
// to the user, and a search without one cannot be answered.
func buildSearcher(cfg config.Config) (tools.Searcher, error) {
	switch cfg.Web.Search.Provider {
	case "", config.DefaultWebSearchProvider:
		key := os.Getenv(cfg.Web.Search.APIKeyEnv)
		if key == "" {
			return nil, nil
		}
		timeout := tools.DefaultSearchTimeout
		if cfg.Web.Search.TimeoutMS > 0 {
			timeout = time.Duration(cfg.Web.Search.TimeoutMS) * time.Millisecond
		}
		searcher, err := tools.NewBraveSearch(cfg.Web.Search.BaseURL, key, timeout)
		if err != nil {
			return nil, fmt.Errorf("the web search: %w", err)
		}
		return searcher, nil
	default:
		return nil, fmt.Errorf("the web search: unknown provider %q", cfg.Web.Search.Provider)
	}
}

// providerConfigOf returns the configuration of the provider of a model.
func providerConfigOf(cfg config.Config, model string) config.ProviderConfig {
	pc, _, err := cfg.ResolveProvider(model)
	if err != nil {
		return config.ProviderConfig{}
	}
	return pc
}

// planDecider records what the user decided about a plan.
//
// The decision of the user about a plan changes the mode of the session:
// an approved plan leaves the plan mode, so the writes that follow it are
// allowed. The change survives the session, and the plan tool asks again
// for every plan: the approval of one plan is not the approval of the
// next one.
type planDecider struct {
	// policy holds the mode of the session.
	policy *permission.Policy
}

// PlanDecided implements tools.PlanDecider.
func (d *planDecider) PlanDecided(approved bool) {
	if !approved {
		return
	}

	// The mode only changes when it is the plan mode: a session that was
	// in another mode keeps it.
	if d.policy.Mode() == permission.ModePlan {
		d.policy.SetMode(permission.ModeAcceptEdits)
	}
}

// buildPolicy loads the allowlists and returns the permission policy.
//
// The personal project file wins over the committed policy, which wins over
// the global file.
func buildPolicy(paths config.Paths, mode permission.Mode, resolver *workspace.Resolver, registry *tools.Registry, permissions config.PermissionConfig, trustedProject bool) (*permission.Policy, error) {
	return buildPolicyAt(paths, mode, resolver, registry, paths.WorkDir, permissions, trustedProject, paths.LocalAllowlistFile())
}

// buildPolicyAt loads the allowlists and returns a permission policy for a
// working directory and a resolver.
//
// The session policy uses the working directory and the personal allowlist
// of the project. The policy of an isolated subagent uses the directory of
// its worktree and an empty localPath, so "allow always" degrades to a
// session approval instead of writing a project allowlist from a subagent's
// prompt; the allowlists it reads are the same. A policy rooted inside the
// worktrees directory allows that directory, because the worktrees live
// under the sensitive user directory, and a policy rooted elsewhere gets no
// carve-out.
func buildPolicyAt(paths config.Paths, mode permission.Mode, resolver *workspace.Resolver, registry *tools.Registry, workDir string, permissions config.PermissionConfig, trustedProject bool, localPath string) (*permission.Policy, error) {
	local, err := permission.LoadAllowlist(paths.LocalAllowlistFile())
	if err != nil {
		return nil, err
	}
	project := permission.Allowlist{}
	if trustedProject {
		project, err = permission.LoadAllowlist(paths.ProjectAllowlistFile())
		if err != nil {
			return nil, err
		}
	}
	global, err := permission.LoadAllowlist(paths.UserAllowlistFile())
	if err != nil {
		return nil, err
	}

	// The configuration validated the rules when it was loaded; parsing
	// them again here is how the policy gets the ordered list.
	rules, err := permission.ParseOrderedRulesConfig(permissions.Rules)
	if err != nil {
		return nil, fmt.Errorf("parse permission rules: %w", err)
	}

	sensitiveAllow := canonicalPaths(permissions.SensitivePathsAllow)
	// An isolated worktree lives under ~/.benett/worktrees, inside the user
	// directory that is sensitive by default. The child's own checkout has
	// to stay readable to its tools, so a policy whose working directory is
	// inside the worktrees directory allows that directory and nothing else
	// of the user directory. A normal session gets no carve-out.
	if resolver != nil {
		if wtCanon, err := resolver.Resolve(paths.WorktreesDir()); err == nil &&
			workspace.Within(wtCanon, resolver.Root()) {
			sensitiveAllow = append(sensitiveAllow, wtCanon)
		}
	}

	opts := permission.PolicyOptions{
		Mode:           mode,
		WorkDir:        workDir,
		Workspace:      resolver,
		SensitivePaths: defaultSensitivePaths(paths),
		SensitiveAllow: sensitiveAllow,
		Lists:          []permission.Allowlist{local, project, global},
		Rules:          rules,
		LocalPath:      localPath,
	}
	if registry != nil {
		// Derived lazily: registration of the built-in tools
		// finishes after the policy is built, and the tables are
		// read on the first decision.
		opts.Tables = func() permission.ToolTables {
			return deriveToolTables(registry)
		}
	}
	return permission.NewPolicy(opts), nil
}

// defaultSensitivePaths are the credential stores model read tools may not
// read without an explicit user exception.
func defaultSensitivePaths(paths config.Paths) []string {
	home := filepath.Dir(paths.UserDir)
	relative := []string{
		".ssh", ".aws", ".azure", ".kube", ".docker", ".gnupg",
		".config/gcloud", ".config/gh", ".config/op", ".local/share/keyrings",
		".netrc", ".git-credentials", ".npmrc", ".pypirc",
	}
	out := []string{paths.UserDir}
	if runtime.GOOS == "linux" {
		// procfs exposes the environment and the memory of the processes.
		// The environment of the harness carries its API key, so read_file
		// must not hand /proc/self/environ to the model. The root is listed;
		// the resolver follows /proc/self to /proc/<pid>.
		out = append(out, "/proc")
	}
	for _, name := range relative {
		out = append(out, filepath.Join(home, name))
	}
	return canonicalPaths(out)
}

// canonicalPaths returns the absolute, cleaned form of each path. An
// existing path is resolved through its links when possible; a missing path
// is still compared lexically.
func canonicalPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if _, err := filepath.Abs(path); err != nil {
			continue
		}
		out = append(out, workspace.CanonicalAbs(path))
	}
	return out
}

// runPrint runs one task non-interactively and writes the answer to stdout.
//
// When agent is not empty the task is the brief of that subagent: the main
// model is not called and the result of the subagent is the answer.
func runPrint(ctx context.Context, stdout, stderr io.Writer, sess *Session, task, agent string, quiet ...bool) error {
	quietOutput := len(quiet) > 0 && quiet[0]
	sink := &printSink{out: stdout, notes: stderr, quiet: quietOutput}
	sess.Loop.SetSink(sink)

	// The id of the session goes to stderr: stdout carries the answer of
	// the model, and a script that reads it should not have to strip a
	// header off it.
	fmt.Fprintf(stderr, "session %s\n", sess.SessionID)

	if agent != "" {
		result, err := sess.Loop.RunAgent(ctx, agent, task)
		if err != nil {
			return err
		}
		// The text of a child is not streamed to the session sink, so the
		// result is printed here when the subagent returned one.
		sink.writeFinal(result)
		return nil
	}

	resp, err := sess.Loop.Run(ctx, task)
	if err != nil {
		return err
	}

	// The sink already streamed the text as it arrived. Only a provider
	// that produced nothing printable needs the final answer here.
	sink.writeFinal(resp.Text())
	return nil
}

// runPrintJSON runs one task non-interactively and writes its events to
// stdout as JSON lines.
//
// The session identifier still goes to stderr, as in text mode, and stdout
// carries only the event stream. A run that fails ends its stream with an
// error event and still returns the error; a run that succeeds ends it
// with run_finished, and nothing follows either terminator.
//
// When agent is not empty the task is the brief of that subagent and the
// stream carries its life as the subagent events, followed by the text of
// its result.
func runPrintJSON(ctx context.Context, stdout, stderr io.Writer, sess *Session, task, agent string, quiet bool) error {
	sink := newJSONSink(stdout, sess.SessionID, quiet)
	// cost_usd prices each step with the model in effect at the moment the
	// step closes, from the session configuration; an unpriced model or an
	// unmeasured usage emits null.
	sink.costFn = func(usage provider.Usage) (float64, bool) {
		return costForCallUsage(sess.Config, sess.Loop.RequestModel(), usage)
	}
	sess.Loop.SetSink(sink)
	sink.Session()

	fmt.Fprintf(stderr, "session %s\n", sess.SessionID)

	if agent != "" {
		result, err := sess.Loop.RunAgent(ctx, agent, task)
		if err != nil {
			// A background agent outlives the turn that spawned it: it
			// is stopped before the terminator, so nothing follows it.
			sess.Loop.CloseAgents()
			sink.Failure(err)
			return err
		}
		if result != "" {
			sink.TextDelta(result)
		}
		sess.Loop.CloseAgents()
		sink.RunFinished()
		return nil
	}

	resp, err := sess.Loop.Run(ctx, task)
	if err != nil {
		// A background agent outlives the turn that spawned it: it is
		// stopped and waited for before the terminator, so nothing is
		// emitted after it.
		sess.Loop.CloseAgents()
		sink.Failure(err)
		return err
	}

	// A command of the session (/factory, /btw) or a provider that
	// streams nothing returns its text without a stream event. The step
	// stays open because no usage closed it: run_finished terminates the
	// stream after the text event.
	if !sink.SawText() && resp.Text() != "" {
		sink.TextDelta(resp.Text())
	}
	sess.Loop.CloseAgents()
	sink.RunFinished()
	return nil
}

// printSink writes the assistant text to a writer as it streams.
type printSink struct {
	out io.Writer

	// notes is where the remarks of the session go. They are not part of
	// the answer of the model, so they do not go to the same writer.
	notes io.Writer

	// mu serializes the writes and wrote: a background agent reports to
	// the sink on a goroutine of its own while the turn is writing.
	mu sync.Mutex

	// wrote records that something was written, so the final response
	// is not printed a second time.
	wrote bool

	// quiet keeps tool results out of stdout for scripts that want the
	// answer alone.
	quiet bool
}

// TextDelta implements provider.EventSink.
func (s *printSink) TextDelta(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
	fmt.Fprint(s.out, text)
}

// writeFinal prints the fallback answer when nothing was written yet.
//
// The check and the write happen under the lock of the sink, so a
// background agent cannot interleave a line between them.
func (s *printSink) writeFinal(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote {
		return
	}
	s.wrote = true
	fmt.Fprintln(s.out, text)
}

// ToolCallStarted implements provider.EventSink.
func (s *printSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *printSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *printSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *printSink) ToolResult(id, name, output string, isError bool) {
	if s.quiet {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
	if isError {
		fmt.Fprintf(s.out, "\n[%s failed] %s\n", name, output)
		return
	}
	fmt.Fprintf(s.out, "\n[%s] %s\n", name, output)
}

// TokenUsage implements provider.EventSink.
func (s *printSink) TokenUsage(provider.Usage) {}

// Notice implements agent.NoticeSink.
//
// A remark of the session is reported, so the log of a headless run says
// what the harness did and why. The prefix is the harness and not a hook:
// a remark is not always about a hook.
//
// The remark goes to the error output: stdout carries the answer of the
// model, and a remark is not part of it.
func (s *printSink) Notice(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.notes
	if out == nil {
		out = s.out
	}
	fmt.Fprintf(out, "\n[benett] %s\n", text)
}

// SubagentStarted implements agent.SubagentSink.
//
// A running subagent is reported, so the log of a headless run says that
// one ran and which one it was.
func (s *printSink) SubagentStarted(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "\n[subagent %s] running\n", name)
}

// SubagentActivity implements agent.SubagentSink.
func (s *printSink) SubagentActivity(name, activity string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] %s\n", name, activity)
}

// SubagentFinished implements agent.SubagentSink.
func (s *printSink) SubagentFinished(name string, usage provider.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] finished: %d tokens in, %d tokens out\n",
		name, usage.TotalInputTokens(), usage.OutputTokens)
}

// SubagentFailed implements agent.SubagentSink.
func (s *printSink) SubagentFailed(name string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] failed: %v\n", name, err)
}
