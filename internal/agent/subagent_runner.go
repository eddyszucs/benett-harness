package agent

// The subagent runner's firing and model resolution: hook events
// around a spawn, and the model/window a child runs with.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

// fireRequest runs the hooks of a subagent event with the identity of the
// session.
func (r *SubagentRunner) fireRequest(ctx context.Context, req hooks.Request) []hooks.Outcome {
	if r.hooks == nil {
		return nil
	}
	req.SessionID = r.sessionID
	if req.WorkDir == "" {
		req.WorkDir = r.workDir
	}
	return r.hooks.Fire(ctx, req)
}

// notify shows a remark of the session to the user.
func (r *SubagentRunner) notify(text string) {
	if r.notice != nil {
		r.notice(text)
	}
}

// checkSubagentStart runs the SubagentStart hooks of a spawn.
//
// A refusal of the user or of the project aborts the spawn with the reason
// of the hook in the error; a plugin may not refuse a spawn, and its refusal
// is a notice.
func (r *SubagentRunner) checkSubagentStart(ctx context.Context, def subagent.Agent, brief string) error {
	outcomes := r.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventSubagentStart,
		AgentName: def.Name,
		Brief:     brief,
	})
	if refusal, canceled := blockRefusalOrCancel(ctx, outcomes); canceled != nil {
		return canceled
	} else if refusal != nil {
		return fmt.Errorf("the agent %q was not started: the SubagentStart hook of %s refused the spawn: %s",
			def.Name, refusal.Hook.Describe(), reason(*refusal))
	}
	if plugin := pluginOutcome(outcomes); plugin != nil {
		r.notify(fmt.Sprintf(
			"the SubagentStart hook of the plugin %q refused the agent %q, but a plugin may not refuse a spawn: %s",
			plugin.Hook.Plugin, def.Name, reason(*plugin)))
	}
	return nil
}

// fireSubagentStop runs the SubagentStop hooks when a subagent finished.
//
// The event is informational: the result or the error is handed over capped,
// and the exit status of the hook changes nothing about the outcome.
func (r *SubagentRunner) fireSubagentStop(ctx context.Context, def subagent.Agent, brief, result string, runErr error) {
	text := result
	if runErr != nil {
		text = runErr.Error()
	}
	r.fireRequest(context.WithoutCancel(ctx), hooks.Request{
		Event:     hooks.EventSubagentStop,
		AgentName: def.Name,
		Brief:     brief,
		Result:    limit.Truncated(text, hookContextMaxBytes, "\n[truncated]"),
	})
}

// Spawn runs a subagent and returns its final result.
//
// The brief is the only thing the child knows about the request: the
// conversation of the parent is not the conversation of the child. The
// instructions of the project are inherited, because the child works in the
// same project as its parent.
func (r *SubagentRunner) Spawn(ctx context.Context, name, brief string) (string, error) {
	return r.spawn(ctx, name, brief, "")
}

// spawnModel runs a subagent with a model that overrides the model of the
// definition.
//
// A custom command names its agent and its model together: the command
// overrides the model of the agent it delegates to.
func (r *SubagentRunner) spawnModel(ctx context.Context, name, brief, model string) (string, error) {
	return r.spawn(ctx, name, brief, model)
}

// spawn runs a subagent and returns its final result.
func (r *SubagentRunner) spawn(ctx context.Context, name, brief, modelOverride string) (string, error) {
	def, ok := r.registry.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown agent %q; the agents of this session are: %s",
			name, strings.Join(r.registry.Names(), ", "))
	}

	if strings.TrimSpace(brief) == "" {
		return "", fmt.Errorf("the agent %q was given no brief", name)
	}

	model, window, err := r.modelFor(def, modelOverride)
	if err != nil {
		return "", err
	}

	if err := r.checkSubagentStart(ctx, def, brief); err != nil {
		return "", err
	}

	sink := r.sink()
	if sink != nil {
		sink.SubagentStarted(def.Name)
	}

	result, usage, err := r.run(ctx, def, model, window, brief)
	if err != nil {
		r.fireSubagentStop(ctx, def, brief, "", err)
		if sink != nil {
			sink.SubagentFailed(def.Name, err)
		}
		return "", err
	}

	r.fireSubagentStop(ctx, def, brief, result, nil)
	if sink != nil {
		sink.SubagentFinished(def.Name, usage)
	}
	return result, nil
}

// modelFor returns the model and the context window of a subagent.
//
// A subagent may ask for another model of the same provider, and that model
// has a window of its own. It may not ask for another provider: the session
// is wired to a single backend, and a model of another backend cannot be
// reached from here. An override is the model a custom command asked for
// its agent, and it replaces the model of the definition.
//
// A session-only context-window override of the parent wins over the window
// of the model the child asks for, the same way it survives a mid-session
// model switch.
func (r *SubagentRunner) modelFor(def subagent.Agent, override string) (model string, window int, err error) {
	if override == "" && def.Model == "" {
		window = r.contextWindow()
		if o := r.contextWindowOverride(); o > 0 {
			window = o
		}
		return r.model(), window, nil
	}

	requested := def.Model
	wrongProvider := fmt.Sprintf(
		"the agent %q asks for the model %q, which is served by another provider",
		def.Name, def.Model)
	if override != "" {
		requested = override
		wrongProvider = fmt.Sprintf(
			"the command asks for the model %q of the agent %q, which is served by another provider",
			override, def.Name)
	}

	providerName, name, qualified := splitModel(requested)
	if qualified && providerName != r.providerName() {
		return "", 0, errors.New(wrongProvider)
	}

	window = r.contextWindow()
	if o := r.contextWindowOverride(); o > 0 {
		window = o
	} else if r.windows != nil {
		if w := r.windows(r.qualifyModel(name)); w > 0 {
			window = w
		}
	}
	return name, window, nil
}

// qualifyModel returns a model id as the provider of the parent session
// names it: a model without that provider's prefix is qualified with it,
// including an OpenRouter vendor-prefixed id ("amazon/ergo-1.0:tee"), and a
// model already prefixed with the provider, an empty model or a runner
// without a provider is returned unchanged.
func (r *SubagentRunner) qualifyModel(model string) string {
	if model == "" || r.providerName == nil {
		return model
	}
	name := r.providerName()
	if name == "" || strings.HasPrefix(model, name+"/") {
		return model
	}
	return name + "/" + model
}

// contextWindowOverride returns the session-only context-window override of
// the parent in tokens, or 0 when there is none. A runner constructed
// without the getter has no override.
func (r *SubagentRunner) contextWindowOverride() int {
	if r.contextOverride == nil {
		return 0
	}
	if o := r.contextOverride(); o > 0 {
		return o
	}
	return 0
}

// qualifiedModel returns the qualified "provider/model" id of a model of
// the session's provider. A model already prefixed with that provider is
// returned unchanged; a vendor-prefixed model id is qualified like any
// other model.
func (r *SubagentRunner) qualifiedModel(model string) string {
	if model == "" || r.providerName == nil {
		return model
	}
	name := r.providerName()
	if name == "" || strings.HasPrefix(model, name+"/") {
		return model
	}
	return name + "/" + model
}
