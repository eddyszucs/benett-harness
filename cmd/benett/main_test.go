package main

import (
	"flag"
	"testing"
)

// testFlags holds the flags of the command and the flag set they live in.
type testFlags struct {
	fs     *flag.FlagSet
	resume *optionalString
	print  *optionalString
	model  *string
}

// newFlagSet returns the flag set of the command.
func newFlagSet() *testFlags {
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)

	f := &testFlags{fs: fs}
	f.resume = &optionalString{}
	f.print = &optionalString{}
	f.model = fs.String("model", "", "model to use")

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
			name:         "a lone dash is a task",
			args:         []string{"-"},
			wantFlags:    nil,
			wantPosition: []string{"-"},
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
