package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/session"
)

// testFlags holds the flags of the command and the flag set they live in.
type testFlags struct {
	fs      *flag.FlagSet
	resume  *optionalString
	fork    *optionalString
	print   *optionalString
	model   *string
	profile *string
	format  *string
	eager   *bool
}

// newFlagSet returns the flag set of the command.
func newFlagSet() *testFlags {
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)

	f := &testFlags{fs: fs}
	f.resume = &optionalString{}
	f.fork = &optionalString{}
	f.print = &optionalString{}
	f.model = fs.String("model", "", "model to use")
	f.profile = fs.String("profile", "", "configuration profile to layer over the user config")
	fs.StringVar(f.profile, "p", "", "alias for --profile")
	f.format = fs.String("format", "text", "with --print, the output format: text or json")
	f.eager = fs.Bool("mcp-eager", false, "start the MCP servers at startup")

	fs.Var(f.resume, "resume", "resume a session by id")
	fs.Var(f.fork, "fork", "fork a session by id; without an id, the most recent one")
	fs.Var(f.print, "print", "run one task non-interactively and print the reply")
	return f
}

func TestSplitArgsKeepsTheFlagsAndThePositionalApart(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		wantFlags    []string
		wantPosition []string
	}{
		{
			name:         "a task on its own",
			args:         []string{"write the file"},
			wantFlags:    nil,
			wantPosition: []string{"write the file"},
		},
		{
			name:         "a flag with a value",
			args:         []string{"--model", "minimax/MiniMax-M3.1-Flash", "write the file"},
			wantFlags:    []string{"--model", "minimax/MiniMax-M3.1-Flash"},
			wantPosition: []string{"write the file"},
		},
		{
			name:         "a flag with an inline value",
			args:         []string{"--model=minimax/MiniMax-M3.1-Flash"},
			wantFlags:    []string{"--model=minimax/MiniMax-M3.1-Flash"},
			wantPosition: nil,
		},
		{
			name:         "an optional value flag takes the next argument",
			args:         []string{"--resume", "20261122-153000-a3f1", "--print", "write the file"},
			wantFlags:    []string{"--resume=20261122-153000-a3f1", "--print=write the file"},
			wantPosition: nil,
		},
		{
			name:         "an optional value flag alone takes nothing",
			args:         []string{"--resume", "--print", "write the file"},
			wantFlags:    []string{"--resume", "--print=write the file"},
			wantPosition: nil,
		},
		{
			name:         "a flag after the task",
			args:         []string{"--print", "write the file", "--model", "x"},
			wantFlags:    []string{"--print=write the file", "--model", "x"},
			wantPosition: nil,
		},
		{
			name:         "the terminator protects a task that starts with a dash",
			args:         []string{"--model", "x", "--", "--starts-with-a-dash"},
			wantFlags:    []string{"--model", "x"},
			wantPosition: []string{"--starts-with-a-dash"},
		},
		{
			name:         "a lone dash is a task",
			args:         []string{"-"},
			wantFlags:    nil,
			wantPosition: []string{"-"},
		},
		{
			name:         "a flag that the command does not know",
			args:         []string{"--nosuchflag", "write the file"},
			wantFlags:    []string{"--nosuchflag"},
			wantPosition: []string{"write the file"},
		},
		{
			name:         "a bool flag takes no value",
			args:         []string{"--mcp-eager", "write the file"},
			wantFlags:    []string{"--mcp-eager"},
			wantPosition: []string{"write the file"},
		},
		{
			name:         "a flag at the end without a value",
			args:         []string{"write the file", "--model"},
			wantFlags:    []string{"--model"},
			wantPosition: []string{"write the file"},
		},
		{
			name:         "an optional value flag before another flag",
			args:         []string{"--print", "--model", "x"},
			wantFlags:    []string{"--print", "--model", "x"},
			wantPosition: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFlagSet()

			flags, positional := splitArgs(fs.fs, tt.args)

			if len(flags) != len(tt.wantFlags) {
				t.Fatalf("the flags = %v, want %v", flags, tt.wantFlags)
			}
			for i, flag := range flags {
				if flag != tt.wantFlags[i] {
					t.Errorf("the flag %d = %q, want %q", i, flag, tt.wantFlags[i])
				}
			}

			if len(positional) != len(tt.wantPosition) {
				t.Fatalf("the positional arguments = %v, want %v", positional, tt.wantPosition)
			}
			for i, arg := range positional {
				if arg != tt.wantPosition[i] {
					t.Errorf("the positional argument %d = %q, want %q", i, arg, tt.wantPosition[i])
				}
			}
		})
	}
}

func TestTheResumeFlagTakesTheSessionID(t *testing.T) {
	fs := newFlagSet()

	flags, positional := splitArgs(fs.fs, []string{"--resume", "20261122-153000-a3f1", "--print", "write the file"})
	if err := fs.fs.Parse(flags); err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if !fs.resume.set {
		t.Fatal("the resume flag was not set")
	}
	if fs.resume.value != "20261122-153000-a3f1" {
		t.Errorf("the session = %q, want %q", fs.resume.value, "20261122-153000-a3f1")
	}
	if fs.print.value != "write the file" {
		t.Errorf("the task = %q, want %q", fs.print.value, "write the file")
	}
	if len(positional) != 0 {
		t.Errorf("the positional arguments = %v, want none", positional)
	}
}

func TestTheResumeFlagAloneMeansTheMostRecentSession(t *testing.T) {
	fs := newFlagSet()

	flags, _ := splitArgs(fs.fs, []string{"--resume"})
	if err := fs.fs.Parse(flags); err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if !fs.resume.set {
		t.Fatal("the resume flag was not set")
	}
	if fs.resume.value != "" {
		t.Errorf("the session = %q, want the most recent one", fs.resume.value)
	}
}

// TestTheForkFlagTakesTheSessionID pins the destination and bare forms of
// --fork: with a value it names the source session, and alone it takes no
// argument and means the most recent session.
func TestTheForkFlagTakesTheSessionID(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantFork  string
		wantPrint string
	}{
		{
			name:      "with a session id",
			args:      []string{"--fork", "20261122-153000-a3f1", "--print", "write the file"},
			wantFork:  "20261122-153000-a3f1",
			wantPrint: "write the file",
		},
		{
			name:      "with a session name",
			args:      []string{"--fork", "Orders Grid", "--print", "write the file"},
			wantFork:  "Orders Grid",
			wantPrint: "write the file",
		},
		{
			name:      "with an inline value",
			args:      []string{"--fork=20261122-153000-a3f1", "--print", "hi"},
			wantFork:  "20261122-153000-a3f1",
			wantPrint: "hi",
		},
		{
			name:      "alone is the most recent session",
			args:      []string{"--fork", "--print", "write the file"},
			wantFork:  "",
			wantPrint: "write the file",
		},
		{
			name:      "alone at the end of the command line",
			args:      []string{"--print", "write the file", "--fork"},
			wantFork:  "",
			wantPrint: "write the file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFlagSet()

			flags, positional := splitArgs(fs.fs, tt.args)
			if err := fs.fs.Parse(flags); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(positional) != 0 {
				t.Errorf("the positional arguments = %v, want none", positional)
			}
			if !fs.fork.set {
				t.Fatal("the fork flag was not set")
			}
			if fs.fork.value != tt.wantFork {
				t.Errorf("the fork session = %q, want %q", fs.fork.value, tt.wantFork)
			}
			if fs.print.value != tt.wantPrint {
				t.Errorf("the task = %q, want %q", fs.print.value, tt.wantPrint)
			}
		})
	}
}

func TestTheOptionalStringFlag(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		want      string
		wantSet   bool
		wantIsBol bool
	}{
		{
			name:      "a flag given without a value is a switch",
			value:     "true",
			want:      "",
			wantSet:   true,
			wantIsBol: true,
		},
		{
			name:      "a flag given with a value keeps it",
			value:     "write the file",
			want:      "write the file",
			wantSet:   true,
			wantIsBol: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			flag := &optionalString{}

			if err := flag.Set(tt.value); err != nil {
				t.Fatalf("Set(%q): %v", tt.value, err)
			}
			if flag.set != tt.wantSet {
				t.Errorf("the flag was set = %v, want %v", flag.set, tt.wantSet)
			}
			if flag.value != tt.want {
				t.Errorf("the value = %q, want %q", flag.value, tt.want)
			}
			if got := flag.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}

			// The flag is bool-like, so the flag package leaves the
			// next argument alone, and it may take it: the value of
			// "--resume 20261122-153000-a3f1" is the session.
			if !flag.IsBoolFlag() {
				t.Error("the flag is not bool-like, want it to be")
			}
			if !flag.TakesOptionalValue() {
				t.Error("the flag does not take an optional value, want it to")
			}
		})
	}
}

func TestTheProfileFlagsSetTheSameDestination(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "the long flag", args: []string{"--profile", "careful-review"}},
		{name: "the short flag", args: []string{"-p", "careful-review"}},
		{name: "the long flag with an inline value", args: []string{"--profile=careful-review"}},
		{name: "the short flag with an inline value", args: []string{"-p=careful-review"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFlagSet()

			flags, positional := splitArgs(fs.fs, tt.args)
			if err := fs.fs.Parse(flags); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(positional) != 0 {
				t.Errorf("the positional arguments = %v, want none", positional)
			}
			if got := *fs.profile; got != "careful-review" {
				t.Errorf("the profile = %q, want careful-review", got)
			}
		})
	}
}

func TestTheFormatFlagSetsTheDestination(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "the default is text", args: []string{"--print", "hi"}, want: "text"},
		{name: "json", args: []string{"--format", "json", "--print", "hi"}, want: "json"},
		{name: "json with an inline value", args: []string{"--format=json", "--print", "hi"}, want: "json"},
		{name: "text spelled out", args: []string{"--format", "text", "--print", "hi"}, want: "text"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFlagSet()

			flags, positional := splitArgs(fs.fs, tt.args)
			if err := fs.fs.Parse(flags); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(positional) != 0 {
				t.Errorf("the positional arguments = %v, want none", positional)
			}
			if got := *fs.format; got != tt.want {
				t.Errorf("the format = %q, want %q", got, tt.want)
			}
		})
	}
}

// captureStdout runs fn and returns what it wrote to the standard output.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}

	old := os.Stdout
	os.Stdout = writer
	defer func() { os.Stdout = old }()

	fn()

	if err := writer.Close(); err != nil {
		t.Fatalf("close the pipe: %v", err)
	}

	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read the output: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close the reader: %v", err)
	}

	return string(out)
}

func TestTheVersionFlagPrintsTheVersionAndStops(t *testing.T) {
	out := captureStdout(t, func() {
		old := os.Args
		os.Args = []string{"benett", "--version"}
		defer func() { os.Args = old }()

		main()
	})

	if !strings.Contains(out, appName) {
		t.Errorf("the output = %q, want it to name the command", out)
	}
	if !strings.Contains(out, version) {
		t.Errorf("the output = %q, want it to carry the version %q", out, version)
	}
}

// The environment variable that turns the test binary into the command.
const envRunMain = "BENETT_TEST_RUN_MAIN"

// The environment variable that holds the arguments of the command.
const envRunMainArgs = "BENETT_TEST_RUN_MAIN_ARGS"

// TestMainInAChildProcess runs the command in a child process.
//
// The command ends the process with an exit code, and a test process may
// not end itself: the command is run in a child, and the child reports
// its exit code.
func TestMainInAChildProcess(t *testing.T) {
	if os.Getenv(envRunMain) != "1" {
		t.Skip("the command is not asked for in this process")
	}

	os.Args = append([]string{"benett"}, strings.Split(os.Getenv(envRunMainArgs), "\n")...)

	main()

	// The command returned normally, so the exit code is 0. The child ends
	// here rather than letting the test framework print its PASS line on
	// the standard output the command is being checked on.
	os.Exit(0)
}

// runMain runs the command in a child process and returns its exit code
// and what it wrote to the standard error.
func runMain(t *testing.T, args ...string) (int, string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestMainInAChildProcess$")
	cmd.Env = append(os.Environ(),
		envRunMain+"=1",
		envRunMainArgs+"="+strings.Join(args, "\n"),
	)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard

	err := cmd.Run()

	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, stderr.String()
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), stderr.String()
	default:
		t.Fatalf("run the command: %v", err)
		return 0, ""
	}
}

func TestTheCommandRefusesWhatItCannotRun(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "a flag that does not exist",
			args:    []string{"--nosuchflag"},
			wantErr: "not defined",
		},
		{
			name:    "two tasks",
			args:    []string{"write the file", "and this one too"},
			wantErr: "only one task",
		},
		{
			name:    "the print flag without a task",
			args:    []string{"--print"},
			wantErr: "--print needs a task",
		},
		{
			name:    "a format that does not exist",
			args:    []string{"--format", "yaml", "--print", "write the file"},
			wantErr: "unknown --format",
		},
		{
			name:    "the json format without a print task",
			args:    []string{"--format", "json"},
			wantErr: "--format json requires --print",
		},
		{
			name:    "the agent flag without a print task",
			args:    []string{"--agent", "reviewer"},
			wantErr: "--agent requires --print",
		},
		{
			name:    "the agent flag with a positional brief but no print",
			args:    []string{"--agent", "reviewer", "review the code"},
			wantErr: "--agent requires --print",
		},
		{
			name:    "a sandbox level that does not exist",
			args:    []string{"--sandbox", "wide-open", "--print", "hello"},
			wantErr: "unknown sandbox level",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stderr := runMain(t, tt.args...)

			// The exit code 2 is the code of a command line that is
			// wrong: the session never starts.
			if code != 2 {
				t.Fatalf("the exit code = %d, want 2 (the standard error is %q)", code, stderr)
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Errorf("the standard error = %q, want it to contain %q", stderr, tt.wantErr)
			}
		})
	}
}

// TestTheAgentFlagFailsForAnUnknownAgentBeforeAnyModelCall checks the
// --agent flag: an agent that does not exist is refused before the model is
// called, and the refusal names the agents of the session.
//
// The provider of the session points at a closed local port: a model call
// would fail with a connection error, so the refusal has to come first.
func TestTheAgentFlagFailsForAnUnknownAgentBeforeAnyModelCall(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	t.Setenv("BENNETT_MODEL", "")
	t.Setenv("BENNETT_PERMISSION_MODE", "")
	t.Setenv("MINIMAX_API_KEY", "")

	if err := os.MkdirAll(filepath.Join(home, ".benett"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := `{
	  "model": "local/qwen",
	  "providers": {
	    "local": {
	      "api_type": "openai",
	      "base_url": "http://127.0.0.1:1/v1",
	      "auth": "none",
	      "models": {"qwen": {"context_window": 32768}}
	    }
	  }
	}`
	if err := os.WriteFile(filepath.Join(home, ".benett", "config.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	agentDir := filepath.Join(work, ".benett", "agents")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "reviewer.md"),
		[]byte("---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runMainOutput(t,
		"--workdir", work, "--trust-project", "--agent", "ghost", "--print", "review the code")
	if code != 1 {
		t.Fatalf("the exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, `unknown agent "ghost"`) {
		t.Errorf("the standard error = %q, want it to refuse the unknown agent", stderr)
	}
	if !strings.Contains(stderr, "reviewer") {
		t.Errorf("the standard error = %q, want it to list the agents of the session", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing: the agent did not run", stdout)
	}
}

// TestTheProfileFlagReachesTheSession checks that the command passes the
// profile to the configuration loader under both spellings of the flag.
func TestTheProfileFlagReachesTheSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	for _, flag := range []string{"--profile", "-p"} {
		t.Run(flag, func(t *testing.T) {
			code, stderr := runMain(t, "--print", "hi", flag, "../escape")
			if code != 1 {
				t.Fatalf("the exit code = %d, want 1 (the standard error is %q)", code, stderr)
			}
			if !strings.Contains(stderr, "invalid profile name") {
				t.Errorf("the standard error = %q, want it to refuse the invalid profile name", stderr)
			}
		})
	}
}

// runMainOutput runs the command in a child process and returns its exit
// code, standard output and standard error.
func runMainOutput(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestMainInAChildProcess$")
	cmd.Env = append(os.Environ(),
		envRunMain+"=1",
		envRunMainArgs+"="+strings.Join(args, "\n"),
	)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, stdout.String(), stderr.String()
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), stdout.String(), stderr.String()
	default:
		t.Fatalf("run the command: %v", err)
		return 0, "", ""
	}
}

// TestIsSessionsCommand pins the dispatch rule: the subcommand is only the
// positional "sessions" when --print is not set.
func TestIsSessionsCommand(t *testing.T) {
	tests := []struct {
		name       string
		positional []string
		printMode  bool
		want       bool
	}{
		{name: "sessions list", positional: []string{"sessions", "list"}, want: true},
		{name: "sessions alone", positional: []string{"sessions"}, want: true},
		{name: "with --print it is a task", positional: []string{"sessions"}, printMode: true, want: false},
		{name: "another task", positional: []string{"write the file"}, want: false},
		{name: "no positional arguments", positional: nil, want: false},
		{name: "a different case is a task", positional: []string{"Sessions"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isSessionsCommand(tt.positional, tt.printMode); got != tt.want {
				t.Errorf("isSessionsCommand(%v, %v) = %v, want %v", tt.positional, tt.printMode, got, tt.want)
			}
		})
	}
}

// seedMainSession writes one transcript into the sessions of a throwaway
// home.
func seedMainSession(t *testing.T, home, id, prompt string) {
	t.Helper()

	store := session.NewStore(filepath.Join(home, ".benett", "sessions"))
	writer, err := store.Create(id, session.SessionInfo{Model: "minimax/MiniMax-M3.1-Flash"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := writer.Record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: []string{prompt}},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.Chtimes(store.Path(id), time.Now(), time.Now()); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

func TestTheSessionsCommandListsTheLibrary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	seedMainSession(t, home, "20261122-153000-a3f1", "debug the flaky test")

	for _, args := range [][]string{
		{"sessions"},
		{"sessions", "list"},
		{"sessions", "search", "flaky"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr := runMainOutput(t, args...)
			if code != 0 {
				t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
			}
			if !strings.Contains(stdout, "20261122-153000-a3f1") {
				t.Errorf("stdout = %q, want the session listed", stdout)
			}
		})
	}

	t.Run("json", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "sessions", "list", "--json")
		if code != 0 {
			t.Fatalf("the exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		var summaries []session.Summary
		if err := json.Unmarshal([]byte(stdout), &summaries); err != nil {
			t.Fatalf("stdout is not a JSON array: %v\n%s", err, stdout)
		}
		if len(summaries) != 1 || summaries[0].ID != "20261122-153000-a3f1" {
			t.Errorf("summaries = %+v, want the one session", summaries)
		}
	})
}

func TestTheSessionsCommandUsageErrorsExitTwo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	for _, args := range [][]string{
		{"sessions", "no-such-command"},
		{"sessions", "archive"},
		{"sessions", "search"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, _, stderr := runMainOutput(t, args...)
			if code != 2 {
				t.Fatalf("the exit code = %d, want 2 (stderr %q)", code, stderr)
			}
			if !strings.Contains(stderr, "usage") {
				t.Errorf("stderr = %q, want a usage error", stderr)
			}
		})
	}
}

func TestTheSessionsFlagsOnlyApplyToTheSessionsCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "--all alone", args: []string{"--all"}, wantErr: "--all is only for the sessions command"},
		{name: "--json alone", args: []string{"--json"}, wantErr: "--json is only for the sessions, stats and doctor commands"},
		{name: "--all with --print", args: []string{"--all", "--print", "hi"}, wantErr: "--all is only for the sessions command"},
		{name: "--format with sessions", args: []string{"--format", "json", "sessions"}, wantErr: "--format is only for --print"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runMainOutput(t, tc.args...)
			if code != 2 {
				t.Fatalf("the exit code = %d, want 2 (stderr %q)", code, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
		})
	}
}

// TestTheForkFlagRoutesToTheSessionPath checks that a lone --fork reaches
// the session path and fails on the configuration probe, not on flag
// parsing or on a missing source session.
func TestTheForkFlagRoutesToTheSessionPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	code, _, stderr := runMainOutput(t, "--fork", "--profile", "../escape", "--print", "hi")
	if code != 1 {
		t.Fatalf("the exit code = %d, want 1 (stderr %q)", code, stderr)
	}
	if !strings.Contains(stderr, "invalid profile name") {
		t.Errorf("stderr = %q, want the configuration probe to refuse the profile first", stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".benett", "sessions")); !os.IsNotExist(err) {
		t.Errorf("a bare --fork touched the sessions directory before the probe (err = %v)", err)
	}

	t.Run("named source with a bad profile leaves the source alone", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("BENNETT_PROFILE", "")
		seedMainSession(t, home, "20261122-153000-a3f1", "the task")

		code, _, stderr := runMainOutput(t, "--fork", "20261122-153000-a3f1", "--profile", "../escape", "--print", "hi")
		if code != 1 {
			t.Fatalf("the exit code = %d, want 1 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stderr, "invalid profile name") {
			t.Errorf("stderr = %q, want the configuration probe to refuse the profile first", stderr)
		}
		entries, err := os.ReadDir(filepath.Join(home, ".benett", "sessions"))
		if err != nil {
			t.Fatal(err)
		}
		var transcripts int
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".jsonl") {
				transcripts++
			}
		}
		if transcripts != 1 {
			t.Errorf("transcripts = %d, want only the source: no fork before the probe", transcripts)
		}
	})
}

// TestTheForkAndResumeFlagsAreMutuallyExclusive checks the command line
// refusal: the two flags name competing sources of the conversation.
func TestTheForkAndResumeFlagsAreMutuallyExclusive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	for _, args := range [][]string{
		{"--fork", "20261122-153000-a3f1", "--resume", "20261122-153001-b2c2"},
		{"--resume", "--fork"},
		{"--fork=20261122-153000-a3f1", "--resume=20261122-153001-b2c2"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, _, stderr := runMainOutput(t, args...)
			if code != 2 {
				t.Fatalf("the exit code = %d, want 2 (stderr %q)", code, stderr)
			}
			for _, want := range []string{"--fork", "--resume"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr = %q, want it to name %s", stderr, want)
				}
			}
		})
	}
}

// TestPrintSessionsStaysATask checks that --print "sessions list" is a task
// for the model and not the subcommand.
//
// The run stops at the bad profile before any model call: a wrong route
// would treat the text as the subcommand, ignore the profile and exit 0.
func TestPrintSessionsStaysATask(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	code, stdout, stderr := runMainOutput(t, "--print", "sessions list", "--profile", "../escape")
	if code != 1 {
		t.Fatalf("the exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "invalid profile name") {
		t.Errorf("stderr = %q, want the profile refusal of the session path", stderr)
	}
}
