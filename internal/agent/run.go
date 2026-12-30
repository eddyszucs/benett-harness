package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

func turnWarningText(remaining, total int) string {
	return fmt.Sprintf("Turn budget: %d of %d turns remaining. Start wrapping up: stop opening new work and converge on the final status report (done, not done, next step), which the last turn asks for with the tools disabled.", remaining, total)
}

// preparedPrompt is the state the preparation of one request
// hands to the turn loop.
type preparedPrompt struct {
	promptOrigin string
	hookBlocks   []provider.SystemBlock
	skillBlock   string
	model        string
	window       int
	endTurn      func()
	completed    bool
	emptyRetries int
}

// turnResult is the outcome of one turn iteration: done carries
// the response the run returns.
type turnResult struct {
	resp *provider.Response
	done bool
}

// run executes one request. Only runAs calls it, and runAs holds the busy
// flag for the whole turn.
func (l *Loop) run(ctx context.Context, prompt, origin string) (*provider.Response, error) {
	prepared, resp, handled, err := l.preparePrompt(ctx, prompt, origin)
	if err != nil {
		return nil, err
	}
	if handled {
		return resp, nil
	}
	if prepared.endTurn != nil {
		defer prepared.endTurn()
	}

	// A turn that does not end with an answer was interrupted: the user
	// stopped it or a call failed. The stop check of such a turn is
	// skipped, because nagging about a job the user stopped is noise.
	defer func() {
		if l.factories != nil && !l.delegated && !prepared.completed {
			l.factories.TurnInterrupted()
		}
	}()

	// Steers that arrived after the last beforeCall drain — while
	// the model was finishing its answer — would otherwise sit in
	// the queue past the end of the run: the next run does not
	// drain before its first call, and a run that answers without
	// tool calls never drains at all. Deliver them into the
	// conversation as the run ends, so they stand recorded, in
	// order, ahead of whatever the user asks next.
	defer func() {
		if _, err := l.drainSteerClosing(); err != nil {
			l.notice(fmt.Sprintf("agent: deliver a steered prompt: %v", err))
		}
	}()

	for turn := 0; turn < l.maxTurns; turn++ {
		result, err := l.runTurn(ctx, turn, prepared)
		if err != nil {
			return nil, err
		}
		if result.done {
			return result.resp, nil
		}
	}

	return nil, fmt.Errorf("agent: gave up after %d turns without a final answer", l.maxTurns)
}

// preparePrompt runs every stage before the turn loop: the
// one-shot commands (/factory, /btw, /compact, a custom command),
// the UserPromptSubmit hooks, the skill resolution, the model
// choice and the admission of the prompt. A non-nil response with
// handled true is the answer of a stage that never reaches the
// model.
func (l *Loop) preparePrompt(ctx context.Context, prompt, origin string) (*preparedPrompt, *provider.Response, bool, error) {
	l.stuck.reset()
	if l.provider == nil {
		return nil, nil, false, fmt.Errorf("agent: no provider configured")
	}

	// The verification gate tracks one run: the edits and the checks of
	// the previous request are not this request's. A delegated child
	// shares the tracker of its parent and never resets it.
	if l.verify.tracker != nil && l.verify.owned {
		l.verify.tracker.reset()
	}

	// The git state of the state block is read at most once per turn:
	// a tree that changed between turns is read again, and rendering the
	// system blocks per iteration never spawns git per call.
	l.resetGitCache()

	prompt, promptOrigin, commandModel, commandPath, resp, handled, err := l.applyPromptCommands(ctx, prompt, origin)
	if err != nil {
		return nil, nil, false, err
	}
	if handled {
		return nil, resp, true, nil
	}

	var endTurn func()
	hookBlocks, err := l.runPromptHooks(ctx, prompt)
	if err != nil {
		return nil, nil, false, err
	}

	// A session without skills has no commands: a message that starts
	// with a slash is a request like any other. A subagent has no
	// skills, so the brief of a subagent is never a command. A custom
	// command already expanded into the prompt and is not a skill as
	// well, even when the expansion starts with a slash.
	var invocation skills.Invocation
	if !commandPath && l.skills != nil {
		resolved, err := l.skills.Resolve(prompt)
		if err != nil {
			return nil, nil, false, err
		}
		invocation = resolved
	}

	model, window, err := l.modelFor(invocation, commandModel)
	if err != nil {
		return nil, nil, false, err
	}

	// The body of the skill goes to the end of the system prompt of the
	// turn: the instructions of a skill are nearer than the instructions
	// of the project, and the nearest instruction has the last word. The
	// message of the user stays what the user typed.
	var skillBlock string
	if invocation.Command {
		skillBlock = invocation.SystemBlock()

		// The transcript records the name of the skill. The body of a
		// skill is part of the system prompt of the turn and the
		// transcript does not hold the system prompt, so the name is
		// what a resumed session keeps.
		if err := l.record(session.Event{
			Type:  session.EventSkillInvocation,
			Skill: &session.SkillInfo{Name: invocation.Skill.Name, Via: "name"},
		}); err != nil {
			return nil, nil, false, err
		}
	}

	// The admission of the prompt is the moment the intent rules read:
	// a prompt that implies a job puts the playbook in front of the model
	// before the first tool call of the turn.
	if l.factories != nil && !l.delegated {
		l.factories.HandlePrompt(prompt, promptOrigin)
		l.factories.TurnStart()
	}

	// The prompt is about to become a turn of the session. A subagent's
	// run is not a turn of the session: its edits snapshot into the turn
	// of the parent through the tools they share. /btw and a factory
	// command that only answered returned before this point.
	if !l.delegated {
		l.userTurns++
		if l.checkpointer != nil {
			l.checkpointer.BeginTurn(l.userTurns)
			endTurn = l.checkpointer.EndTurn
		}
	}

	userContent, err := l.userContent(ctx, prompt, promptOrigin, model)
	if err != nil {
		return nil, nil, false, err
	}
	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleUser,
		Content: userContent,
	})

	if err := l.record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: recordBlocks(userContent)},
	}); err != nil {
		return nil, nil, false, err
	}

	return &preparedPrompt{
		promptOrigin: promptOrigin,
		hookBlocks:   hookBlocks,
		skillBlock:   skillBlock,
		model:        model,
		window:       window,
		endTurn:      endTurn,
	}, nil, false, nil
}

// beforeCall is the per-iteration preparation before the model
// call: a arrived steer, the lazy start of the tools, the
// compaction when the measured context crossed the threshold, and
// the pruning of old results under pressure.
func (l *Loop) beforeCall(ctx context.Context, turn int, model string, window int) error {
	// A steer that arrived while the previous turn ran reaches the
	// model as a user message before the next call. The first call is
	// not preceded by a steer: a message that arrives before the
	// child started is part of the brief.
	if turn > 0 {
		steered, err := l.drainSteer()
		if err != nil {
			return err
		}
		if steered > 0 {
			l.stuck.reset()
		}
	}

	// The tools of the session may not all be there yet: the MCP
	// servers are started when the session first needs them, and
	// their tools appear in the list below.
	if err := l.prepare(ctx); err != nil {
		return err
	}

	// The context is measured, not guessed, and the compaction
	// happens before the call that would not fit. The threshold runs
	// against the compaction window: the context window capped by the
	// separate input limit of the model when it has one.
	compactionWindow := l.compactionWindowFor(model, window)
	compacted, err := l.compactIfNeeded(ctx, model, compactionWindow)
	if err != nil {
		return err
	}

	// Old tool results are pruned only under memory pressure, and not
	// on the iteration that just compacted: the context measurement is
	// the one from before the compaction, and pruning against it would
	// rewrite results the summary just decided to keep. A provider
	// that reports no usage leaves the context unmeasured and never
	// prunes.
	if !compacted && l.shouldPrune(compactionWindow) {
		l.messages = pruneToolResultsWithPolicy(
			l.messages,
			inFlightPathsWithPolicy(l.messages, l.workDir, l.toolPolicy),
			l.workDir,
			l.toolPolicy,
		)
	}

	return nil
}

// buildRequest assembles the request of one iteration: the system
// blocks, the trailing per-call context (the skill body, the hook
// blocks, the turn-cap blocks), the tool definitions, and the model
// actually serving the turn. The second result reports the wrap-up
// turn.
func (l *Loop) buildRequest(ctx context.Context, turn int, model string, prepared *preparedPrompt) (provider.Request, bool) {
	finalTurn := turn == l.maxTurns-1
	// The system blocks are the session's static and dynamic halves,
	// built once: they never change between calls, so the cached
	// prompt prefix stays byte-identical. Everything that changes
	// per call — the body of an invoked skill, the playbooks of the
	// active factories, the recollection blocks, the hook context
	// and the turn-cap warnings — rides in one trailing text block
	// at the very end of the request (see trailingTexts), so a
	// change there rewrites only the tail, after the cached prefix.
	// A factory that started in the middle of the turn still reaches
	// the call that follows it: the trailing block is rebuilt for
	// every call.
	//
	// The cap wraps up instead of cutting off: from warnTurn on,
	// every call carries a budget warning; the last turn disables
	// the tools and the provider-side search and asks for a final
	// status report.
	warnTurn := l.maxTurns * 4 / 5

	systemBlocks := append([]provider.SystemBlock(nil), l.systemBlocks...)
	trailing := l.trailingTexts(prepared.skillBlock)
	for _, hookBlock := range prepared.hookBlocks {
		// Hook texts carry no leading separator (they were system
		// blocks, joined by the wire): give them the same "\n" the
		// other trailing parts carry, or the label runs into the
		// previous part's last line.
		trailing = append(trailing, "\n"+hookBlock.Text)
	}

	var (
		webSearch bool
		toolDefs  []provider.ToolDefinition
	)
	if finalTurn {
		trailing = append(trailing, "\n"+finalTurnReport)
	} else {
		if turn >= warnTurn {
			trailing = append(trailing, "\n"+turnWarningText(l.maxTurns-turn, l.maxTurns))
		}
		webSearch = l.allowServerSearch(ctx)
		toolDefs = l.toolDefinitions(webSearch)
	}

	// A loop configured with the SystemPrompt string alone has to
	// carry that prompt as the first system block whenever the
	// request carries any blocks at all — a hook, memory, the
	// deferred catalog, the compacted-state block, or the warnings
	// of the turn cap — because SystemText reads the blocks instead
	// of the string. A normal turn with no blocks stays on the
	// System string alone.
	if len(trailing) > 0 && len(l.systemBlocks) == 0 && l.systemPrompt != "" {
		systemBlocks = append([]provider.SystemBlock{{Text: l.systemPrompt}}, systemBlocks...)
	}

	req := provider.Request{
		Model:        model,
		System:       l.systemPrompt,
		SystemBlocks: systemBlocks,
		Messages:     withTrailing(l.messages, trailingText(trailing)),
		Tools:        toolDefs,
		WebSearch:    webSearch,
		Effort:       l.effort,
	}
	// Record the model actually serving this request (a skill or
	// command override included) before the call can emit usage.
	l.setRequestModel(l.qualifiedModel(model))

	return req, finalTurn
}

// trailingText joins the volatile per-call texts into the one
// trailing block of the request. The parts carry their own "\n"
// separators, as they did between system blocks; the first one is
// dropped so the block does not start with a blank line.
func trailingText(texts []string) string {
	if len(texts) == 0 {
		return ""
	}
	return strings.TrimPrefix(strings.Join(texts, ""), "\n")
}

// withTrailing returns a request-local copy of the conversation with
// the trailing text appended: into the last user message when the
// conversation ends with one, as a new user message otherwise. The
// conversation itself is never touched — the trailing block is
// per-call context, not a turn of the session, and reaches neither
// the transcript nor compaction.
func withTrailing(messages []provider.Message, trailing string) []provider.Message {
	if trailing == "" {
		return messages
	}
	out := make([]provider.Message, len(messages))
	copy(out, messages)
	block := provider.Content{Type: provider.BlockText, Text: trailing, Ephemeral: true}
	if n := len(out); n > 0 && out[n-1].Role == provider.RoleUser {
		// Merged into an existing user message, the block needs a
		// separator of its own: wires that flatten a message's text
		// blocks into one string (OpenAI-compatible) would otherwise
		// run the trailing context straight into the prompt.
		block.Text = "\n\n" + trailing
		content := make([]provider.Content, 0, len(out[n-1].Content)+1)
		content = append(content, out[n-1].Content...)
		content = append(content, block)
		out[n-1].Content = content
		return out
	}
	return append(out, provider.Message{Role: provider.RoleUser, Content: []provider.Content{block}})
}

// runTurn executes one iteration of the turn loop: prepare, build
// the request, call the model, record the answer, run its tools,
// and fold the recovery text in. A done result carries the
// response the run returns.
func (l *Loop) runTurn(ctx context.Context, turn int, prepared *preparedPrompt) (turnResult, error) {
	model := prepared.model
	if err := l.beforeCall(ctx, turn, model, prepared.window); err != nil {
		return turnResult{}, err
	}
	req, finalTurn := l.buildRequest(ctx, turn, model, prepared)
	callSink := l.sink
	if finalTurn && callSink != nil {
		callSink = &finalTurnSink{EventSink: callSink}
	}
	resp, err := l.callWithSink(ctx, req, callSink)
	if err != nil && isContextOverflowError(err) {
		// The provider rejected the request for size anyway: compact
		// and retry (then shrink), instead of ending the run on an
		// overflow the loop can recover from. One attempt per turn
		// iteration; the ladder inside is bounded.
		resp, err = l.compactAndRetryOverflow(ctx, req, callSink, model, prepared.window, err)
	}
	if err != nil {
		return turnResult{}, err
	}
	if resp == nil {
		return turnResult{}, fmt.Errorf("the provider returned no response")
	}

	// The last turn of the budget is a wrap-up: a tool call the
	// model emitted anyway is dropped before the message and the
	// transcript see it, and no tool of that turn runs.
	removedToolCalls := false
	if finalTurn {
		filtered := make([]provider.Content, 0, len(resp.Content))
		for _, block := range resp.Content {
			if block.Type == provider.BlockToolUse {
				removedToolCalls = true
				continue
			}
			filtered = append(filtered, block)
		}
		resp.Content = filtered
	}

	l.usage.mu.Lock()
	l.addUsageLocked(resp.Usage)
	l.addModelUsageLocked(l.qualifiedModel(model), resp.Usage)
	// Every model response counts toward the rapid-refill guard. A
	// measured response re-anchors the growth estimate: what the loop
	// appends from here (the answer, the tool results) is growth the
	// measurement does not hold yet. An unmeasured response teaches the
	// loop that this provider reports no usage, so the estimate takes
	// over as the compaction signal from the next call on.
	l.usage.responsesSinceCompaction++
	if !resp.Usage.Unmeasured {
		l.usage.contextTokens = resp.Usage.TotalInputTokens()
		l.usage.anchor = len(l.messages)
	} else {
		l.usage.unmeasuredSeen = true
	}
	l.usage.mu.Unlock()
	if resp.Usage.Unmeasured {
		if !l.usageWarned {
			l.usageWarned = true
			l.notice("the provider did not report token usage; the context size is estimated locally and compaction still runs")
		}
	}

	result, calls, err := l.finishTurn(ctx, resp, model, finalTurn, removedToolCalls, prepared)
	if err != nil || result.done {
		return result, err
	}
	if len(calls) == 0 {
		return result, nil
	}

	results, err := l.runTools(ctx, calls)
	if len(results) > 0 {
		// A canceled run returns the results already recorded so every
		// tool_use of the assistant message stays paired with its
		// tool_result on the next request.
		l.messages = append(l.messages, results...)
	}
	if err != nil {
		return turnResult{}, err
	}

	// The stuck-loop recovery reaches the model as a user message on
	// the next call. The final turn returned above before any tool ran,
	// so this point is unreachable on the final turn.
	if recovery := l.stuck.takeRecovery(); recovery != "" {
		l.messages = append(l.messages, provider.Message{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: recovery}},
		})
		if !l.delegated {
			l.userTurns++
			if l.checkpointer != nil {
				l.checkpointer.BeginTurn(l.userTurns)
			}
		}
		if err := l.record(session.Event{
			Type:    session.EventUserMessage,
			Message: &session.MessageInfo{Blocks: []string{recovery}},
		}); err != nil {
			return turnResult{}, err
		}
	}
	return turnResult{}, nil
}

// applyPromptCommands runs the one-shot prompt commands before the
// model sees anything, in their precedence order: /factory, /btw,
// /compact and the custom commands. A non-nil response with handled
// true is the answer of a stage that never becomes a turn.
func (l *Loop) applyPromptCommands(ctx context.Context, prompt, origin string) (string, string, string, bool, *provider.Response, bool, error) {
	promptOrigin := origin
	if promptOrigin == "" {
		promptOrigin = "user"
	}
	if l.factories != nil && !l.delegated && factories.IsCommand(prompt) {
		result, err := l.factories.Command(prompt)
		if err != nil {
			return "", "", "", false, nil, false, err
		}
		if result.Prompt == "" {
			return "", "", "", false, commandResponse(result.Output), true, nil
		}
		prompt = result.Prompt
		promptOrigin = "factory"
	}

	// A message that starts with /btw is a side question: it is answered
	// from the context and never joins the conversation. The builtin
	// shadows a user skill named btw: the aside is a promise of the
	// harness, and a skill may not take it away.
	if question, ok := ParseSideQuestion(prompt); ok {
		answer, err := l.sideQuestion(ctx, question)
		if err != nil {
			return "", "", "", false, nil, false, err
		}
		return "", "", "", false, commandResponse(answer), true, nil
	}

	// /context answers with the size breakdown in a headless run. In
	// the interactive interface the same name is the context-window
	// picker and is handled there before a prompt reaches the loop.
	if args, ok := ParseContextCommand(prompt); ok {
		switch strings.TrimSpace(args) {
		case "", "breakdown":
			return "", "", "", false, commandResponse(l.ContextBreakdown()), true, nil
		default:
			return "", "", "", false, nil, false, fmt.Errorf("usage: /context [breakdown]")
		}
	}

	// An exact /compact command summarizes the conversation now and
	// never becomes a turn. It is a builtin and shadows a skill or a
	// custom command of the same name. Its arguments are the focus:
	// what the summary must preserve above all else. Run already holds
	// the running slot, so the fallback calls the unlocked helper and
	// does not acquire the slot again.
	if args, ok := ParseCompactCommand(prompt); ok {
		replaced, kept, err := l.compactManual(ctx, strings.TrimSpace(args))
		if err != nil {
			return "", "", "", false, nil, false, err
		}
		if replaced == 0 {
			return "", "", "", false, commandResponse("nothing to compact yet: the conversation is shorter than the kept tail"), true, nil
		}
		return "", "", "", false, commandResponse(fmt.Sprintf("context compacted: %d messages summarized, %d kept", replaced, kept)), true, nil
	}

	// A message that names a custom command expands before the model
	// sees it. The built-ins above keep their precedence (/factory,
	// /btw and /compact win over a command of the same name), and the
	// command comes before the skills: a command shadows a skill of the
	// same name.
	//
	// A command of a project is loaded only when the project is trusted:
	// its body runs shell blocks, so the composition root does not read
	// the directory otherwise and the registry holds no project command.
	var (
		commandPath  bool
		commandModel string
	)
	if l.commands != nil {
		if name, args, ok := skills.ParseCommand(prompt); ok {
			if cmd, found := l.commands.Get(name); found {
				// The plan mode is read-only, and a shell block is
				// execution: the command is refused before anything
				// runs.
				if l.mode() == permission.ModePlan && HasShellBlocks(cmd.Body) {
					return "", "", "", false, nil, false, fmt.Errorf("command /%s runs shell blocks, which plan mode forbids", cmd.Name)
				}

				expanded, err := l.expandCommand(ctx, cmd, args)
				if err != nil {
					return "", "", "", false, nil, false, err
				}

				if err := l.record(session.Event{
					Type:    session.EventCommandInvocation,
					Command: &session.CommandInfo{Name: cmd.Name},
				}); err != nil {
					return "", "", "", false, nil, false, err
				}

				// A command that names an agent delegates the expanded
				// body to that agent and answers with its result.
				if cmd.Agent != "" {
					resp, err := l.runCommandAgent(ctx, cmd, expanded)
					return "", "", "", false, resp, true, err
				}

				// The expanded text is the prompt of the turn: the
				// model sees the expansion and its shell output, and
				// the transcript records the expanded text for the same
				// reason, not the command line the user typed.
				prompt = expanded
				promptOrigin = "command"
				commandModel = cmd.Model
				commandPath = true
			}
		}
	}

	return prompt, promptOrigin, commandModel, commandPath, nil, false, nil
}

// runPromptHooks runs the UserPromptSubmit hooks before the model
// sees the prompt: a refusal stops the run, and the output of a
// hook that passed becomes system blocks of the turn. A child never
// reaches this point.
func (l *Loop) runPromptHooks(ctx context.Context, prompt string) ([]provider.SystemBlock, error) {
	// The prompt is about to reach the model. The UserPromptSubmit hooks
	// run here, before the model sees anything: a refusal stops the run,
	// and the output of a hook that passed is appended to the system
	// blocks of this turn. A child and a command that only answered never
	// reach this point.
	var hookBlocks []provider.SystemBlock
	if !l.delegated {
		outcomes := l.fireRequest(ctx, hooks.Request{
			Event:  hooks.EventUserPromptSubmit,
			Prompt: prompt,
		})
		if refusal, canceled := blockRefusalOrCancel(ctx, outcomes); canceled != nil {
			// A hook that was killed because the run was canceled did not
			// refuse the prompt: the cancellation is the failure, and the
			// canceled path of the interface already reports it.
			return nil, canceled
		} else if refusal != nil {
			return nil, fmt.Errorf("the UserPromptSubmit hook of %s refused the prompt: %s",
				refusal.Hook.Describe(), reason(*refusal))
		}
		if plugin := pluginOutcome(outcomes); plugin != nil {
			l.notice(fmt.Sprintf(
				"the UserPromptSubmit hook of the plugin %q refused the prompt, but a plugin may not refuse a prompt: %s",
				plugin.Hook.Plugin, reason(*plugin)))
		}
		for _, outcome := range outcomes {
			if outcome.Refused() {
				continue
			}
			if text := hookContextText(hooks.EventUserPromptSubmit, outcome.Hook, outcome.Output); text != "" {
				hookBlocks = append(hookBlocks, provider.SystemBlock{Text: text})
			}
		}
	}

	return hookBlocks, nil
}

// finishTurn records the answer of one call and decides how the
// turn ends: the wrap-up report of the final turn, a pause from
// the provider, the verification and factory gates holding the
// answer back, or the calls that run next. The returned calls are
// nil unless tools are to run.
func (l *Loop) finishTurn(ctx context.Context, resp *provider.Response, model string, finalTurn, removedToolCalls bool, prepared *preparedPrompt) (turnResult, []provider.Content, error) {
	content := normalizeContent(resp.Content)

	// The wrap-up turn ends the run: a non-whitespace text block is
	// the final status report and completes the turn normally (the
	// Stop hooks run), while a response without usable text gave up
	// and leaves the conversation untouched (no assistant message is
	// stored or recorded for it). A pause or a factory reminder may
	// not extend the run past the cap.
	if finalTurn && !hasUsableText(content) {
		return turnResult{}, nil, fmt.Errorf("agent: gave up after %d turns without a final answer", l.maxTurns)
	}

	calls := resp.ToolCalls()
	// A response with neither usable text nor a tool call is empty:
	// whitespace-only text, an empty text block, reasoning alone and the
	// blocks of a provider-run search do not answer the user. On a
	// non-final turn the model gets one retry with a synthetic user
	// message; the empty assistant response is not appended or recorded.
	// A pause_turn is the provider asking to continue, not an empty
	// answer, and is handled below.
	if !hasUsableText(content) && len(calls) == 0 && resp.StopReason != stopReasonPauseTurn {
		if prepared.emptyRetries > 0 {
			return turnResult{}, nil, fmt.Errorf("the provider returned an empty response")
		}
		prepared.emptyRetries++
		l.notice("the model returned an empty response; retrying once")
		nudge := "Your previous response was empty. Please answer now."
		if l.tools != nil && len(l.tools.List()) > 0 {
			nudge += " Tools are available to you if the task requires them."
		}
		l.messages = append(l.messages, provider.Message{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: nudge}},
		})
		if !l.delegated {
			l.userTurns++
			if l.checkpointer != nil {
				l.checkpointer.BeginTurn(l.userTurns)
			}
		}
		if err := l.record(session.Event{
			Type:    session.EventUserMessage,
			Message: &session.MessageInfo{Blocks: []string{nudge}},
		}); err != nil {
			return turnResult{}, nil, err
		}
		return turnResult{}, nil, nil
	}

	if len(content) > 0 {
		l.messages = append(l.messages, provider.Message{
			Role:    provider.RoleAssistant,
			Content: content,
		})
	}

	if err := l.record(session.Event{
		Type: session.EventAssistantMessage,
		Message: &session.MessageInfo{
			Blocks:           textBlocks(content),
			ReasoningContent: reasoningText(content),
			Usage: &session.Usage{
				Input:         resp.Usage.TotalInputTokens(),
				Output:        resp.Usage.OutputTokens,
				CacheRead:     resp.Usage.CacheReadTokens,
				CacheCreation: resp.Usage.CacheCreationTokens,
				Model:         l.qualifiedModel(model),
			},
		},
	}); err != nil {
		return turnResult{}, nil, err
	}

	if finalTurn {
		if removedToolCalls && resp.StopReason == "tool_use" {
			resp.StopReason = "end_turn"
		}
		// The stop check of an engaged factory still runs so the
		// run closes and is reported; its reminder is discarded
		// because the cap does not allow another call.
		if l.factories != nil && !l.delegated {
			l.factories.TurnEnd()
		}
		l.notice(fmt.Sprintf("turn limit reached (%d turns): returning the final status report", l.maxTurns))
		prepared.completed = true
		l.fire(ctx, hooks.EventStop, provider.Content{}, "")
		return turnResult{resp: resp, done: true}, nil, nil
	}

	if len(calls) == 0 {
		if resp.StopReason == stopReasonPauseTurn {
			// The provider paused its own loop: it used up
			// its search budget and the request is sent
			// again with the content of this one. The turn
			// is not over, so the loop goes on.
			return turnResult{}, nil, nil
		}

		// The verification gate runs first: a non-delegated loop
		// that changed source files and has not seen a successful
		// check after the last edit asks the model to verify before
		// the answer is accepted.
		reminder, gatePending := l.verificationGate(ctx)

		// The stop check runs before the turn is closed. A factory
		// whose closing steps are open sends one reminder, and the
		// turn goes on with it: the model has not finished the job
		// it was given. When the gate holds the answer back as well,
		// both texts travel in one user message and one continue: a
		// factory reminder is not burned unseen.
		if l.factories != nil && !l.delegated {
			if factoryReminder, pending := l.factories.TurnEnd(); pending {
				if gatePending {
					reminder = reminder + "\n\n" + factoryReminder
				} else {
					reminder = factoryReminder
					gatePending = true
				}
			}
		}

		if gatePending {
			l.messages = append(l.messages, provider.Message{
				Role:    provider.RoleUser,
				Content: []provider.Content{{Type: provider.BlockText, Text: reminder}},
			})
			// The reminder is recorded as a user_message event, so
			// it is a user prompt of the transcript too: the turn
			// count and the checkpoint turn move with it, keeping
			// the numbers of the loop and of the transcript equal.
			l.userTurns++
			if l.checkpointer != nil {
				l.checkpointer.BeginTurn(l.userTurns)
			}
			if err := l.record(session.Event{
				Type:    session.EventUserMessage,
				Message: &session.MessageInfo{Blocks: []string{reminder}},
			}); err != nil {
				return turnResult{}, nil, err
			}
			return turnResult{}, nil, nil
		}

		// The agent has answered and waits. The Stop hooks run
		// now: they may not block anything, but the user has to
		// know that they ran.
		prepared.completed = true
		l.fire(ctx, hooks.EventStop, provider.Content{}, "")
		return turnResult{resp: resp, done: true}, nil, nil
	}

	return turnResult{}, calls, nil
}
