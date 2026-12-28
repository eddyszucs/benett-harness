// Package factories discovers playbooks for repeatable jobs and puts the
// right one in front of the model at the moment the job starts.
//
// A factory is a Markdown playbook with a frontmatter: the steps of a job,
// the closing steps that prove it finished, and the rules that decide when
// it applies. It is a valid skill file, so a harness that reads skills can
// use it without this package; what this package adds is the trigger and the
// check.
//
// A factory is reached three ways:
//
//	explicitly   the user types /factory <id>
//	by intent    the prompt implies the job
//	by state     a tool call, a shell command, its result or the VCS state
//	             gives the job away
//
// The playbook reaches the model as the last system block of the request,
// re-rendered on every model call of the turn. The block says what it wins
// over and what it never wins over, because a position alone does not carry
// precedence: a rule that is merely nearer loses to a rule that is stated.
//
// At the end of a turn the closing steps of every engaged factory are
// checked against what the session actually observed. A step with a verify
// predicate closes only on evidence; an attest step closes on the word of
// the model, which is the weaker evidence and is reported as such.
//
// The libraries are the project's and the user's:
//
//	<workdir>/.benett/factories/<id>/SKILL.md     # the project
//	~/.benett/factories/<id>/SKILL.md             # the user, every project
//
// and the two playbooks that write playbooks ship inside the binary. A
// factory of the project is a third party: it is read, never executed, and
// it is untrusted until the user approves that exact content in that
// project.
package factories

import (
	"time"
)

// FileName is the name of the file that holds a factory.
const FileName = "SKILL.md"

// Stage is where a factory sits in the order of a job.
type Stage string

// The stages, in the order they are injected.
const (
	StageWork   Stage = "work"
	StageVerify Stage = "verify"
	StageShip   Stage = "ship"
	StageReview Stage = "review"
)

// Stages is the stage vocabulary, in injection order.
var Stages = []Stage{StageWork, StageVerify, StageShip, StageReview}

// StageRank returns the position of a stage in the order of work.
func StageRank(stage Stage) int {
	for i, candidate := range Stages {
		if candidate == stage {
			return i
		}
	}
	return len(Stages)
}

// Layer is where a factory was read from.
type Layer string

// The three layers, from the widest to the nearest.
const (
	// LayerBuiltin is a factory that ships inside the binary.
	LayerBuiltin Layer = "builtin"
	// LayerGlobal is a factory of the user, available in every project.
	LayerGlobal Layer = "global"
	// LayerProject is a factory of the project.
	LayerProject Layer = "project"
)

// TriggerMode is how a factory was reached.
type TriggerMode string

// The three ways to reach a factory.
const (
	ModeExplicit TriggerMode = "explicit"
	ModeIntent   TriggerMode = "intent"
	ModeState    TriggerMode = "state"
)

// LintLevel is the severity of a lint finding.
type LintLevel string

// The two levels of a finding.
const (
	LevelError   LintLevel = "error"
	LevelWarning LintLevel = "warning"
)

// LintFinding is one problem with a factory file.
type LintFinding struct {
	Level   LintLevel `json:"level"`
	Rule    string    `json:"rule"`
	Message string    `json:"message"`
}

// PathSpec is a set of globs that a path has to match.
type PathSpec struct {
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

// VCSCondition is a condition on the state of the working tree.
type VCSCondition struct {
	Dirty  *bool  `json:"dirty,omitempty"`
	Branch string `json:"branch,omitempty"`
}

// Requirement is a condition that has to hold as well.
type Requirement struct {
	VCS *VCSCondition `json:"vcs,omitempty"`
}

// Predicate is a condition over an observed event. The state triggers, the
// engage rules and the verify steps of a closing step all use it: one
// vocabulary, one meaning.
type Predicate struct {
	// ID names the predicate in the evidence and in the explanation.
	ID string `json:"id,omitempty"`

	// On is the kind of event the predicate reads: tool, shell,
	// shell.result or vcs.
	On string `json:"on"`

	// Tools are the tool names of a tool predicate.
	Tools []string `json:"tools,omitempty"`

	// Path are the globs the path of a tool call has to match.
	Path *PathSpec `json:"path,omitempty"`

	// Command is the regular expression a shell command matches.
	Command string `json:"command,omitempty"`

	// Cwd is the glob the working directory of a command matches.
	Cwd string `json:"cwd,omitempty"`

	// Exit is the exit status of a shell result.
	Exit *int `json:"exit,omitempty"`

	// Output is the regular expression the output of a command matches.
	Output string `json:"output,omitempty"`

	// Negate inverts a shell.result or vcs match.
	Negate bool `json:"negate,omitempty"`

	// Require are extra conditions that have to hold as well.
	Require []Requirement `json:"require,omitempty"`

	// Dirty is the state of the working tree of a vcs predicate.
	Dirty *bool `json:"dirty,omitempty"`

	// Branch is the regular expression the branch matches.
	Branch string `json:"branch,omitempty"`

	// Once is how often the predicate may fire: session (the default),
	// turn or always.
	Once string `json:"once,omitempty"`
}

// IntentRule matches the text of a prompt.
type IntentRule struct {
	// Phrases are matched as case-insensitive substrings.
	Phrases []string `json:"phrases,omitempty"`

	// Regex is a regular expression matched against the prompt.
	Regex string `json:"regex,omitempty"`

	// Exclude are regular expressions that suppress the whole rule.
	Exclude []string `json:"exclude,omitempty"`

	// Suppress are plain phrases that suppress the whole rule.
	Suppress []string `json:"suppress,omitempty"`

	// Match is "any" (the default) or "all".
	Match string `json:"match,omitempty"`

	// NegationWindow turns the built-in negation window off for this rule
	// when it is set to false.
	NegationWindow *bool `json:"negationWindow,omitempty"`
}

// ClosingStep is one step that has to be proven before the job is done.
type ClosingStep struct {
	// Step is the number of the step in the body.
	Step int `json:"step"`

	// ID names the step in the report.
	ID string `json:"id"`

	// Verify is the evidence that closes the step.
	Verify *Predicate `json:"verify,omitempty"`

	// Attest marks a step that only the model can claim.
	Attest bool `json:"attest,omitempty"`

	// Text is the line of the body, when it could be found.
	Text string `json:"text,omitempty"`
}

// StepInfo is one numbered step of the body.
type StepInfo struct {
	Number  int    `json:"number"`
	Text    string `json:"text"`
	Section string `json:"section"`
}

// Factory is one factory, read and linted.
type Factory struct {
	ID          string        `json:"id"`
	Layer       Layer         `json:"layer"`
	Path        string        `json:"path"`
	Dir         string        `json:"dir"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Body        string        `json:"body"`
	FileText    string        `json:"fileText"`
	Hash        string        `json:"hash"`
	AutoInvoke  bool          `json:"autoinvoke"`
	Scope       string        `json:"scope"`
	Stage       Stage         `json:"stage"`
	Intent      []IntentRule  `json:"intent,omitempty"`
	State       []Predicate   `json:"state,omitempty"`
	Engage      []Predicate   `json:"engage,omitempty"`
	Closing     []ClosingStep `json:"closing,omitempty"`
	Requires    []string      `json:"requires,omitempty"`
	MaxTokens   int           `json:"maxTokens,omitempty"`
	Steps       []StepInfo    `json:"steps,omitempty"`
	Lint        []LintFinding `json:"lint,omitempty"`

	// Valid reports that no finding of level error exists.
	Valid bool `json:"valid"`

	// Trusted reports that the factory may be injected without asking. A
	// builtin or a global factory is the user's own; a project factory is
	// trusted only after the user approved this exact content.
	Trusted bool `json:"trusted"`

	// Usable reports that the factory may be injected at all.
	Usable bool `json:"usable"`

	// UnusableReason says why a factory is not usable.
	UnusableReason string `json:"unusableReason,omitempty"`

	// CollisionWith is the layer of the factory this one replaced.
	CollisionWith Layer `json:"collisionWith,omitempty"`

	// Disabled marks a global factory the project switched off.
	Disabled bool `json:"disabled,omitempty"`
}

// RunFactory is the snapshot a run keeps of its factory for its lifetime.
//
// A file that is edited or deleted while the run lives does not change the
// playbook the model is following: the hash of a changed file is reported,
// and the change takes effect on the next explicit load.
type RunFactory struct {
	ID          string        `json:"id"`
	Layer       Layer         `json:"layer"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Body        string        `json:"body"`
	Hash        string        `json:"hash"`
	Scope       string        `json:"scope"`
	Stage       Stage         `json:"stage"`
	Steps       []StepInfo    `json:"steps"`
	Closing     []ClosingStep `json:"closing"`
	Engage      []Predicate   `json:"engage"`
	State       []Predicate   `json:"state"`
}

// Evidence is what fired a trigger, kept so the decision can explain itself.
type Evidence struct {
	Rule   string      `json:"rule"`
	Detail string      `json:"detail"`
	At     time.Time   `json:"at"`
	Mode   TriggerMode `json:"mode"`
}

// StepStatus is the state of one step of a run.
type StepStatus string

// The states a step can be in.
const (
	StepOpen     StepStatus = "open"
	StepDone     StepStatus = "done"
	StepAttested StepStatus = "attested"
	StepSkipped  StepStatus = "skipped"
	StepBlocked  StepStatus = "blocked"
)

// EvidenceKind says what closed a step.
type EvidenceKind string

// The kinds of evidence, from the strongest to the weakest.
const (
	// EvidenceObserved is a machine check that matched.
	EvidenceObserved EvidenceKind = "observed"
	// EvidenceAttested is the model's own record.
	EvidenceAttested EvidenceKind = "attested"
	// EvidenceSkipped is a user decision that the step is not required.
	EvidenceSkipped EvidenceKind = "skipped"
)

// StepState is the state of one step of a run.
type StepState struct {
	Status       StepStatus   `json:"status"`
	EvidenceKind EvidenceKind `json:"evidenceKind,omitempty"`
	Evidence     string       `json:"evidence,omitempty"`
	At           time.Time    `json:"at,omitempty"`
	Reason       string       `json:"reason,omitempty"`
}

// RunState is the state of a run.
type RunState string

// The states of a run.
const (
	RunPending RunState = "pending"
	RunActive  RunState = "active"
	RunPaused  RunState = "paused"
	RunClosed  RunState = "closed"
)

// Outcome is how a run ended.
type Outcome string

// The outcomes of a run.
const (
	OutcomeComplete    Outcome = "complete"
	OutcomeIncomplete  Outcome = "incomplete"
	OutcomeAbandoned   Outcome = "abandoned"
	OutcomeSuperseded  Outcome = "superseded"
	OutcomeInterrupted Outcome = "interrupted"
)

// Run is one factory active in a session.
type Run struct {
	Factory     RunFactory        `json:"factory"`
	Mode        TriggerMode       `json:"mode"`
	Evidence    Evidence          `json:"evidence"`
	State       RunState          `json:"state"`
	Engaged     bool              `json:"engaged"`
	EngagedBy   string            `json:"engagedBy,omitempty"`
	Steps       map[int]StepState `json:"steps"`
	Injections  int               `json:"injections"`
	Reminders   int               `json:"reminders"`
	Outcome     Outcome           `json:"outcome,omitempty"`
	ActivatedAt time.Time         `json:"activatedAt"`

	// FullUntil is the injection count through which the whole body is
	// shown: the first three, then a digest.
	FullUntil int `json:"fullUntil"`

	// LastFullStep is the step number of the last full injection, and
	// Nil until there was one. A step change forces the body again.
	LastFullStep *int `json:"lastFullStep,omitempty"`

	// PausedFrom is where a paused run returns to.
	PausedFrom RunState `json:"pausedFrom,omitempty"`
}

// Candidate is a trigger that matched a factory which could not be
// activated: its scope is taken by another run, or its run is closed.
//
// A candidate is recorded and shown, never injected. Injecting two
// playbooks for the same job is the failure the scope exists to prevent.
type Candidate struct {
	ID       string      `json:"id"`
	Scope    string      `json:"scope"`
	Mode     TriggerMode `json:"mode"`
	Rule     string      `json:"rule"`
	Evidence string      `json:"evidence"`
	At       time.Time   `json:"at"`
}

// IntentSuppression is an intent match that was suppressed, kept so
// /factory why can name it instead of silently dropping it.
type IntentSuppression struct {
	FactoryID string    `json:"factoryID"`
	Rule      string    `json:"rule"`
	Reason    string    `json:"reason"`
	Detail    string    `json:"detail"`
	At        time.Time `json:"at"`
}

// LastInjection describes what the last model call carried, for
// /factory status.
type LastInjection struct {
	Tokens   int            `json:"tokens"`
	Modes    []InjectedMode `json:"modes"`
	Degraded []string       `json:"degraded"`
	At       time.Time      `json:"at"`
}

// InjectedMode is one factory of the last injection and its form.
type InjectedMode struct {
	ID   string `json:"id"`
	Mode string `json:"mode"`
}

// Ledger is the record of the factories of one session.
//
// It is the single source of /factory status and /factory why, and it is
// persisted under ~/.benett/factories/.state/ledger so /factory report can
// read the sessions that are closed.
type Ledger struct {
	SessionID string `json:"sessionID"`

	// Order is the activation order of the runs, by factory id.
	Order []string `json:"order"`

	// Runs is one run per factory, by id.
	Runs map[string]*Run `json:"runs"`

	Candidates []Candidate `json:"candidates,omitempty"`

	// PromptKeys are the admissions that were already processed, so a
	// retried admission does not activate a factory twice.
	PromptKeys []string `json:"promptKeys,omitempty"`

	// IntentSuppressions are the recent matches that were suppressed.
	IntentSuppressions []IntentSuppression `json:"intentSuppressions,omitempty"`

	// CompactionPending marks a compaction that has not been applied to
	// the digest window yet.
	CompactionPending bool `json:"compactionPending,omitempty"`

	// OnceConsumed are the predicate keys consumed under once: session,
	// per factory.
	OnceConsumed map[string][]string `json:"onceConsumed,omitempty"`

	// Turn counts the turns of the session, for once: turn.
	Turn int `json:"turn,omitempty"`

	// Interrupted marks a turn that was interrupted: a stop check after
	// one would nag about work the user stopped.
	Interrupted bool `json:"interrupted,omitempty"`

	// LastInjection describes what the last model call carried.
	LastInjection *LastInjection `json:"lastInjection,omitempty"`
}

// VCSState is the state of the working tree at one moment.
type VCSState struct {
	Dirty  bool   `json:"dirty"`
	Branch string `json:"branch"`
}

// Observed is one event of the session, in the only shape the trigger
// engine understands. The agent loop normalizes its own events into it; the
// engine never looks at a provider message or a tool struct.
//
// One struct carries every kind instead of a union of types: the kind field
// says which of the fields are set, and a Go caller that has to type-switch
// on every event would be noise for no gain.
type Observed struct {
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`

	// Prompt.
	Text   string `json:"text,omitempty"`
	Origin string `json:"origin,omitempty"`

	// Tool.
	CallID string         `json:"callID,omitempty"`
	Tool   string         `json:"tool,omitempty"`
	Phase  string         `json:"phase,omitempty"`
	Status string         `json:"status,omitempty"`
	Paths  []string       `json:"paths,omitempty"`
	Input  map[string]any `json:"input,omitempty"`

	// Shell, result and VCS.
	Command string `json:"command,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Output  string `json:"output,omitempty"`
	Exit    int    `json:"exit,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
	Branch  string `json:"branch,omitempty"`

	// Turn and factory.
	TurnPhase string `json:"turnPhase,omitempty"`
	FactoryID string `json:"factoryID,omitempty"`
	Action    string `json:"action,omitempty"`
	Detail    string `json:"detail,omitempty"`

	// Delegated marks a child event mirrored into the parent's evidence.
	Delegated    bool   `json:"delegated,omitempty"`
	ChildSession string `json:"childSession,omitempty"`
}

// Event kinds.
const (
	KindPrompt  = "prompt"
	KindTool    = "tool"
	KindShell   = "shell"
	KindResult  = "result"
	KindVCS     = "vcs"
	KindTurn    = "turn"
	KindFactory = "factory"
)

// RepoConfig is the project's config.json under its factory library.
//
// It gives the factories the facts of the project they are not allowed to
// assume, and it may switch a global factory off. There is deliberately no
// key that approves a project factory: a repository cannot approve itself.
type RepoConfig struct {
	Source   *PathSpec         `json:"source,omitempty"`
	Commands map[string]string `json:"commands,omitempty"`
	Disable  []string          `json:"disable,omitempty"`
}

// Options configures an Engine.
type Options struct {
	// SessionID is the id of the session the engine belongs to.
	SessionID string

	// WorkDir is the directory the session runs in.
	WorkDir string

	// ProjectDir is the factory library of the project. Empty means the
	// project contributes nothing, which is what an untrusted project
	// gets.
	ProjectDir string

	// GlobalDir is the factory library of the user.
	GlobalDir string

	// StateDir holds the ledger and the trust store of the user
	// (~/.benett/factories/.state).
	StateDir string

	// TrustedProject says the user trusted the project. A project factory
	// is read only from a trusted project, and even then it needs an
	// approval of its exact content.
	TrustedProject bool

	// KnownSkillIDs are the names of the skills of the session, for the
	// lint that reports a factory whose id shadows a skill.
	KnownSkillIDs []string

	// MaxBlockTokens caps one injected block, in estimated tokens. Zero
	// means DefaultMaxBlockTokens.
	MaxBlockTokens int

	// MaxReminders is how many times a run is reminded before it closes
	// as incomplete. Zero means DefaultMaxReminders.
	MaxReminders int

	// MaxTraceEvents caps the trace of the session. Zero means
	// DefaultMaxTraceEvents.
	MaxTraceEvents int

	// SamplePrompts are the prompts of the intent dry run of
	// /factory check. Empty means the built-in ones.
	SamplePrompts []string

	// Disabled switches the whole feature off for the session.
	Disabled bool

	// SourceTool reports whether a tool name changes a file, for the
	// path classification of a tool predicate. The composition root
	// derives it from the tools' declarations. Nil means only the
	// foreign spellings classify (see PredicateContext.SourceTool).
	SourceTool func(name string) bool

	// Redact replaces the credential-shaped strings of a text before it
	// reaches the trace, the exported fixture and the persisted ledger.
	// The composition root passes the redaction of the transcript, so
	// there is one list of credential shapes and not two. A nil value
	// writes those files unmasked; every caller of this package passes
	// one.
	Redact func(string) string

	// VCSSampler reads the state of the working tree. Nil means the
	// session cannot answer a vcs predicate and no sample is taken.
	VCSSampler func() (*VCSState, error)

	// Now is the clock. Nil means time.Now.
	Now func() time.Time

	// Log receives the decisions of the engine.
	Log func(level, message string)
}

// Defaults of the engine.
const (
	// DefaultMaxBlockTokens is the cap of one injected block, in
	// estimated tokens.
	DefaultMaxBlockTokens = 4000

	// DefaultMaxReminders is how many times a run is reminded before it
	// closes as incomplete.
	DefaultMaxReminders = 2

	// DefaultMaxTraceEvents caps the trace of one session.
	DefaultMaxTraceEvents = 2000

	// DefaultBodyBudgetTokens is the size a factory body may reach before
	// the linter warns.
	DefaultBodyBudgetTokens = 1500
)
