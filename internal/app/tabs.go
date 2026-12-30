// The opener of sessions for tabs.
//
// The session picker of the interface asks the composition root to open a
// session it does not hold yet. The opener resolves the project of the
// session, applies the trust decision the user stored for that project,
// builds the session exactly as a resumed session is built, and hands the
// interface the pieces of a tab together with the function that closes the
// session again.

package app

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/trust"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// sessionOpener builds sessions for the tabs of the interactive interface
// and owns their release.
type sessionOpener struct {
	ctx         context.Context
	base        Options
	stderr      io.Writer
	trustStore  *trust.Store
	fallbackDir string

	mu      sync.Mutex
	closers []func()
}

// newSessionOpener returns an opener for the interactive session.
//
// base carries the configuration overrides of the command line; fallbackDir
// is the directory a session without a recorded working directory runs in.
func newSessionOpener(ctx context.Context, base Options, stderr io.Writer, trustStore *trust.Store, fallbackDir string) *sessionOpener {
	return &sessionOpener{
		ctx:         ctx,
		base:        base,
		stderr:      stderr,
		trustStore:  trustStore,
		fallbackDir: fallbackDir,
	}
}

// Open builds the session named by a session identifier or name.
//
// The trust decision belongs to the project of that session and comes from
// the user trust store alone: the command line's --trust-project was decided
// for the directory the process started in, so it never grants trust to a
// project picked from the list, and the user is never prompted again.
func (o *sessionOpener) Open(sessionID string) (*tui.OpenedSession, error) {
	paths, err := config.ResolvePaths(o.fallbackDir)
	if err != nil {
		return nil, fmt.Errorf("resolve paths: %w", err)
	}
	store := session.NewStore(paths.SessionsDir())
	id, err := store.FindByNameOrID(sessionID)
	if err != nil {
		return nil, err
	}
	transcript, err := store.Open(id)
	if err != nil {
		return nil, err
	}
	workDir := transcript.WorkDir()
	if workDir == "" {
		workDir = o.fallbackDir
	}

	dirs, err := config.ResolvePaths(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve paths: %w", err)
	}
	trusted := o.trustStore.IsTrusted(dirs.WorkDir)

	resume := id
	buildOpts := Options{
		Version:        o.base.Version,
		Model:          o.base.Model,
		Profile:        o.base.Profile,
		WorkDir:        workDir,
		Effort:         o.base.Effort,
		PermissionMode: o.base.PermissionMode,
		Prompt:         o.base.Prompt,
		Resume:         &resume,
		MCPEager:       o.base.MCPEager,
		TrustedProject: trusted,
	}
	if err := enterWorkDir(buildOpts); err != nil {
		return nil, err
	}
	sess, err := Build(buildOpts)
	if err != nil {
		return nil, err
	}
	opened, err := o.wire(sess)
	if err != nil {
		_ = sess.Close("failed")
		return nil, err
	}
	return opened, nil
}

// wire starts the session for the interactive interface and returns the
// values of its tab.
func (o *sessionOpener) wire(sess *Session) (*tui.OpenedSession, error) {
	notices := newNoticeRelay()
	report := notices.report
	sess.Hooks.SetReport(report)
	sess.Loop.StartSession(o.ctx)
	sess.MCP.SetReport(report)
	if o.base.MCPEager {
		if err := sess.MCP.Start(o.ctx); err != nil {
			return nil, err
		}
	}

	var once sync.Once
	closeFn := func() {
		once.Do(func() {
			if err := sess.Close("completed"); err != nil {
				fmt.Fprintf(o.stderr, "benett: close the session: %v\n", err)
			}
			notices.close()
		})
	}
	o.mu.Lock()
	o.closers = append(o.closers, closeFn)
	o.mu.Unlock()

	agentsFn, steerAgentFn, closeAgentFn, spawnAgentFn := sessionAgentWiring(sess.Loop, o.ctx)
	loopsFn, createLoopFn, deleteLoopFn := sessionLoopWiring(sess.Scheduler)
	return &tui.OpenedSession{
		Loop:            sess.Loop,
		SessionID:       sess.SessionID,
		Title:           sessionTitle(sess.Store, sess.SessionID),
		WorkDir:         sess.WorkDir,
		Branch:          sess.Branch,
		Model:           sess.Model,
		ContextWindow:   sess.ContextWindow,
		ProjectTrust:    projectTrustLabel(sess.ProjectTrusted, projectNeedsTrust(sess.Paths, sess.Config.ProjectWarnings)),
		Profile:         sess.Config.Profile,
		Usage:           sess.Loop.Usage(),
		History:         resumedHistory(sess.Transcript),
		Notices:         sessionNotices(sess),
		RuntimeNotices:  notices.channel(),
		Preview:         toolPreview(sess.Tools),
		Skills:          sess.Skills.List(),
		Commands:        sess.Commands.List(),
		Subagents:       sess.Subagents.List(),
		Plugins:         sess.Plugins.List(),
		MCPSessions:     sess.MCP.Sessions,
		MCPServers:      sess.MCPServers,
		MCPAuthenticate: sess.MCPAuthenticate,
		MCPLogout:       sess.MCPLogout,
		Todos:           sess.Todos.Items,
		Files:           sess.Files,
		Mode:            sess.Mode,
		PlanApprover:    sess.PlanApprover,
		Asker:           sess.Asker,
		Undo:            sess.Undo,
		Redo:            sess.Redo,
		RewindTo:        sess.RewindTo,
		Diff:            sess.Diff,
		CompactNow:      sess.Loop.CompactWithFocus,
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
		Memory:           sess.MemoryState,
		ToggleMemory:     sess.ToggleMemory,
		WipeMemory:       sess.WipeMemory,
		PermissionsInfo:  sess.PermissionsInfo,
		SessionUsage:     sess.SessionUsage,
		SessionCost:      sess.Cost,
		Doctor:           sess.Doctor,
		HooksInfo:        sess.HooksInfo,
		ApproveHook:      sess.ApproveHook,
		HookNotify:       sess.HookNotify,
		Close:            closeFn,
	}, nil
}

// closeAll closes every session the opener built. Every close is idempotent,
// so a tab the interface already closed is not closed twice on the outside.
func (o *sessionOpener) closeAll() {
	o.mu.Lock()
	closers := o.closers
	o.closers = nil
	o.mu.Unlock()
	for _, closer := range closers {
		closer()
	}
}

// sessionTitle returns the display title of a session: its name when it has
// one and its title otherwise. An unreadable summary has no title.
func sessionTitle(store *session.Store, id string) string {
	if store == nil || id == "" {
		return ""
	}
	summary, err := store.GetSummary(id)
	if err != nil {
		return ""
	}
	if summary.Name != "" {
		return summary.Name
	}
	return summary.Title
}
