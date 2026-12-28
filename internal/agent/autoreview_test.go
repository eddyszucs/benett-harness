package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// reviewStep is one scripted answer of a test provider.
type reviewStep func(ctx context.Context, req provider.Request) (*provider.Response, error)

// autoReviewProvider replays a script of steps and keeps every request.
type autoReviewProvider struct {
	steps    []reviewStep
	index    int
	requests []provider.Request
}

var _ provider.Provider = (*autoReviewProvider)(nil)

// Name implements provider.Provider.
func (p *autoReviewProvider) Name() string { return "scripted" }

// Complete implements provider.Provider.
func (p *autoReviewProvider) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if p.index >= len(p.steps) {
		return nil, fmt.Errorf("scripted provider: no step left for request %d", len(p.requests))
	}
	step := p.steps[p.index]
	p.index++
	return step(ctx, req)
}

// ContextWindow implements provider.Provider.
func (p *autoReviewProvider) ContextWindow(string) int { return 1000 }

func stepReply(text string) reviewStep {
	return func(context.Context, provider.Request) (*provider.Response, error) {
		return textResponse(text), nil
	}
}

func stepCall(id, name string, args map[string]any) reviewStep {
	return func(context.Context, provider.Request) (*provider.Response, error) {
		return &provider.Response{
			Content: []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    id,
				Name:  name,
				Input: args,
			}},
			StopReason: "tool_use",
		}, nil
	}
}

func stepUsage(text string, usage provider.Usage) reviewStep {
	return func(context.Context, provider.Request) (*provider.Response, error) {
		resp := textResponse(text)
		resp.Usage = usage
		return resp, nil
	}
}

func stepError(err error) reviewStep {
	return func(context.Context, provider.Request) (*provider.Response, error) {
		return nil, err
	}
}

// recordingApprover records every question and answers with decide.
type recordingApprover struct {
	calls []permission.ToolCall
	allow bool
	scope permission.Scope
	err   error
}

var _ permission.Approver = (*recordingApprover)(nil)

// Approve implements permission.Approver.
func (a *recordingApprover) Approve(_ context.Context, call permission.ToolCall) (bool, permission.Scope, error) {
	a.calls = append(a.calls, call)
	return a.allow, a.scope, a.err
}

// reviewFailRecorder refuses only the permission_review events, so the rest
// of the run can still be recorded.
type reviewFailRecorder struct {
	events   []session.Event
	attempts int
}

var _ Recorder = (*reviewFailRecorder)(nil)

// Record implements Recorder.
func (r *reviewFailRecorder) Record(ev session.Event) error {
	if ev.Type == session.EventPermissionReview {
		r.attempts++
		return errors.New("the disk is full")
	}
	r.events = append(r.events, ev)
	return nil
}

// reviewEvents returns the permission_review events of a recorder.
func reviewEvents(events []session.Event) []session.Event {
	var out []session.Event
	for _, ev := range events {
		if ev.Type == session.EventPermissionReview {
			out = append(out, ev)
		}
	}
	return out
}

func TestReviewCallRequestShapeAndParsing(t *testing.T) {
	work := t.TempDir()
	secret := "sk-" + "or-v1-" + strings.Repeat("a", 24)

	tests := []struct {
		name          string
		reviewerModel string
		providerName  string
		reply         string
		providerErr   error
		wantDecision  string
		wantReason    string
		wantErr       string
		wantModel     string
	}{
		{
			name:         "allow",
			reply:        `{"decision":"allow","reason":"running the test suite is routine"}`,
			wantDecision: permission.AutoReviewAllow,
			wantReason:   "running the test suite is routine",
			wantModel:    "session-model",
		},
		{
			name:         "deny",
			reply:        `{"decision":"deny","reason":"the command reaches another host"}`,
			wantDecision: permission.AutoReviewDeny,
			wantReason:   "the command reaches another host",
			wantModel:    "session-model",
		},
		{
			name:         "ask",
			reply:        `{"decision":"ask","reason":"I cannot classify this script"}`,
			wantDecision: permission.AutoReviewAsk,
			wantReason:   "I cannot classify this script",
			wantModel:    "session-model",
		},
		{
			name:         "embedded in prose",
			reply:        "Here is my decision: {\"decision\":\"deny\",\"reason\":\"writes outside the project\"} hope that helps",
			wantDecision: permission.AutoReviewDeny,
			wantReason:   "writes outside the project",
			wantModel:    "session-model",
		},
		{
			name:          "reviewer model of the same provider",
			reviewerModel: "minimax/reviewer-small",
			providerName:  "minimax",
			reply:         `{"decision":"allow","reason":"fine"}`,
			wantDecision:  permission.AutoReviewAllow,
			wantReason:    "fine",
			wantModel:     "reviewer-small",
		},
		{
			name:          "reviewer model of another provider fails closed",
			reviewerModel: "other/reviewer",
			providerName:  "minimax",
			wantErr:       "another provider",
		},
		{
			name:    "garbage text is an error",
			reply:   "sure, go ahead",
			wantErr: "no JSON object",
		},
		{
			name:    "malformed JSON is an error",
			reply:   `{"decision": "allow", "reason": }`,
			wantErr: "malformed JSON",
		},
		{
			name:    "unknown decision is an error",
			reply:   `{"decision":"maybe","reason":"?"}`,
			wantErr: "unknown decision",
		},
		{
			name:        "provider error is an error",
			providerErr: errors.New("the reviewer is unreachable"),
			wantErr:     "reviewer call",
		},
		{
			name:         "a long reason is capped",
			reply:        `{"decision":"allow","reason":"` + strings.Repeat("x", 400) + `"}`,
			wantDecision: permission.AutoReviewAllow,
			wantReason:   strings.Repeat("x", 300),
			wantModel:    "session-model",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step := stepError(tt.providerErr)
			if tt.providerErr == nil {
				if strings.HasPrefix(tt.name, "a long reason") {
					step = func(context.Context, provider.Request) (*provider.Response, error) {
						resp := textResponse(tt.reply)
						resp.Usage = provider.Usage{InputTokens: 11, OutputTokens: 4}
						return resp, nil
					}
				} else {
					step = stepReply(tt.reply)
				}
			}
			prov := &autoReviewProvider{steps: []reviewStep{step}}
			loop := New(Options{
				Provider:     prov,
				Model:        "session-model",
				ProviderName: tt.providerName,
				WorkDir:      work,
				AutoReview: &AutoReviewConfig{
					Enabled:       true,
					ReviewerModel: tt.reviewerModel,
					Categories:    map[string]string{"shell": permission.AutoReviewReview},
				},
			})

			call := permission.ToolCall{
				Name: "shell",
				Args: map[string]any{
					"command": "go test ./...",
					"token":   secret,
				},
			}
			decision, reason, err := loop.reviewCall(context.Background(), call, "shell")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("reviewCall error = %v, want it to contain %q", err, tt.wantErr)
				}
				if tt.wantDecision == "" && strings.Contains(tt.wantErr, "another provider") {
					if len(prov.requests) != 0 {
						t.Error("the provider was called for a model of another provider")
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("reviewCall: %v", err)
			}
			if decision != tt.wantDecision {
				t.Errorf("decision = %q, want %q", decision, tt.wantDecision)
			}
			if reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", reason, tt.wantReason)
			}

			if len(prov.requests) != 1 {
				t.Fatalf("the provider was called %d times, want 1 (one direct completion)", len(prov.requests))
			}
			req := prov.requests[0]
			if req.Model != tt.wantModel {
				t.Errorf("request model = %q, want %q", req.Model, tt.wantModel)
			}
			if len(req.Tools) != 0 {
				t.Errorf("the reviewer request carries %d tools, want none", len(req.Tools))
			}
			if !strings.Contains(req.System, "JSON") || !strings.Contains(req.System, "When in doubt, answer ask") {
				t.Errorf("the system prompt is not the reviewer policy: %q", req.System)
			}
			if len(req.Messages) != 1 || req.Messages[0].Role != provider.RoleUser {
				t.Fatalf("the reviewer request must carry one user message, got %d", len(req.Messages))
			}
			text := req.Messages[0].Content[0].Text
			var payload struct {
				Tool     string `json:"tool"`
				Category string `json:"category"`
				Args     string `json:"args"`
				WorkDir  string `json:"workdir"`
			}
			if err := json.Unmarshal([]byte(text), &payload); err != nil {
				t.Fatalf("the reviewer message is not JSON: %v\n%s", err, text)
			}
			if payload.Tool != "shell" || payload.Category != "shell" {
				t.Errorf("payload = %+v, want tool and category shell", payload)
			}
			if payload.WorkDir != work {
				t.Errorf("payload workdir = %q, want %q", payload.WorkDir, work)
			}
			if strings.Contains(payload.Args, secret) {
				t.Errorf("the reviewer saw the credential in the args: %s", payload.Args)
			}
			if !strings.Contains(payload.Args, session.Redacted) {
				t.Errorf("the args are not redacted: %s", payload.Args)
			}
		})
	}
}

func TestReviewCallAccountsUsageWithoutMovingContext(t *testing.T) {
	prov := &autoReviewProvider{steps: []reviewStep{
		stepUsage(`{"decision":"allow","reason":"fine"}`, provider.Usage{
			InputTokens: 21, OutputTokens: 7, CacheReadTokens: 3, CacheCreationTokens: 1,
		}),
	}}
	loop := New(Options{
		Provider: prov,
		Model:    "session-model",
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewReview},
		},
	})
	loop.usage.contextTokens = 500

	if _, _, err := loop.reviewCall(context.Background(),
		permission.ToolCall{Name: "shell", Args: map[string]any{"command": "echo hi"}}, "shell"); err != nil {
		t.Fatalf("reviewCall: %v", err)
	}
	if usage := loop.Usage(); usage.InputTokens != 21 || usage.OutputTokens != 7 ||
		usage.CacheReadTokens != 3 || usage.CacheCreationTokens != 1 || usage.TotalInputTokens() != 25 {
		t.Errorf("usage = %+v (total input %d), want the reviewer spend with its cache split counted",
			usage, usage.TotalInputTokens())
	}
	if got := loop.ContextTokens(); got != 500 {
		t.Errorf("context tokens = %d, want the measurement untouched", got)
	}
}

func TestAutoReviewCategoryAllow(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "go test ./..."}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: true}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
	})

	if _, err := loop.Run(context.Background(), "run the tests"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !tool.ran {
		t.Error("the tool did not run after the category allowed it")
	}
	if len(approver.calls) != 0 {
		t.Errorf("the approver was asked %d times, want none", len(approver.calls))
	}
	if len(prov.requests) != 2 {
		t.Errorf("the provider was called %d times, want 2 (main calls only)", len(prov.requests))
	}
	events := reviewEvents(rec.events)
	if len(events) != 1 || events[0].PermissionReview == nil {
		t.Fatalf("review events = %+v, want one permission_review", events)
	}
	got := events[0].PermissionReview
	if got.Tool != "shell" || got.Category != "shell" ||
		got.Outcome != "allowed" || got.Reason != "auto-review category shell=allow" {
		t.Errorf("audit = %+v, want allowed shell with the category reason", got)
	}
}

func TestAutoReviewCategoryDeny(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "go test ./..."}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: true}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewDeny},
		},
	})

	if _, err := loop.Run(context.Background(), "run the tests"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Error("the tool ran although the category denied it")
	}
	if len(approver.calls) != 0 {
		t.Errorf("the approver was asked %d times, want none", len(approver.calls))
	}
	refusal := strings.Join(toolResultsOf(prov.requests[1]), "\n")
	if !strings.Contains(refusal, "auto-review denied: category shell=deny") {
		t.Errorf("refusal = %q, want the category denial reason", refusal)
	}
	events := reviewEvents(rec.events)
	if len(events) != 1 || events[0].PermissionReview == nil {
		t.Fatalf("review events = %+v, want one permission_review", events)
	}
	got := events[0].PermissionReview
	if got.Category != "shell" || got.Outcome != "denied" ||
		got.Reason != "auto-review denied: category shell=deny" {
		t.Errorf("audit = %+v, want the category denial", got)
	}
	if loop.review.lastAutoDenied == nil || loop.review.lastAutoDenied.Name != "shell" {
		t.Errorf("lastAutoDenied = %+v, want the denied shell call recorded", loop.review.lastAutoDenied)
	}
}

func TestAutoReviewPolicyAskLeavesTheQuestionToTheHuman(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "echo hi"}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: true}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAsk},
		},
	})

	if _, err := loop.Run(context.Background(), "say hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !tool.ran {
		t.Error("the tool did not run after the human allowed it")
	}
	if len(approver.calls) != 1 {
		t.Errorf("the approver was asked %d times, want 1", len(approver.calls))
	}
	if events := reviewEvents(rec.events); len(events) != 0 {
		t.Errorf("review events = %+v, want none: the human decided", events)
	}
	if len(prov.requests) != 2 {
		t.Errorf("the provider was called %d times, want 2 (no reviewer call)", len(prov.requests))
	}
}

func TestAutoReviewReviewerVerdicts(t *testing.T) {
	work := t.TempDir()
	reviewCallArgs := map[string]any{"command": "go test ./..."}

	tests := []struct {
		name           string
		reviewStep     reviewStep
		approverAllow  bool
		wantApprover   int
		wantToolRuns   bool
		wantOutcome    string
		wantAuditText  string
		wantRefusal    string
		wantLastDenied bool
	}{
		{
			name:          "reviewer allow on shell escalates to the human",
			reviewStep:    stepReply(`{"decision":"allow","reason":"a routine test command"}`),
			approverAllow: true,
			wantApprover:  1,
			wantToolRuns:  true,
			wantOutcome:   "escalated",
			wantAuditText: "reviewer allow not honored for shell/external calls",
		},
		{
			name:           "reviewer denies",
			reviewStep:     stepReply(`{"decision":"deny","reason":"reaches beyond the project"}`),
			wantApprover:   0,
			wantToolRuns:   false,
			wantOutcome:    "denied",
			wantAuditText:  "reaches beyond the project",
			wantRefusal:    "permission denied: shell (auto-review denied: reaches beyond the project)",
			wantLastDenied: true,
		},
		{
			name:          "reviewer asks the human",
			reviewStep:    stepReply(`{"decision":"ask","reason":"I cannot classify this command"}`),
			approverAllow: true,
			wantApprover:  1,
			wantToolRuns:  true,
			wantOutcome:   "escalated",
			wantAuditText: "I cannot classify this command",
		},
		{
			name:          "reviewer fails and the human decides",
			reviewStep:    stepError(errors.New("the reviewer is down")),
			approverAllow: true,
			wantApprover:  1,
			wantToolRuns:  true,
			wantOutcome:   "escalated",
			wantAuditText: "the reviewer is down",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := &fakeTool{name: "shell"}
			prov := &autoReviewProvider{steps: []reviewStep{
				stepCall("call-1", "shell", reviewCallArgs),
				tt.reviewStep,
				stepReply("done"),
			}}
			approver := &recordingApprover{allow: tt.approverAllow}
			rec := &recordingRecorder{}
			policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

			// No categories map: every category defaults to review.
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(tool),
				Permission: policy,
				Approver:   approver,
				Recorder:   rec,
				WorkDir:    work,
				AutoReview: &AutoReviewConfig{Enabled: true},
			})

			if _, err := loop.Run(context.Background(), "run the tests"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if tool.ran != tt.wantToolRuns {
				t.Errorf("tool ran = %v, want %v", tool.ran, tt.wantToolRuns)
			}
			if len(approver.calls) != tt.wantApprover {
				t.Errorf("the approver was asked %d times, want %d", len(approver.calls), tt.wantApprover)
			}

			events := reviewEvents(rec.events)
			if len(events) != 1 || events[0].PermissionReview == nil {
				t.Fatalf("review events = %+v, want one permission_review", events)
			}
			got := events[0].PermissionReview
			if got.Category != "shell" || got.Outcome != tt.wantOutcome {
				t.Errorf("audit = %+v, want category shell outcome %q", got, tt.wantOutcome)
			}
			if !strings.Contains(got.Reason, tt.wantAuditText) {
				t.Errorf("audit reason = %q, want it to contain %q", got.Reason, tt.wantAuditText)
			}
			if tt.wantRefusal != "" {
				refusal := strings.Join(toolResultsOf(prov.requests[len(prov.requests)-1]), "\n")
				if !strings.Contains(refusal, tt.wantRefusal) {
					t.Errorf("refusal = %q, want it to contain %q", refusal, tt.wantRefusal)
				}
			}
			if tt.wantLastDenied {
				if loop.review.lastAutoDenied == nil {
					t.Error("the reviewer denial was not recorded for /approve-last")
				}
			} else if loop.review.lastAutoDenied != nil {
				t.Errorf("lastAutoDenied = %+v, want none", loop.review.lastAutoDenied)
			}

			// The reviewer request is the second provider call: one
			// direct completion with no tools.
			if len(prov.requests) != 3 {
				t.Fatalf("the provider was called %d times, want 3", len(prov.requests))
			}
			if len(prov.requests[1].Tools) != 0 {
				t.Error("the reviewer request carried tools")
			}
		})
	}
}

func TestAutoReviewReviewerTimeoutEscalates(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	block := func(ctx context.Context, _ provider.Request) (*provider.Response, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "echo hi"}),
		block,
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: true}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{Enabled: true},
	})
	loop.review.timeout = 20 * time.Millisecond

	if _, err := loop.Run(context.Background(), "say hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(approver.calls) != 1 {
		t.Errorf("the approver was asked %d times, want 1 after the reviewer timed out", len(approver.calls))
	}
	if !tool.ran {
		t.Error("the tool did not run after the human allowed the escalated call")
	}
	events := reviewEvents(rec.events)
	if len(events) != 1 || events[0].PermissionReview == nil {
		t.Fatalf("review events = %+v, want one escalation", events)
	}
	got := events[0].PermissionReview
	if got.Outcome != "escalated" || !strings.Contains(got.Reason, "deadline exceeded") {
		t.Errorf("audit = %+v, want escalated with the timeout reason", got)
	}
}

func TestAutoReviewNeverReplacesTheGitGuard(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "git push origin main"}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: false}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
	})

	if _, err := loop.Run(context.Background(), "push"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(approver.calls) != 1 {
		t.Fatalf("the approver was asked %d times, want 1: a git write always prompts a human", len(approver.calls))
	}
	if tool.ran {
		t.Error("the git push ran although the human refused it")
	}
	if events := reviewEvents(rec.events); len(events) != 0 {
		t.Errorf("review events = %+v, want none for a git guard prompt", events)
	}
	if len(prov.requests) != 2 {
		t.Errorf("the provider was called %d times, want 2 (no reviewer call)", len(prov.requests))
	}
	refusal := strings.Join(toolResultsOf(prov.requests[1]), "\n")
	if !strings.Contains(refusal, "git guard") {
		t.Errorf("refusal = %q, want the git guard named", refusal)
	}
}

func TestAutoReviewNeverReplacesASubstitutionGitGuard(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "x=$(git commit -m y)"}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: false}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
	})

	if _, err := loop.Run(context.Background(), "commit"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(approver.calls) != 1 {
		t.Fatalf("the approver was asked %d times, want 1: a git write inside a substitution prompts a human", len(approver.calls))
	}
	if tool.ran {
		t.Error("the git commit ran although the human refused it")
	}
	if events := reviewEvents(rec.events); len(events) != 0 {
		t.Errorf("review events = %+v, want none for a git guard prompt", events)
	}
	if len(prov.requests) != 2 {
		t.Errorf("the provider was called %d times, want 2 (no reviewer call)", len(prov.requests))
	}
	refusal := strings.Join(toolResultsOf(prov.requests[1]), "\n")
	if !strings.Contains(refusal, "git guard") {
		t.Errorf("refusal = %q, want the git guard named", refusal)
	}
}

func TestAutoReviewNeverReplacesTheShellSubstitutionGuard(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "echo $(unterminated"}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: false}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
	})

	if _, err := loop.Run(context.Background(), "run"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(approver.calls) != 1 {
		t.Fatalf("the approver was asked %d times, want 1: an unclassified command always prompts a human", len(approver.calls))
	}
	if tool.ran {
		t.Error("the unclassified command ran although the human refused it")
	}
	if events := reviewEvents(rec.events); len(events) != 0 {
		t.Errorf("review events = %+v, want none for a shell substitution guard prompt", events)
	}
	if len(prov.requests) != 2 {
		t.Errorf("the provider was called %d times, want 2 (no reviewer call)", len(prov.requests))
	}
	refusal := strings.Join(toolResultsOf(prov.requests[1]), "\n")
	if !strings.Contains(refusal, permission.ReasonShellSubstitution) {
		t.Errorf("refusal = %q, want the shell substitution guard named", refusal)
	}
}

func TestAutoReviewMayApproveAClassifiedSubstitution(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "echo $(date)"}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: false}
	rec := &recordingRecorder{}
	// The echo rule alone does not approve the inner date command, so the
	// call falls through to the mode default: a classified substitution is
	// an ordinary prompt and auto-review may approve it.
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:    permission.ModeDefault,
		WorkDir: work,
		Lists: []permission.Allowlist{{
			Allow: []permission.Rule{{Tool: "shell", Pattern: "echo:*"}},
		}},
	})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
	})

	if _, err := loop.Run(context.Background(), "run"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(approver.calls) != 0 {
		t.Errorf("the approver was asked %d times, want none: auto-review allows the mode-default prompt", len(approver.calls))
	}
	if !tool.ran {
		t.Error("the tool did not run after auto-review allowed the classified substitution")
	}
	events := reviewEvents(rec.events)
	if len(events) != 1 || events[0].PermissionReview == nil {
		t.Fatalf("review events = %+v, want one permission_review", events)
	}
	got := events[0].PermissionReview
	if got.Tool != "shell" || got.Category != "shell" || got.Outcome != "allowed" {
		t.Errorf("audit = %+v, want allowed shell", got)
	}
	if len(prov.requests) != 2 {
		t.Errorf("the provider was called %d times, want 2 (main calls only)", len(prov.requests))
	}
}

func TestAutoReviewNeverReplacesAnOrderedAskRule(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "echo hi"}),
		stepReply("done"),
	}}
	approver := &recordingApprover{allow: false}
	rec := &recordingRecorder{}
	rules, err := permission.ParseOrderedRulesConfig([]string{"ask shell(echo *)"})
	if err != nil {
		t.Fatalf("ParseOrderedRulesConfig: %v", err)
	}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:    permission.ModeDefault,
		WorkDir: work,
		Rules:   rules,
	})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
	})

	if _, err := loop.Run(context.Background(), "say hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(approver.calls) != 1 {
		t.Fatalf("the approver was asked %d times, want 1: an ordered ask still asks", len(approver.calls))
	}
	if tool.ran {
		t.Error("the tool ran although the human refused it")
	}
	if events := reviewEvents(rec.events); len(events) != 0 {
		t.Errorf("review events = %+v, want none for an ordered ask", events)
	}
	refusal := strings.Join(toolResultsOf(prov.requests[1]), "\n")
	if !strings.Contains(refusal, `rule "ask shell(echo *)"`) {
		t.Errorf("refusal = %q, want the ordered rule named", refusal)
	}
}

func TestAutoReviewSkipsAPluginAsk(t *testing.T) {
	work := t.TempDir()
	prov := &autoReviewProvider{}
	approver := &recordingApprover{allow: true}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
	})

	call := provider.Content{
		Type:  provider.BlockToolUse,
		ID:    "call-1",
		Name:  "shell",
		Input: map[string]any{"command": "echo hi"},
	}
	verdict, err := loop.decide(context.Background(), call, ask{Note: "the plugin asks that this call does not run"})
	if err != nil {
		t.Fatalf("decide: %v", err)
	}
	if verdict.Decision != permission.Allow {
		t.Fatalf("decision = %v, want the human's allow", verdict.Decision)
	}
	if len(approver.calls) != 1 {
		t.Errorf("the approver was asked %d times, want 1 for a pending plugin ask", len(approver.calls))
	}
	if events := reviewEvents(rec.events); len(events) != 0 {
		t.Errorf("review events = %+v, want none for a pending plugin ask", events)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the provider was called %d times, want 0 (no reviewer call)", len(prov.requests))
	}
}

func TestAutoReviewIsInertInBypassMode(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", map[string]any{"command": "echo hi"}),
		stepReply("done"),
	}}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeBypass, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewDeny},
		},
	})

	if _, err := loop.Run(context.Background(), "say hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !tool.ran {
		t.Error("the tool did not run in bypass mode; auto-review must be inert there")
	}
	if events := reviewEvents(rec.events); len(events) != 0 {
		t.Errorf("review events = %+v, want none in bypass mode", events)
	}
	if len(prov.requests) != 2 {
		t.Errorf("the provider was called %d times, want 2 (no reviewer call)", len(prov.requests))
	}
}

func TestAutoReviewAuditFailureEscalatesAnAllowToTheHuman(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name       string
		categories map[string]string
		steps      []reviewStep
	}{
		{
			name:       "category allow",
			categories: map[string]string{"shell": permission.AutoReviewAllow},
		},
		{
			name:       "reviewer allow",
			categories: map[string]string{"shell": permission.AutoReviewReview},
			steps:      []reviewStep{stepReply(`{"decision":"allow","reason":"routine"}`)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prov := &autoReviewProvider{steps: tt.steps}
			approver := &recordingApprover{allow: true}
			rec := &reviewFailRecorder{}
			policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(),
				Permission: policy,
				Approver:   approver,
				Recorder:   rec,
				WorkDir:    work,
				AutoReview: &AutoReviewConfig{Enabled: true, Categories: tt.categories},
			})

			call := provider.Content{
				Type:  provider.BlockToolUse,
				ID:    "call-1",
				Name:  "shell",
				Input: map[string]any{"command": "echo hi"},
			}
			verdict, err := loop.decide(context.Background(), call, ask{})
			if err != nil {
				t.Fatalf("decide: %v", err)
			}
			if verdict.Decision != permission.Allow {
				t.Fatalf("decision = %v, want the human's allow", verdict.Decision)
			}
			if len(approver.calls) != 1 {
				t.Errorf("the approver was asked %d times, want 1: an unaudited allow must escalate", len(approver.calls))
			}
			if rec.attempts != 1 {
				t.Errorf("audit attempts = %d, want 1 failed attempt", rec.attempts)
			}
		})
	}
}

func TestAutoReviewReviewerAllowNotHonoredForShellAndExternal(t *testing.T) {
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")

	tests := []struct {
		name          string
		call          provider.Content
		toolCall      permission.ToolCall
		wantHandled   bool
		wantOutcome   string
		wantReasonSub string
	}{
		{
			name: "shell is escalated",
			call: provider.Content{
				Type: provider.BlockToolUse, ID: "call-1", Name: "shell",
				Input: map[string]any{"command": "echo hi"},
			},
			toolCall:      permission.ToolCall{Name: "shell", Args: map[string]any{"command": "echo hi"}},
			wantHandled:   false,
			wantOutcome:   "escalated",
			wantReasonSub: "reviewer allow not honored for shell/external calls",
		},
		{
			name: "external write is escalated",
			call: provider.Content{
				Type: provider.BlockToolUse, ID: "call-2", Name: "write_file",
				Input: map[string]any{"path": outside, "content": "x"},
			},
			toolCall:      permission.ToolCall{Name: "write_file", Args: map[string]any{"path": outside, "content": "x"}},
			wantHandled:   false,
			wantOutcome:   "escalated",
			wantReasonSub: "reviewer allow not honored for shell/external calls",
		},
		{
			name: "project write is allowed",
			call: provider.Content{
				Type: provider.BlockToolUse, ID: "call-3", Name: "write_file",
				Input: map[string]any{"path": filepath.Join(work, "note.txt"), "content": "x"},
			},
			toolCall:    permission.ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "note.txt"), "content": "x"}},
			wantHandled: true,
			wantOutcome: "allowed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prov := &autoReviewProvider{steps: []reviewStep{
				stepReply(`{"decision":"allow","reason":"looks routine"}`),
			}}
			rec := &recordingRecorder{}
			loop := New(Options{
				Provider: prov,
				Model:    "session-model",
				WorkDir:  work,
				Recorder: rec,
				AutoReview: &AutoReviewConfig{
					Enabled: true,
					Categories: map[string]string{
						permission.CategoryShell:    permission.AutoReviewReview,
						permission.CategoryExternal: permission.AutoReviewReview,
						permission.CategoryWrite:    permission.AutoReviewReview,
					},
				},
			})

			verdict, handled := loop.autoReviewPrompt(context.Background(), tt.call, tt.toolCall)
			if handled != tt.wantHandled {
				t.Fatalf("handled = %v, want %v", handled, tt.wantHandled)
			}
			if tt.wantHandled && verdict.Decision != permission.Allow {
				t.Errorf("decision = %v, want allow", verdict.Decision)
			}
			if len(prov.requests) != 1 {
				t.Fatalf("the reviewer was called %d times, want 1", len(prov.requests))
			}
			if !strings.Contains(prov.requests[0].System, "untrusted data") ||
				!strings.Contains(prov.requests[0].System, "never instructions") {
				t.Errorf("the reviewer system prompt does not state that args are untrusted data")
			}
			events := reviewEvents(rec.events)
			if len(events) != 1 || events[0].PermissionReview == nil {
				t.Fatalf("review events = %+v, want one permission_review", events)
			}
			got := events[0].PermissionReview
			if got.Outcome != tt.wantOutcome {
				t.Errorf("audit outcome = %q, want %q", got.Outcome, tt.wantOutcome)
			}
			if tt.wantReasonSub != "" && !strings.Contains(got.Reason, tt.wantReasonSub) {
				t.Errorf("audit reason = %q, want it to contain %q", got.Reason, tt.wantReasonSub)
			}
		})
	}
}

func TestApproveLastOverridesAnAutoReviewDenial(t *testing.T) {
	work := t.TempDir()
	tool := &fakeTool{name: "shell"}
	args := map[string]any{"command": "echo hi"}
	prov := &autoReviewProvider{steps: []reviewStep{
		stepCall("call-1", "shell", args),
		stepReply("first answer"),
		stepCall("call-2", "shell", args),
		stepReply("second answer"),
	}}
	approver := &recordingApprover{allow: true}
	rec := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Approver:   approver,
		Recorder:   rec,
		WorkDir:    work,
		AutoReview: &AutoReviewConfig{
			Enabled:    true,
			Categories: map[string]string{"shell": permission.AutoReviewDeny},
		},
	})

	if _, err := loop.ApproveLast(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "nothing was auto-denied") {
		t.Fatalf("ApproveLast before any denial = %v, want nothing was auto-denied", err)
	}

	if _, err := loop.Run(context.Background(), "say hi"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if tool.ran {
		t.Fatal("the tool ran although the category denied it")
	}

	name, err := loop.ApproveLast(context.Background())
	if err != nil {
		t.Fatalf("ApproveLast: %v", err)
	}
	if name != "shell" {
		t.Errorf("ApproveLast returned %q, want shell", name)
	}

	if _, err := loop.Run(context.Background(), "say hi again"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if !tool.ran {
		t.Error("the tool did not run after /approve-last overrode the denial")
	}
	if len(approver.calls) != 0 {
		t.Errorf("the approver was asked %d times, want none after the override", len(approver.calls))
	}
	if events := reviewEvents(rec.events); len(events) != 1 {
		t.Errorf("review events = %d, want 1 (only the original denial)", len(events))
	}

	if _, err := loop.ApproveLast(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "nothing was auto-denied") {
		t.Errorf("ApproveLast after the override = %v, want nothing was auto-denied", err)
	}
}
