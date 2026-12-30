package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// Diff computes the diff of a scope for the session: its working
// directory, its identifier and its snapshot store.
func (s *Session) Diff(scope tui.DiffScope) (*tui.DiffView, error) {
	return cli.ComputeDiff(context.Background(), s.WorkDir, s.SessionID, s.Paths.SnapshotsDir(), scope)
}

// mcpRows returns the configured MCP servers of the session with their
// sign-in state.
func (s *Session) mcpRows() []cli.MCPServerRow {
	if s == nil {
		return nil
	}
	servers, _, err := cli.LoadMCPServers(s.Paths, s.ProjectTrusted)
	if err != nil {
		return nil
	}
	store := mcp.NewTokenStore(s.Paths.MCPAuthDir())
	now := time.Now()
	rows := make([]cli.MCPServerRow, 0, len(servers))
	for _, server := range servers {
		rows = append(rows, cli.MCPRowFor(server, store, now))
	}
	return rows
}

// MCPServers returns the configured MCP servers with their sign-in state
// for the /mcp modal.
func (s *Session) MCPServers() []tui.MCPAuthState {
	rows := s.mcpRows()
	out := make([]tui.MCPAuthState, 0, len(rows))
	for _, row := range rows {
		state := tui.MCPAuthState{
			Name:     row.Name,
			Type:     row.Type,
			Endpoint: row.Endpoint,
			Auth:     row.Auth,
			Status:   row.Status,
			Disabled: row.Disabled,
		}
		if row.ExpiresAt != "" {
			if when, err := time.Parse(time.RFC3339, row.ExpiresAt); err == nil {
				state.ExpiresAt = when
			}
		}
		out = append(out, state)
	}
	return out
}

// MCPAuthenticate signs in to one HTTP MCP server from the /mcp modal: the
// loopback browser flow only, no paste prompt (the modal has no input line;
// the error tells the user to run `benett mcp auth <name>` in a terminal).
func (s *Session) MCPAuthenticate(ctx context.Context, name string) error {
	servers, _, err := cli.LoadMCPServers(s.Paths, s.ProjectTrusted)
	if err != nil {
		return err
	}
	for _, server := range servers {
		if server.Name != name {
			continue
		}
		if server.Stdio() {
			return fmt.Errorf("the MCP server %q is a stdio server: only HTTP servers support OAuth sign-in", name)
		}
		store := mcp.NewTokenStore(s.Paths.MCPAuthDir())
		_, err := mcp.Authorize(ctx, store, server, mcp.AuthorizeOptions{OpenBrowser: mcp.OpenBrowser})
		return err
	}
	return fmt.Errorf("the MCP server %q is not configured", name)
}

// MCPLogout removes the stored sign-in of one MCP server.
func (s *Session) MCPLogout(name string) error {
	if s == nil {
		return fmt.Errorf("no session")
	}
	store := mcp.NewTokenStore(s.Paths.MCPAuthDir())
	return store.Delete(name)
}

// Cost returns the estimated cost of the session in US dollars and whether
// the total is complete: priced is false when the session spent no tokens or
// when any model that spent tokens has no known price.
func (s *Session) Cost() (usd float64, priced bool) {
	if s == nil || s.Loop == nil {
		return 0, false
	}

	byModel := s.Loop.UsageByModel()
	if len(byModel) == 0 {
		return 0, false
	}

	for model, usage := range byModel {
		input := usage.TotalInputTokens()
		if input == 0 && usage.OutputTokens == 0 {
			continue
		}
		cost, ok := cli.CostForModelUsage(s.Config, model, usage)
		if !ok {
			return 0, false
		}
		usd += cost
	}
	if usd == 0 && !anyTokens(byModel) {
		return 0, false
	}
	return usd, true
}

// anyTokens reports whether any row of a usage map spent tokens.
func anyTokens(byModel map[string]provider.Usage) bool {
	for _, usage := range byModel {
		if usage.TotalInputTokens() > 0 || usage.OutputTokens > 0 {
			return true
		}
	}
	return false
}

// SessionUsage returns the per-model usage and estimated cost of the session
// for the /usage modal, sorted by model.
func (s *Session) SessionUsage() []tui.ModelUsageView {
	if s == nil || s.Loop == nil {
		return nil
	}

	byModel := s.Loop.UsageByModel()
	names := make([]string, 0, len(byModel))
	for model := range byModel {
		names = append(names, model)
	}
	sort.Strings(names)

	views := make([]tui.ModelUsageView, 0, len(names))
	for _, model := range names {
		usage := byModel[model]
		view := tui.ModelUsageView{
			Model:         model,
			Input:         usage.TotalInputTokens(),
			Output:        usage.OutputTokens,
			CacheRead:     usage.CacheReadTokens,
			CacheCreation: usage.CacheCreationTokens,
		}
		if cost, ok := cli.CostForModelUsage(s.Config, model, usage); ok {
			view.Priced = true
			view.CostUSD = cost
		}
		views = append(views, view)
	}
	return views
}

// Doctor returns the setup checks of the session for the /doctor modal.
func (s *Session) Doctor(ctx context.Context) []tui.DoctorCheck {
	if s == nil {
		return nil
	}
	return cli.RunDoctorChecks(ctx, s.Paths, cli.DoctorOptions{Version: s.Version})
}

// Undo rolls back the last live turn of the session: the conversation and
// the files benett's edit tools changed. The undone prompt is returned so
// the interface can put it back in the input box.
func (s *Session) Undo() (tui.RewindResult, error) {
	raw, err := s.Store.Open(s.SessionID)
	if err != nil {
		return tui.RewindResult{}, err
	}
	count := cli.LiveUserTurns(raw.Events)
	if count == 0 {
		return tui.RewindResult{}, errors.New("nothing to undo: the session has no live prompt")
	}
	return s.RewindTo(count, session.ScopeBoth)
}

// Redo brings back the turn the last undo rolled back.
func (s *Session) Redo() (tui.RewindResult, error) {
	raw, err := s.Store.Open(s.SessionID)
	if err != nil {
		return tui.RewindResult{}, err
	}
	info, ok := session.CanRedo(raw.Events)
	if !ok {
		return tui.RewindResult{}, errors.New("nothing to redo")
	}
	scope := info.Scope
	if !cli.ValidRewindScope(scope) {
		scope = session.ScopeBoth
	}

	if cli.ScopeTouchesCode(scope) {
		checkpointer, err := s.checkpointerFor(s.SessionID, s.WorkDir)
		if err != nil {
			return tui.RewindResult{}, err
		}
		if _, _, err := checkpointer.RestoreRedo(info.RedoCheckpoint); err != nil {
			return tui.RewindResult{}, fmt.Errorf("redo the files: %w", err)
		}
	}

	if err := s.Loop.AppendEvent(session.Event{
		Type: session.EventRewindRedo,
		Rewind: &session.RewindInfo{
			TargetSeq:       info.TargetSeq,
			TargetUserIndex: info.TargetUserIndex,
			Scope:           scope,
			RedoCheckpoint:  info.RedoCheckpoint,
		},
	}); err != nil {
		return tui.RewindResult{}, fmt.Errorf("record the redo: %w", err)
	}

	return s.finishRewind("", scope, cli.ScopeTouchesConversation(scope))
}

// RewindTo rolls the session back to before the 1-based live user prompt
// userIndex with the given scope: both, conversation or code.
func (s *Session) RewindTo(userIndex int, scope string) (tui.RewindResult, error) {
	if !cli.ValidRewindScope(scope) {
		return tui.RewindResult{}, fmt.Errorf("unknown rewind scope %q (want %s, %s or %s)",
			scope, session.ScopeBoth, session.ScopeConversation, session.ScopeCode)
	}
	// A scheduled run bypasses the running guard of the interface, and a
	// rewind during a turn would race the checkpointer and the loop. The
	// loop methods guard themselves too; this is defense in depth at the
	// app layer, before any checkpoint work.
	if s.Loop != nil && s.Loop.Busy() {
		return tui.RewindResult{}, errors.New("session is busy")
	}

	raw, err := s.Store.Open(s.SessionID)
	if err != nil {
		return tui.RewindResult{}, err
	}
	live := session.LiveEvents(raw.Events)
	targetSeq, prompt, err := cli.RewindTarget(live, userIndex)
	if err != nil {
		return tui.RewindResult{}, err
	}

	redoKey := ""
	var checkpointer *session.Checkpointer
	if cli.ScopeTouchesCode(scope) {
		checkpointer, err = s.checkpointerFor(s.SessionID, s.WorkDir)
		if err != nil {
			return tui.RewindResult{}, err
		}
		// The redo checkpoint captures the current state of every file the
		// restore is about to touch, before the restore changes it.
		redoKey = strconv.Itoa(raw.LastSeq() + 1)
		affected, err := checkpointer.AffectedPaths(userIndex - 1)
		if err != nil {
			return tui.RewindResult{}, err
		}
		if err := checkpointer.CaptureRedoState(affected, redoKey); err != nil {
			return tui.RewindResult{}, fmt.Errorf("capture the redo state: %w", err)
		}
		if _, _, err := checkpointer.RestoreTo(userIndex - 1); err != nil {
			return tui.RewindResult{}, cli.RollbackFailedRewind(checkpointer, redoKey, fmt.Errorf("restore the files: %w", err))
		}
	}

	if err := s.Loop.AppendEvent(session.Event{
		Type: session.EventRewind,
		Rewind: &session.RewindInfo{
			TargetSeq:       targetSeq,
			TargetUserIndex: userIndex,
			Scope:           scope,
			RedoCheckpoint:  redoKey,
		},
	}); err != nil {
		recordErr := fmt.Errorf("record the rewind: %w", err)
		if checkpointer != nil {
			return tui.RewindResult{}, cli.RollbackFailedRewind(checkpointer, redoKey, recordErr)
		}
		return tui.RewindResult{}, recordErr
	}

	return s.finishRewind(prompt, scope, cli.ScopeTouchesConversation(scope))
}

// finishRewind reloads the live events after a rewind event was recorded
// and rebuilds the loop when the conversation changed.
//
// The ledger of the factories is historical and is not rolled back: the
// playbooks were run in the session, and a rewind of the conversation does
// not unrun them. The hook writes of a file are restored, the factory
// state is not.
func (s *Session) finishRewind(prompt, scope string, rebuild bool) (tui.RewindResult, error) {
	raw, err := s.Store.Open(s.SessionID)
	if err != nil {
		return tui.RewindResult{}, err
	}
	live := session.LiveEvents(raw.Events)

	if rebuild {
		transcript := &session.Transcript{ID: s.SessionID, Events: live}
		s.Loop.Reset()
		s.Loop.Restore(agent.History{
			Messages:      transcript.Messages(),
			Usage:         transcript.Usage(),
			UsageByModel:  transcript.UsageByModel(),
			ContextTokens: transcript.ContextTokens(),
			InvokedSkills: invokedSkillsHistory(transcript.InvokedSkillDetails()),
		})
		s.Loop.SetUserTurns(cli.LiveUserTurns(live))
	}

	return tui.RewindResult{
		Prompt:        prompt,
		Scope:         scope,
		Events:        live,
		Usage:         s.Loop.Usage(),
		ContextTokens: s.Loop.ContextTokens(),
	}, nil
}

// checkpointerFor returns the checkpointer of a session, bound to its
// working directory.
func (s *Session) checkpointerFor(sessionID, workDir string) (*session.Checkpointer, error) {
	if workDir == "" {
		return nil, fmt.Errorf("session %s has no working directory", sessionID)
	}
	if s.checkpointer != nil {
		return s.checkpointer, nil
	}
	return session.NewCheckpointer(s.Paths.SnapshotsDir(), sessionID, workDir), nil
}
