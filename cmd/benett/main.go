// Command benett is the terminal-first AI coding agent harness.
//
// This file is the command line entry point: it parses the flags, hands the
// session to the composition root and turns a failure into an exit code.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/app"
	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
)

const appName = "benett"

// version is injected at build time:
//
//	go build -ldflags "-X main.version=v0.1.0" -o dist/benett ./cmd/benett
//
// and falls back to "dev" for a plain `go build`.
var version = "dev"

// optionalString is a flag value that may be given without one.
//
// A bool-like flag makes the flag package leave the next argument alone,
// so "benett --print --model x" reads --model as a flag and not as the
// task of --print.
type optionalString struct {
	value string
	set   bool
}

// String implements flag.Value.
func (o *optionalString) String() string { return o.value }

// Set implements flag.Value.
func (o *optionalString) Set(v string) error {
	o.set = true

	// A bool-like flag is set to "true" when it is given without a
	// value. That is the switch, not the value.
	if v == "true" {
		o.value = ""
		return nil
	}

	o.value = v
	return nil
}

// IsBoolFlag makes the value optional: the flag package does not consume
// the next argument for a bool-like flag.
func (o *optionalString) IsBoolFlag() bool { return true }

// TakesOptionalValue marks the flag as one that takes the next argument
// when there is one.
//
// The flag package leaves the next argument alone, because the flag may be
// given alone. The argument splitter hands it over when it is there and
// when it is not a flag: "benett --resume 20261122-153000-a3f1" resumes
// that session, and "benett --resume --print task" resumes the most
// recent one.
func (o *optionalString) TakesOptionalValue() bool { return true }

// cliFlags holds the parsed flag values of the command line. The
// subcommand handlers below take it instead of a parameter list
// that grows with every flag.
type cliFlags struct {
	showVersion      *bool
	printMode        *optionalString
	resumeMode       *optionalString
	forkMode         *optionalString
	worktreeMode     *optionalString
	factoryCheck     *optionalString
	factoryCheckJSON *bool
	model            *string
	effort           *string
	profile          *string
	format           *string
	agentName        *string
	workDir          *string
	permissionMode   *string
	sandboxLevel     *string
	promptFile       *string
	mcpEager         *bool
	trustProject     *bool
	quiet            *bool
	sessionsAll      *bool
	sessionsJSON     *bool
	statsDays        *int
	statsProject     *bool
	sessionsOut      *string
	sessionsNoTools  *bool
	sessionsCodeOnly *bool
	sessionsConvOnly *bool
	diffScope        *string
}

// defineFlags registers every flag of the command line on fs and
// returns their values.
func defineFlags(fs *flag.FlagSet) *cliFlags {
	f := &cliFlags{
		showVersion:      fs.Bool("version", false, "print the version and exit"),
		printMode:        &optionalString{},
		resumeMode:       &optionalString{},
		forkMode:         &optionalString{},
		worktreeMode:     &optionalString{},
		model:            fs.String("model", "", "model to use, e.g. minimax/MiniMax-M3.1-Flash"),
		effort:           fs.String("effort", "", "reasoning effort: off, none, minimal, low, medium, high, xhigh or max"),
		profile:          fs.String("profile", "", "configuration profile to layer over the user config (~/.benett/profiles/<name>.json)"),
		format:           fs.String("format", "text", "with --print, the output format: text or json (one JSON event per line)"),
		agentName:        fs.String("agent", "", "with --print, run this subagent on the task as its brief and print its result"),
		workDir:          fs.String("workdir", "", "working directory (defaults to the current directory)"),
		permissionMode:   fs.String("permission-mode", "", "permission mode: default, acceptEdits, plan or bypass"),
		sandboxLevel:     fs.String("sandbox", "", "OS sandbox for shell commands: readonly, workspace-write or full (default workspace-write)"),
		promptFile:       fs.String("prompt", "", "file that replaces the built-in system prompt"),
		mcpEager:         fs.Bool("mcp-eager", false, "start the MCP servers at startup instead of when they are needed"),
		trustProject:     fs.Bool("trust-project", false, "trust this project's configuration, hooks, MCP servers, plugins, skills and agents"),
		quiet:            fs.Bool("quiet", false, "with --print, write only the model's answer to stdout"),
		factoryCheck:     &optionalString{},
		factoryCheckJSON: fs.Bool("factory-check-json", false, "with --factory-check, print the result as JSON"),
		sessionsAll:      fs.Bool("all", false, "with the sessions command, include archived sessions"),
		sessionsJSON:     fs.Bool("json", false, "with the sessions, mcp, stats or doctor command, print the result as JSON (with export, write JSON instead of Markdown)"),
		statsDays:        fs.Int("days", 30, "with the stats command, how many days back to count (0 = all time)"),
		statsProject:     fs.Bool("project", false, "with the stats command, count only the sessions of the working directory"),
		sessionsOut:      fs.String("out", "", "with the sessions export command, write the export to this file instead of stdout"),
		sessionsNoTools:  fs.Bool("no-tools", false, "with the sessions export command, leave out tool calls and results"),
		sessionsCodeOnly: fs.Bool("code-only", false, "with the sessions rewind command, restore the files and leave the conversation as it is"),
		sessionsConvOnly: fs.Bool("conversation-only", false, "with the sessions rewind command, roll back the conversation and leave the files as they are"),
		diffScope:        fs.String("scope", "", "with the diff command, what to compare: uncommitted, committed, base, all or last-turn (default uncommitted)"),
	}
	fs.Var(f.printMode, "print", "run one task non-interactively and print the reply")
	fs.Var(f.resumeMode, "resume", "resume a session by id; without an id, the most recent one")
	fs.Var(f.forkMode, "fork", "fork a session by id (copies the conversation only, not files on disk); without an id, the most recent one")
	fs.Var(f.worktreeMode, "worktree", "run in a new git worktree on a branch of its own; optional label (git-only; untracked files follow only when included)")
	fs.StringVar(f.profile, "p", "", "alias for --profile")
	fs.Var(f.factoryCheck, "factory-check", "lint a factory library and replay its fixtures, then exit; without a path, the library of the project")
	return f
}

// exitUsage prints a usage error to stderr and exits 2.
func exitUsage(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", appName, fmt.Sprintf(format, args...))
	os.Exit(2)
}

// exitError prints an error to stderr and exits 1.
func exitError(err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", appName, err)
	os.Exit(1)
}

// resolveWorkDir returns the flag's workdir, or the current
// directory when the flag is empty.
func resolveWorkDir(value string) string {
	if value != "" {
		return value
	}
	cwd, err := os.Getwd()
	if err != nil {
		exitError(err)
	}
	return cwd
}

func main() {
	// The Linux sandbox launcher is a hidden subcommand of this binary:
	// it applies the Landlock ruleset and replaces itself with the shell
	// command. It is handled before the flag parser sees its arguments.
	if sandbox.Main(os.Args) {
		return
	}

	fs := flag.NewFlagSet(appName, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "%s %s - a terminal-first AI coding agent harness\n\n", appName, version)
		fmt.Fprintf(fs.Output(), "Usage:\n  %s [flags] [task]\n\nFlags:\n", appName)
		fs.PrintDefaults()
	}

	flags := defineFlags(fs)

	flagArgs, positional := splitArgs(fs, os.Args[1:])

	if err := fs.Parse(flagArgs); err != nil {
		os.Exit(2)
	}

	if *flags.showVersion {
		fmt.Printf("%s %s\n", appName, version)
		return
	}

	// The check of a factory library is a session of its own without a
	// session: it reads files, lints them and replays the fixtures, and
	// it needs no model and no key. It exits non-zero when a factory has
	// an error, so CI can refuse the change.
	if flags.factoryCheck.set {
		factoryCheckRun(flags)
		return
	}

	// The sessions command is a subcommand only when the first positional
	// argument is "sessions" and --print is not set: `--print "sessions
	// list"` is a task for the model, and so is `benett "sessions"`.
	if isSessionsCommand(positional, flags.printMode.set) {
		sessionsCommand(fs, flags, positional)
		return
	}
	isStatsCmd := isStatsCommand(positional, flags.printMode.set)
	isDoctorCmd := isDoctorCommand(positional, flags.printMode.set)
	isDiffCmd := isDiffCommand(positional, flags.printMode.set)
	isMCPCmd := isMCPCommand(positional, flags.printMode.set)

	// The mcp command is a subcommand only when the first positional
	// argument is "mcp" and --print is not set, the same rule as sessions:
	// `--print "mcp list"` is a task for the model.
	if isMCPCmd {
		mcpCommand(fs, flags, positional)
		return
	}

	sharedFlagChecks(fs, flags, isStatsCmd, isDoctorCmd, isDiffCmd)

	// The stats command is a subcommand only when the first positional
	// argument is "stats" and --print is not set, the same rule as
	// sessions: `--print "stats"` is a task for the model.
	if isStatsCmd {
		statsCommand(flags, positional)
		return
	}

	// The doctor command is a subcommand only when the first positional
	// argument is "doctor" and --print is not set, the same rule as
	// sessions.
	if isDoctorCmd {
		doctorCommand(flags, positional)
		return
	}

	// The diff command is a subcommand only when the first positional
	// argument is "diff" and --print is not set, the same rule as
	// sessions: `--print "diff"` is a task for the model.
	if isDiffCmd {
		diffCommand(flags, positional)
		return
	}

	// The connect command is a subcommand only when the first positional
	// argument is "connect" and --print is not set, the same rule as
	// sessions and diff. It reads one line with the key from stdin and
	// never echoes it.
	if isConnectCommand(positional, flags.printMode.set) {
		connectCommand(flags, positional)
		return
	}

	runTask(flags, positional)
}

// factoryCheckRun is the --factory-check command.
func factoryCheckRun(flags *cliFlags) {
	workDir := resolveWorkDir(*flags.workDir)
	if err := app.CheckFactories(os.Stdout, flags.factoryCheck.value, workDir, *flags.factoryCheckJSON); err != nil {
		exitError(err)
	}
}

// sessionsCommand is the sessions subcommand.
func sessionsCommand(fs *flag.FlagSet, flags *cliFlags, positional []string) {
	if *flags.format != "text" {
		exitUsage("--format is only for --print; use --json with the sessions command")
	}
	// --out and --no-tools are options of the export verb alone.
	isExport := len(positional) >= 2 && positional[1] == "export"
	if *flags.sessionsOut != "" && !isExport {
		exitUsage("--out is only for the sessions export command")
	}
	if *flags.sessionsNoTools && !isExport {
		exitUsage("--no-tools is only for the sessions export command")
	}
	isRewind := len(positional) >= 2 && positional[1] == "rewind"
	if *flags.sessionsCodeOnly && !isRewind {
		exitUsage("--code-only is only for the sessions rewind command")
	}
	if *flags.sessionsConvOnly && !isRewind {
		exitUsage("--conversation-only is only for the sessions rewind command")
	}
	if *flags.sessionsCodeOnly && *flags.sessionsConvOnly {
		exitUsage("--code-only and --conversation-only cannot be used together")
	}
	if *flags.diffScope != "" {
		exitUsage("--scope is only for the diff command")
	}
	if flagWasSet(fs, "days") {
		exitUsage("--days is only for the stats command")
	}
	if *flags.statsProject {
		exitUsage("--project is only for the stats command")
	}
	workDir := resolveWorkDir(*flags.workDir)
	if err := cli.RunSessions(os.Stdout, workDir, positional[1:], cli.SessionsOptions{
		IncludeArchived:  *flags.sessionsAll,
		JSON:             *flags.sessionsJSON,
		Out:              *flags.sessionsOut,
		NoTools:          *flags.sessionsNoTools,
		CodeOnly:         *flags.sessionsCodeOnly,
		ConversationOnly: *flags.sessionsConvOnly,
	}); err != nil {
		if errors.Is(err, cli.ErrSessionsUsage) {
			exitUsage("%v", err)
		}
		exitError(err)
	}
}

// mcpCommand is the mcp subcommand.
func mcpCommand(fs *flag.FlagSet, flags *cliFlags, positional []string) {
	if *flags.format != "text" {
		exitUsage("--format is only for --print; use --json with the mcp list command")
	}
	if *flags.sessionsAll || *flags.sessionsOut != "" || *flags.sessionsNoTools || *flags.sessionsCodeOnly || *flags.sessionsConvOnly || flagWasSet(fs, "days") || *flags.statsProject || *flags.diffScope != "" {
		exitUsage("the flags of the sessions, stats and diff commands are not for the mcp command")
	}
	workDir := resolveWorkDir(*flags.workDir)
	if err := cli.RunMCPCommand(os.Stdout, os.Stdin, workDir, positional[1:], *flags.sessionsJSON); err != nil {
		if errors.Is(err, cli.ErrMCPUsage) {
			exitUsage("%v", err)
		}
		exitError(err)
	}
}

// sharedFlagChecks refuses the subcommand flags outside their
// commands, for every command that reaches the task path.
func sharedFlagChecks(fs *flag.FlagSet, flags *cliFlags, isStatsCmd, isDoctorCmd, isDiffCmd bool) {
	if *flags.sessionsAll {
		exitUsage("--all is only for the sessions command")
	}
	if *flags.sessionsJSON && !isStatsCmd && !isDoctorCmd {
		exitUsage("--json is only for the sessions, stats and doctor commands")
	}
	if *flags.sessionsOut != "" {
		exitUsage("--out is only for the sessions export command")
	}
	if *flags.sessionsNoTools {
		exitUsage("--no-tools is only for the sessions export command")
	}
	if *flags.sessionsCodeOnly {
		exitUsage("--code-only is only for the sessions rewind command")
	}
	if *flags.sessionsConvOnly {
		exitUsage("--conversation-only is only for the sessions rewind command")
	}
	if flagWasSet(fs, "days") && !isStatsCmd {
		exitUsage("--days is only for the stats command")
	}
	if *flags.statsProject && !isStatsCmd {
		exitUsage("--project is only for the stats command")
	}
	if *flags.diffScope != "" && !isDiffCmd {
		exitUsage("--scope is only for the diff command")
	}
}

// statsCommand is the stats subcommand.
func statsCommand(flags *cliFlags, positional []string) {
	if *flags.format != "text" {
		exitUsage("--format is only for --print; use --json with the stats command")
	}
	if len(positional) > 1 {
		exitUsage("stats takes no arguments (use --days and --project)")
	}
	if *flags.statsDays < 0 {
		exitUsage("--days must be zero or more")
	}
	workDir := resolveWorkDir(*flags.workDir)
	if err := cli.RunStats(os.Stdout, workDir, *flags.statsDays, *flags.sessionsJSON, *flags.statsProject); err != nil {
		exitError(err)
	}
}

// doctorCommand is the doctor subcommand.
func doctorCommand(flags *cliFlags, positional []string) {
	if *flags.format != "text" {
		exitUsage("--format is only for --print; use --json with the doctor command")
	}
	if len(positional) > 1 {
		exitUsage("doctor takes no arguments")
	}
	workDir := resolveWorkDir(*flags.workDir)
	code, err := cli.RunDoctor(os.Stdout, workDir, version, *flags.sessionsJSON)
	if err != nil {
		exitError(err)
	}
	if code != 0 {
		os.Exit(code)
	}
}

// diffCommand is the diff subcommand.
func diffCommand(flags *cliFlags, positional []string) {
	if *flags.format != "text" {
		exitUsage("--format is only for --print; use --scope with the diff command")
	}
	if len(positional) > 1 {
		exitUsage("diff takes no arguments (use --scope)")
	}
	workDir := resolveWorkDir(*flags.workDir)
	if _, err := cli.RunDiff(os.Stdout, workDir, *flags.diffScope); err != nil {
		if errors.Is(err, cli.ErrDiffUsage) {
			exitUsage("%v", err)
		}
		exitError(err)
	}
}

// connectCommand is the connect subcommand.
func connectCommand(flags *cliFlags, positional []string) {
	if *flags.format != "text" {
		exitUsage("--format is only for --print; the connect command writes the key to the user config")
	}
	if len(positional) != 2 {
		exitUsage("usage: benett connect <provider>")
	}
	providerName := positional[1]
	key, err := readConnectKey(os.Stdin, providerName)
	if err != nil {
		exitError(err)
	}
	if err := cli.SaveAPIKey(providerName, key); err != nil {
		exitError(err)
	}
	fmt.Printf("%s: key saved to user config (restart benett to use it)\n", providerName)
}

// runTask is the task path: the positional argument or --print,
// validated and handed to the composition root.
func runTask(flags *cliFlags, positional []string) {
	if len(positional) > 1 {
		exitUsage("only one task can be given")
	}

	// The task comes from the positional argument or from --print. The
	// positional form wins, because it is the more explicit of the two.
	task := flags.printMode.value
	if len(positional) == 1 {
		task = positional[0]
	}

	opts := app.Options{
		Version:        version,
		Model:          *flags.model,
		Effort:         *flags.effort,
		Profile:        *flags.profile,
		WorkDir:        *flags.workDir,
		Print:          task,
		PrintMode:      flags.printMode.set,
		Agent:          *flags.agentName,
		Format:         *flags.format,
		PermissionMode: *flags.permissionMode,
		Sandbox:        *flags.sandboxLevel,
		Prompt:         *flags.promptFile,
		MCPEager:       *flags.mcpEager,
		TrustProject:   *flags.trustProject,
		Quiet:          *flags.quiet,
	}

	// The resume is optional: without the flag a new session is started,
	// with an id the named session continues, and without an id the most
	// recent one continues.
	if flags.resumeMode.set {
		id := flags.resumeMode.value
		opts.Resume = &id
	}

	// The fork is optional too: a value names the source session, and
	// without one the most recent session is forked. The fork always
	// copies the whole conversation up to the end.
	if flags.forkMode.set {
		id := flags.forkMode.value
		opts.Fork = &id
	}

	// The worktree is optional too: without a value the worktree is
	// labeled "session", and with one the label names its branch.
	if flags.worktreeMode.set {
		label := flags.worktreeMode.value
		opts.Worktree = &label
	}

	if err := app.ValidateOptions(opts); err != nil {
		exitUsage("%v", err)
	}

	if err := app.Run(os.Stdout, os.Stderr, opts); err != nil {
		exitError(err)
	}
}

// isSessionsCommand reports whether the command line asks for the sessions
// subcommand.
//
// The positional form wins only when --print is not set: `benett sessions
// list` is the subcommand, while `benett --print "sessions list"` is a task
// for the model, the same way a positional task and --print already relate.
func isSessionsCommand(positional []string, printMode bool) bool {
	return !printMode && len(positional) >= 1 && positional[0] == "sessions"
}

// isDiffCommand reports whether the command line asks for the diff
// subcommand: the positional "diff" wins only when --print is not set.
func isDiffCommand(positional []string, printMode bool) bool {
	return !printMode && len(positional) >= 1 && positional[0] == "diff"
}

// isConnectCommand reports whether the command line asks for the connect
// subcommand: the positional "connect" wins only when --print is not set.
func isConnectCommand(positional []string, printMode bool) bool {
	return !printMode && len(positional) >= 1 && positional[0] == "connect"
}

// isStatsCommand reports whether the command line asks for the stats
// subcommand: the positional "stats" wins only when --print is not set.
func isStatsCommand(positional []string, printMode bool) bool {
	return !printMode && len(positional) >= 1 && positional[0] == "stats"
}

// isDoctorCommand reports whether the command line asks for the doctor
// subcommand: the positional "doctor" wins only when --print is not set.
func isDoctorCommand(positional []string, printMode bool) bool {
	return !printMode && len(positional) >= 1 && positional[0] == "doctor"
}

// isMCPCommand reports whether the command line asks for the mcp
// subcommand: the positional "mcp" wins only when --print is not set.
func isMCPCommand(positional []string, printMode bool) bool {
	return !printMode && len(positional) >= 1 && positional[0] == "mcp"
}

// flagWasSet reports whether a flag was given on the command line, even
// when its value equals the default.
func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

// readConnectKey reads one line from the input, trimmed. An empty line is
// an error unless the named provider needs no key by its effective auth
// (a catalog entry with auth "none", or a user entry with auth "none"):
// such a provider is marked unauthenticated and the empty key is accepted.
// A project configuration's auth is never consulted, trusted or not.
func readConnectKey(r io.Reader, providerName string) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) && line == "" {
		return "", fmt.Errorf("read the key from stdin: %w", err)
	}
	key := strings.TrimSpace(line)
	if key == "" {
		if cli.ProviderNeedsNoKey(providerName) {
			return "", nil
		}
		return "", fmt.Errorf("no key given on stdin")
	}
	return key, nil
}

// splitArgs separates the flags from the positional arguments.
//
// The flags are returned first, so the flag package sees them all: a
// command like "benett --print \"task\" --model x" has to keep working
// whatever the order of the arguments is.
//
// Whether a flag consumes the next argument is read from the flag
// definitions, not from a hand-written list: a list would silently rot the
// first time a flag is added or renamed.
func splitArgs(fs *flag.FlagSet, args []string) (flagArgs, positional []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]

		if arg == "--" {
			// Everything after the terminator is a task, even when it
			// starts with a dash.
			positional = append(positional, args[i+1:]...)
			break
		}

		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}

		name := strings.TrimLeft(arg, "-")
		if strings.Contains(name, "=") {
			// The value is inline, nothing else to consume.
			flagArgs = append(flagArgs, arg)
			continue
		}

		f := fs.Lookup(name)
		if f == nil {
			flagArgs = append(flagArgs, arg)
			continue
		}

		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			// A bool-like flag never consumes the next argument for
			// the flag package, but it may take it: the value of
			// "--resume 20261122-153000-a3f1" is the session, and the
			// value of "--print do it" is the task.
			ov, optional := f.Value.(interface{ TakesOptionalValue() bool })
			if optional && ov.TakesOptionalValue() && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				// The value is handed over inline, so the flag
				// package reads it as the value of the flag and
				// not as the positional argument that follows it.
				flagArgs = append(flagArgs, arg+"="+args[i+1])
				i++
				continue
			}
			flagArgs = append(flagArgs, arg)
			continue
		}

		flagArgs = append(flagArgs, arg)

		if i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return flagArgs, positional
}
