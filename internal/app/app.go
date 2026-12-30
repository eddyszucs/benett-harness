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
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/plugins"
	"github.com/eddyszucs/benett-harness/internal/provider"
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

	// PrintMode reports whether the task of Print was named by the
	// --print flag itself, as opposed to a positional task. Two
	// validations hang on the distinction: --print needs its task,
	// and --agent (which delegates the print task to a subagent)
	// requires --print even when a positional task is present.
	PrintMode bool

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
	if err := validateOptions(opts); err != nil {
		return err
	}

	format := opts.Format
	if format == "" {
		format = formatText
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
	if err := prepareRunEnvironment(ctx, &opts, originalWorkDir, initialDir, invokedWorkDir, explicitTrust, trustStore, true); err != nil {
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

// prepareRunEnvironment prepares one Run: it resolves the
// working directory of the session (resume and named fork
// first), applies the trust decision of the user for the
// invoked directory, creates the worktree when asked, moves
// the process into the directory and writes a bare fork.
func prepareRunEnvironment(ctx context.Context, opts *Options, originalWorkDir, initialDir, invokedWorkDir string, explicitTrust bool, trustStore *trust.Store, applyUserDecision bool) error {
	opts.WorkDir = originalWorkDir
	dirs, err := config.ResolvePaths(opts.WorkDir)
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	if err := restoreResumeWorkDir(opts, dirs); err != nil {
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
		source, err := prepareForkSource(store, opts)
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
		baseCfg, err := cli.LoadConfig(dirs, opts.TrustedProject, opts.Profile)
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
	if err := enterWorkDir(*opts); err != nil {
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
			source, err = prepareForkSource(store, opts)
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
	return "", tui.Run(ctx, tuiOptionsFor(sess, ctx, opener, runtimeNotices, closeSession, stderr))
}

// tuiOptionsFor builds the interface options of one interactive
// session: every wiring from the built session to the TUI.
func tuiOptionsFor(sess *Session, ctx context.Context, opener *sessionOpener, runtimeNotices <-chan string, closeSession func(reason string) error, stderr io.Writer) tui.Options {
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
	return tui.Options{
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
		Asker:              sess.Asker,
		History:            resumedHistory(sess.Transcript),
		Notices:            sessionNotices(sess),
		RuntimeNotices:     runtimeNotices,
		OpenSession:        opener.Open,
		Undo:               sess.Undo,
		Redo:               sess.Redo,
		RewindTo:           sess.RewindTo,
		Diff:               sess.Diff,
		CompactNow:         sess.Loop.CompactWithFocus,
		FactoryCommand: func(text string) (string, string, error) {
			result, err := sess.Factories.Command(text)
			return result.Output, result.Prompt, err
		},
		ApproveLast:      sess.ApproveLast,
		Agents:           agentsFn,
		SteerAgent:       steerAgentFn,
		Steer:            sess.Steer,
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
	}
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
	if _, err := cli.LoadConfig(paths, opts.TrustedProject, opts.Profile); err != nil {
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
// projectNeedsTrust reports whether a project contains a component or a
// setting that trust would enable. The check is used only for the warning:
// an untrusted project is disabled whether or not the warning is shown.
func projectNeedsTrust(paths config.Paths, warnings []string) bool {
	if len(warnings) > 0 {
		return true
	}
	for _, path := range []string{
		paths.ProjectConfigFile(),
		paths.ProjectAllowlistFile(),
		paths.LocalAllowlistFile(),
		paths.ProjectFactoriesDir(),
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

	// Asker asks the user a structured question for the ask_user tool.
	// The tool holds an adapter over the same object.
	Asker *tui.Asker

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

	// files is the cached @-completion list (see files.go).
	files fileListCache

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
	if s.Loop != nil {
		// A steer accepted in the last moment of a run may still
		// sit in the queue: deliver it before the transcript
		// closes, or the interface showed a message the record
		// never carried.
		if _, err := s.Loop.FlushSteer(); err != nil {
			errs = append(errs, fmt.Errorf("deliver queued steers: %w", err))
		}
	}
	if s.writer != nil {
		errs = append(errs, s.writer.Close(reason))
	}
	return errors.Join(errs...)
}
