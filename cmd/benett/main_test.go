package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// testFlags holds the flags of the command and the flag set they live in.
type testFlags struct {
	fs      *flag.FlagSet
	resume  *optionalString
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
	f.print = &optionalString{}
	f.model = fs.String("model", "", "model to use")
	f.profile = fs.String("profile", "", "configuration profile to layer over the user config")
	fs.StringVar(f.profile, "p", "", "alias for --profile")
	f.format = fs.String("format", "text", "with --print, the output format: text or json")
	f.eager = fs.Bool("mcp-eager", false, "start the MCP servers at startup")

	fs.Var(f.resume, "resume", "resume a session by id")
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
