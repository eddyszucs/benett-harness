package app

import (
	"context"
	"fmt"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// noticeRelay is the bridge between the runtime reports of the session —
// hooks and MCP servers — and the interface.
//
// The reports arrive on the goroutines of hooks, background agents and MCP
// servers, and the channel that carries them is closed when the session
// closes. The relay guards the close so a report that arrives after it is
// dropped instead of panicking on a closed channel.
type noticeRelay struct {
	mu     sync.Mutex
	ch     chan string
	closed bool
}

// newNoticeRelay returns a relay with a bounded buffer.
func newNoticeRelay() *noticeRelay {
	return &noticeRelay{ch: make(chan string, 16)}
}

// channel returns the receiving side the interface reads.
func (r *noticeRelay) channel() <-chan string {
	return r.ch
}

// report hands one failure to the interface. A full buffer drops it: a
// broken third party must not block on the notices; the startup warnings
// still carry the failure.
func (r *noticeRelay) report(failure error) {
	if failure == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	select {
	case r.ch <- failure.Error():
	default:
	}
}

// close closes the channel once.
func (r *noticeRelay) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	close(r.ch)
}

// hookInfos renders the loaded hooks of a session for the /hooks modal.
//
// A hook of the user or of a plugin is active. A hook of the project is
// active only when its hash is approved for the project; when the project
// has an approved hash already, an unknown hash is the mark of a hook that
// changed after approval.
func hookInfos(exec *hooks.Executor, trust *hooks.TrustStore, workDir string) []tui.HookInfo {
	if exec == nil {
		return nil
	}
	list := exec.Hooks()
	approvedAny := trust != nil && trust.HasApprovals(workDir)
	out := make([]tui.HookInfo, 0, len(list))
	for i, hook := range list {
		info := tui.HookInfo{
			Index:   i,
			Event:   string(hook.Event),
			Source:  string(hook.Source),
			Matcher: hook.Matcher,
			Handler: hook.Command,
			Status:  "active",
		}
		if info.Matcher == "" || info.Matcher == "*" {
			info.Matcher = "*"
		}
		if hook.MCP != "" {
			info.Handler = "mcp " + hook.MCP
		}
		if hook.Source == hooks.SourcePlugin && hook.Plugin != "" {
			info.Source = "plugin " + hook.Plugin
		}
		if hook.Source == hooks.SourceProject {
			if trust == nil || !trust.IsApproved(workDir, hook.HashForWorkDir(workDir)) {
				info.Approvable = true
				if approvedAny {
					info.Status = "changed"
				} else {
					info.Status = "skipped-unapproved"
				}
			}
		}
		out = append(out, info)
	}
	return out
}

// HooksInfo returns the loaded hooks of the session for the /hooks modal.
func (s *Session) HooksInfo() []tui.HookInfo {
	return hookInfos(s.Hooks, s.hooksTrust, s.WorkDir)
}

// ApproveHook approves a project hook of the session by its loaded index.
//
// The approval is written to the trust store of the user; the executor
// reads the store on every fire, so the hook runs on the next event.
func (s *Session) ApproveHook(index int) error {
	if s.Hooks == nil {
		return fmt.Errorf("hooks: no hooks loaded")
	}
	if s.hooksTrust == nil {
		return fmt.Errorf("hooks: no trust store")
	}
	list := s.Hooks.Hooks()
	if index < 0 || index >= len(list) {
		return fmt.Errorf("hooks: no hook at index %d", index)
	}
	hook := list[index]
	if hook.Source != hooks.SourceProject {
		return fmt.Errorf("hooks: only a project hook can be approved")
	}
	return s.hooksTrust.Approve(s.WorkDir, hook.HashForWorkDir(s.WorkDir))
}

// HookNotify fires the Notification hooks of the session for a moment of
// the interface: "plan" or "background-finished".
//
// The hooks run on a goroutine: a notification is informational and must
// not stall the interface.
func (s *Session) HookNotify(kind string) {
	if s.Hooks == nil {
		return
	}
	request := hooks.Request{
		Event:     hooks.EventNotification,
		Kind:      kind,
		SessionID: s.SessionID,
		WorkDir:   s.WorkDir,
	}
	go s.Hooks.Fire(context.Background(), request)
}
