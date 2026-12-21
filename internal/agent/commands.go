package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/env"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/shell"
)

const (
	// shellBlockPrefix opens a shell block of a command body.
	shellBlockPrefix = "!`"

	// shellBlockTimeout is how long one shell block of a command may run.
	shellBlockTimeout = 30 * time.Second

	// shellBlockMaxOutput is how much output of one shell block is kept.
	shellBlockMaxOutput = 32 * 1024

	// shellBlockTruncated is appended to a shell block output that was cut.
	shellBlockTruncated = "\n… (shell output truncated)"

	// shellErrorOutputBytes caps the output quoted in the error of a shell
	// block that failed.
	shellErrorOutputBytes = 512
)

// ShellRunner runs one shell command line and returns its combined output.
//
// Expand takes the runner as a parameter so a test can inject a fake: the
// real one runs the platform shell, and a test of the expansion grammar and
// of the output cap needs neither a shell nor the platform.
type ShellRunner func(ctx context.Context, workDir, command string) (string, error)

// HasShellBlocks reports whether the body of a command runs a shell block.
//
// The permission layer asks before the body is expanded: the plan mode
// forbids a command that runs shell blocks, and it has to refuse before
// anything executes.
func HasShellBlocks(body string) bool {
	return strings.Contains(body, shellBlockPrefix)
}

// Expand expands the body of a command into the prompt of the turn.
//
// The expansion runs in two steps, and the order is part of the contract:
//
//  1. The shell blocks (“ !`command` “) run first, on the raw body. Each
//     block's current output replaces the block; the command line of the
//     block and its output are never subject to argument substitution.
//  2. The arguments are substituted into the text around the shell blocks:
//     $ARGUMENTS is everything after the command, $1..$9 are the words of
//     the arguments and $$ is a literal dollar sign.
//
// Shell blocks first is what keeps a substituted argument from becoming a
// shell block or a variable: an argument that holds a backtick stays
// literal text in the prompt, and nothing an argument says is executed. The
// cost is that the command line of a shell block does not see the
// arguments: it is written in the template as it is.
//
// A shell block that cannot run fails the expansion, and the prompt is not
// sent: a prompt that lost the output it was built around would lie to the
// model.
func Expand(ctx context.Context, workDir string, cmd commands.Command, args string) (string, error) {
	return expandWith(ctx, workDir, cmd, args, runShellBlock)
}

// expandWith is Expand with the runner of the shell blocks injected.
func expandWith(ctx context.Context, workDir string, cmd commands.Command, args string, run ShellRunner) (string, error) {
	words, err := splitArgs(args)
	if err != nil {
		return "", fmt.Errorf("command /%s: %w", cmd.Name, err)
	}

	var b strings.Builder
	rest := cmd.Body
	for {
		idx := strings.Index(rest, shellBlockPrefix)
		if idx < 0 {
			b.WriteString(substituteArgs(rest, args, words))
			break
		}

		b.WriteString(substituteArgs(rest[:idx], args, words))

		after := rest[idx+len(shellBlockPrefix):]
		end := strings.Index(after, "`")
		if end < 0 {
			return "", fmt.Errorf("command /%s: shell block %s%s has no closing backtick",
				cmd.Name, shellBlockPrefix, after)
		}
		commandLine := after[:end]

		output, err := run(ctx, workDir, commandLine)
		if err != nil {
			return "", fmt.Errorf("command /%s: shell block `%s` failed: %w", cmd.Name, commandLine, err)
		}
		// The output is tool output: a credential it carries is redacted
		// before it reaches the prompt, like the output of the shell tool.
		b.WriteString(strings.TrimRight(session.Redact(capShellOutput(output)), "\r\n"))

		rest = after[end+1:]
	}

	// The trailing newline of the file is not part of the prompt, the same
	// way the body of a skill is trimmed before it enters its block.
	return strings.TrimRight(b.String(), "\r\n"), nil
}

// splitArgs splits the arguments of a command into their words.
//
// The rules are small and stated: whitespace separates the words, single
// and double quotes hold a word together, and a backslash escapes the next
// character outside single quotes. A quote that is never closed is an error:
// the user wrote something the expansion cannot know the shape of.
func splitArgs(args string) ([]string, error) {
	var (
		words   []string
		word    strings.Builder
		inWord  bool
		quote   rune
		escaped bool
	)

	for _, r := range args {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
			inWord = true
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case quote == '"':
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				word.WriteRune(r)
			}
		case r == '\\':
			escaped = true
			inWord = true
		case r == '\'' || r == '"':
			quote = r
			inWord = true
		case unicode.IsSpace(r):
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}

	if escaped {
		word.WriteRune('\\')
	}
	if quote != 0 {
		return nil, fmt.Errorf("unmatched %c in the arguments", quote)
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// substituteArgs replaces the argument variables of a piece of template
// text.
//
// $ARGUMENTS is the raw arguments string, $1..$9 are the words of the
// arguments (a word that was not given is the empty string) and $$ is a
// literal dollar sign. Positional arguments are single-digit: $10 is "$1"
// followed by the character "0". Anything else that starts with a dollar
// sign is left as it is.
func substituteArgs(text, args string, words []string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] != '$' {
			b.WriteByte(text[i])
			i++
			continue
		}
		if i+1 >= len(text) {
			b.WriteByte('$')
			break
		}

		next := text[i+1]
		switch {
		case next == '$':
			b.WriteByte('$')
			i += 2
		case next >= '1' && next <= '9':
			n := int(next - '0')
			if n <= len(words) {
				b.WriteString(words[n-1])
			}
			i += 2
		case strings.HasPrefix(text[i:], "$ARGUMENTS") && !identByte(followingByte(text, i+len("$ARGUMENTS"))):
			b.WriteString(args)
			i += len("$ARGUMENTS")
		default:
			b.WriteByte('$')
			i++
		}
	}
	return b.String()
}

// followingByte returns the byte at index i, or 0 when the text ends there.
func followingByte(text string, i int) byte {
	if i < len(text) {
		return text[i]
	}
	return 0
}

// identByte reports whether a byte continues an identifier, so
// "$ARGUMENTSX" is not read as "$ARGUMENTS" followed by "X".
func identByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// capShellOutput cuts an oversized output of a shell block and announces
// the cut. The cut is on a rune boundary.
func capShellOutput(text string) string {
	if len(text) <= shellBlockMaxOutput {
		return text
	}
	cut := shellBlockMaxOutput
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + shellBlockTruncated
}

// runShellBlock runs one shell block of a command in the platform shell.
//
// The block runs in the working directory of the session. Its environment
// is the filtered one of the shell tool and the hooks: a command is code
// execution the user asked for, and it still does not inherit the
// credentials of the harness.
func runShellBlock(ctx context.Context, workDir, command string) (string, error) {
	return runShellBlockSandbox(ctx, workDir, command, nil)
}

// runShellBlockSandbox runs one shell block inside the sandbox of the
// session when there is one, mirroring the sandbox usage of the shell tool:
// the command is wrapped before it starts and released right after.
func runShellBlockSandbox(ctx context.Context, workDir, command string, sb *sandbox.Sandbox) (string, error) {
	cmd := shell.Command(command)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = env.Safe(nil, nil)

	out := limit.NewWriter(shellBlockMaxOutput)
	cmd.Stdout = out
	cmd.Stderr = out

	if sb != nil {
		if err := sb.Wrap(cmd); err != nil {
			return "", fmt.Errorf("sandbox: %w", err)
		}
	}
	if err := cmd.Start(); err != nil {
		if sb != nil {
			sb.Release(cmd)
		}
		return "", fmt.Errorf("start: %w", err)
	}
	if sb != nil {
		sb.Release(cmd)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	blockCtx, cancel := context.WithTimeout(ctx, shellBlockTimeout)
	defer cancel()

	select {
	case err := <-done:
		text := out.String()
		if out.Dropped() > 0 {
			// The cap of Expand normalizes the prefix and the marker.
			text += shellBlockTruncated
		}
		if err != nil {
			reason := err.Error()
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				reason = fmt.Sprintf("exit status %d", exitErr.ExitCode())
			}
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				reason += ": " + abbreviate(trimmed, shellErrorOutputBytes)
			}
			return "", errors.New(reason)
		}
		return text, nil

	case <-blockCtx.Done():
		shell.Kill(cmd)
		waitForShellKill(done)
		if ctx.Err() != nil {
			return "", fmt.Errorf("canceled: %w", ctx.Err())
		}
		return "", fmt.Errorf("timed out after %s", shellBlockTimeout)
	}
}

// waitForShellKill waits for a killed block to be reaped, but not forever:
// a grandchild that still holds the output pipe must not block the session.
func waitForShellKill(done <-chan error) {
	select {
	case err := <-done:
		// The block was killed, so its status says nothing useful here:
		// the caller reports the timeout or the cancellation.
		_ = err
	case <-time.After(2 * time.Second):
	}
}

// abbreviate cuts a text to a number of bytes, on a rune boundary.
func abbreviate(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
