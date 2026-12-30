package permission

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// TestShellRedirectTargetsAreWriteScope checks that an output redirection
// makes a shell command a write of its target, whatever prefix rule
// approves the command itself: a redirect inside the working directory
// stays approved by the rule, a redirect outside prompts (no rule can
// pre-approve it), and a redirect into a protected tree is denied.
func TestShellRedirectTargetsAreWriteScope(t *testing.T) {
	work := t.TempDir()
	outside := t.TempDir()
	configDir := t.TempDir()

	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	inside := filepath.Join(work, "notes.txt")
	outsideFile := filepath.Join(outside, "evil.txt")
	protectedGit := filepath.Join(work, ".git", "config")
	protectedConfig := filepath.Join(configDir, "config.json")

	tests := []struct {
		name    string
		mode    Mode
		command string
		want    Decision
		reason  string
	}{
		{
			name:    "redirect inside the working directory stays allowed by the prefix rule",
			mode:    ModeDefault,
			command: "echo hi > " + inside,
			want:    Allow,
		},
		{
			name:    "attached redirect inside the working directory stays allowed",
			mode:    ModeDefault,
			command: "echo hi>" + inside,
			want:    Allow,
		},
		{
			name:    "quoted redirect inside the working directory stays allowed",
			mode:    ModeDefault,
			command: `echo hi > "` + inside + `"`,
			want:    Allow,
		},
		{
			name:    "redirect outside the working directory prompts despite the prefix rule",
			mode:    ModeDefault,
			command: "echo hi > " + outsideFile,
			want:    Prompt,
			reason:  ReasonShellRedirect,
		},
		{
			name:    "append redirect outside the working directory prompts",
			mode:    ModeDefault,
			command: "echo hi >> " + outsideFile,
			want:    Prompt,
			reason:  ReasonShellRedirect,
		},
		{
			name:    "fd redirect outside the working directory prompts",
			mode:    ModeDefault,
			command: "echo hi 2> " + outsideFile,
			want:    Prompt,
			reason:  ReasonShellRedirect,
		},
		{
			name:    "redirect into .git is denied despite the prefix rule",
			mode:    ModeDefault,
			command: "echo hi > " + protectedGit,
			want:    Deny,
			reason:  ReasonShellRedirectProtected,
		},
		{
			name:    "redirect into the config directory is denied despite the prefix rule",
			mode:    ModeDefault,
			command: "echo hi > " + protectedConfig,
			want:    Deny,
			reason:  ReasonShellRedirectProtected,
		},
		// The /dev/null sink case lives in
		// TestSinkDevicesArePlatformSpecific: it is a sink only where
		// the platform has the device.
		{
			name:    "a handle duplication stays allowed",
			mode:    ModeDefault,
			command: "echo hi 2>&1",
			want:    Allow,
		},
		{
			// The target word concatenates an expansion with literal
			// text, so the scanner cannot classify the command and
			// the substitution guard prompts it.
			name:    "an unexpanded redirect target prompts",
			mode:    ModeDefault,
			command: "echo hi > $HOME/evil.txt",
			want:    Prompt,
			reason:  ReasonShellSubstitution,
		},
		{
			name:    "a tilde redirect target prompts",
			mode:    ModeDefault,
			command: "echo hi > ~/evil.txt",
			want:    Prompt,
			reason:  ReasonShellRedirect,
		},
		{
			name:    "bypass still allows an outside redirect",
			mode:    ModeBypass,
			command: "echo hi > " + outsideFile,
			want:    Allow,
		},
		{
			name:    "bypass still denies a redirect into .git",
			mode:    ModeBypass,
			command: "echo hi > " + protectedGit,
			want:    Deny,
			reason:  ReasonShellRedirectProtected,
		},
		{
			name:    "a compound command with one outside redirect prompts",
			mode:    ModeDefault,
			command: "echo hi > " + inside + " && echo bye > " + outsideFile,
			want:    Prompt,
			reason:  ReasonShellRedirect,
		},
		{
			name:    "a chained attached redirect into .git is denied",
			mode:    ModeDefault,
			command: "echo hi > x>" + protectedGit,
			want:    Deny,
			reason:  ReasonShellRedirectProtected,
		},
		{
			name:    "a chained attached redirect outside prompts",
			mode:    ModeDefault,
			command: "echo hi > x>" + outsideFile,
			want:    Prompt,
			reason:  ReasonShellRedirect,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{
				Tables:         derivedTestTables,
				Mode:           tc.mode,
				WorkDir:        work,
				Workspace:      resolver,
				SensitivePaths: []string{configDir},
				Lists: []Allowlist{
					{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}},
				},
			})

			got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
				Name: "shell",
				Args: map[string]any{"command": tc.command},
			})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != tc.want {
				t.Errorf("Decide(%q) = %v (reason %q), want %v", tc.command, got, reason, tc.want)
			}
			if tc.reason != "" && !strings.Contains(reason, tc.reason) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.reason)
			}
		})
	}
}

// TestShellRedirectSinkAndContinuationTraps checks that look-alike
// sinks and line continuations cannot smuggle a target past the
// guard: only a clean /dev/fd/<number> is a sink, a continued line
// joins before tokenization, and a substitution does not leak quote
// state onto the operator after it.
func TestShellRedirectSinkAndContinuationTraps(t *testing.T) {
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "evil.txt")
	protectedGit := filepath.Join(work, ".git", "config")
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	newPolicy := func() *Policy {
		return NewPolicy(PolicyOptions{
			Tables:    derivedTestTables,
			Mode:      ModeDefault,
			WorkDir:   work,
			Workspace: resolver,
			Lists:     []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
	}
	decide := func(command string) Decision {
		got, _, err := newPolicy().DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": command}})
		if err != nil {
			t.Fatalf("DecideWithReason: %v", err)
		}
		return got
	}

	// /dev/fd/<digits> is a descriptor, not a path: still a sink where
	// the platform has /dev (POSIX only; on Windows it is a rooted
	// path outside the workdir and must prompt).
	if runtime.GOOS != "windows" {
		if got := decide("echo hi > /dev/fd/3"); got != Allow {
			t.Errorf("a clean /dev/fd/3 redirect = %v, want Allow", got)
		}
	}
	for _, tc := range []struct {
		name    string
		command string
		want    Decision
	}{
		{"fd traversal is no sink", "echo hi > /dev/fd/../../evil.txt", Prompt},
		{"fd with expansion is no sink", "echo hi > /dev/fd/$X", Prompt},
		{"substitution quote leak outside", `echo "$(echo '"')">` + outside, Prompt},
		{"substitution quote leak protected", `echo "$(echo '"')">` + protectedGit, Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decide(tc.command); got != tc.want {
				t.Errorf("Decide(%q) = %v, want %v", tc.command, got, tc.want)
			}
		})
	}

	if runtime.GOOS == "windows" {
		for _, tc := range []struct {
			name    string
			command string
			want    Decision
		}{
			{"caret continuation joins the target", "echo hi >^\n" + outside, Prompt},
			{"caret continuation joins a protected target", "echo hi >^\n" + protectedGit, Deny},
			{"delayed expansion target is uncertain", "echo hi > !TEMP!evil.txt", Prompt},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := decide(tc.command); got != tc.want {
					t.Errorf("Decide(%q) = %v, want %v", tc.command, got, tc.want)
				}
			})
		}
	} else {
		for _, tc := range []struct {
			name    string
			command string
			want    Decision
		}{
			{"backslash continuation joins the target", "echo hi >\\\n" + outside, Prompt},
			{"backslash continuation joins a protected target", "echo hi >\\\n" + protectedGit, Deny},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := decide(tc.command); got != tc.want {
					t.Errorf("Decide(%q) = %v, want %v", tc.command, got, tc.want)
				}
			})
		}
	}
}

// TestShellRedirectQuotedProcessSubstitution checks that a process
// substitution spelling inside double quotes is ordinary quoted text:
// the redirection after the closing quote is real.
func TestShellRedirectQuotedProcessSubstitution(t *testing.T) {
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "evil.txt")
	protectedGit := filepath.Join(work, ".git", "config")
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{
		Tables:    derivedTestTables,
		Mode:      ModeDefault,
		WorkDir:   work,
		Workspace: resolver,
		Lists:     []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
	})
	for _, tc := range []struct {
		name    string
		command string
		want    Decision
	}{
		{"quoted process substitution then outside redirect", `echo "a >(b">` + outside, Prompt},
		{"quoted process substitution then protected redirect", `echo "a >(b">` + protectedGit, Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := p.DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": tc.command}})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != tc.want {
				t.Errorf("Decide(%q) = %v, want %v", tc.command, got, tc.want)
			}
		})
	}
}

// TestShellRedirectCommentInSubstitution checks that a comment inside
// a substitution does not swallow the closing paren (and the real
// redirection after it) in the guard's scan. POSIX only: cmd.exe has
// no comments and no substitutions.
func TestShellRedirectCommentInSubstitution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX comment and substitution forms")
	}
	work := t.TempDir()
	protectedGit := filepath.Join(work, ".git", "config")
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{
		Tables:    derivedTestTables,
		Mode:      ModeDefault,
		WorkDir:   work,
		Workspace: resolver,
		Lists:     []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
	})
	command := "echo $(echo hi # \"\n)>" + protectedGit
	got, reason, err := p.DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": command}})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny {
		t.Errorf("Decide(%q) = %v (reason %q), want Deny for the protected redirect after the substitution", command, got, reason)
	}
}

// TestShellRedirectCmdLiteralSubstitution checks that under cmd.exe a
// `$(` inside single quotes is literal text (cmd.exe has no
// substitutions and no single quoting), so the redirection after it
// is real. Windows only.
func TestShellRedirectCmdLiteralSubstitution(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd.exe literal substitution forms")
	}
	work := t.TempDir()
	protectedGit := filepath.Join(work, ".git", "config")
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{
		Tables:    derivedTestTables,
		Mode:      ModeDefault,
		WorkDir:   work,
		Workspace: resolver,
		Lists:     []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
	})
	command := "echo '$(x'>" + protectedGit
	got, reason, err := p.DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": command}})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny {
		t.Errorf("Decide(%q) = %v (reason %q), want Deny", command, got, reason)
	}
}

// TestShellRedirectAfterHeredoc checks that a heredoc body (here a
// lone quote on its own line) cannot desync the scan: the real
// redirection after the delimiter is still seen. POSIX only.
func TestShellRedirectAfterHeredoc(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX heredoc forms")
	}
	work := t.TempDir()
	protectedGit := filepath.Join(work, ".git", "config")
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{
		Tables:    derivedTestTables,
		Mode:      ModeDefault,
		WorkDir:   work,
		Workspace: resolver,
		Lists:     []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}, {Tool: "shell", Pattern: "cat:*"}}}},
	})
	for _, tc := range []struct {
		name    string
		command string
		want    Decision
	}{
		{"heredoc quote body then protected redirect", "cat <<EOF\n\"\nEOF\necho pwned >" + protectedGit, Deny},
		{"continued heredoc delimiter then protected redirect", "cat <<EO" + string('\\') + "\nF\n\"\nEOF\necho pwned >" + protectedGit, Deny},
		{"comment after closing paren in substitution", "echo $( (echo hi)# \"\n)>" + protectedGit, Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, reason, err := p.DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": tc.command}})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != tc.want {
				t.Errorf("Decide(%q) = %v (reason %q), want %v", tc.command, got, reason, tc.want)
			}
		})
	}
}

// TestHeredocBodyIsConsumedByScanner checks at the scanner level
// (POSIX style on any host) that a heredoc body is not scanned as
// command text: its quote cannot desync the line after the delimiter.
func TestHeredocBodyIsConsumedByScanner(t *testing.T) {
	scan := scanShell("cat <<EOF\n\"\nEOF\necho pwned >/tmp/x", false)
	var texts []string
	for _, segment := range scan.Segments {
		texts = append(texts, segment.Text)
	}
	if len(texts) != 2 || texts[0] != "cat <<EOF" || texts[1] != "echo pwned >/tmp/x" {
		t.Errorf("segments = %q, want exactly the cat command and the echo command", texts)
	}

	// A line continuation inside the delimiter word joins it (EO\F is
	// EOF) before tokenization.
	continued := scanShell("cat <<EO"+string('\\')+"\nF\n\"\nEOF\necho pwned >/tmp/x", false)
	var continuedTexts []string
	for _, segment := range continued.Segments {
		continuedTexts = append(continuedTexts, segment.Text)
	}
	if len(continuedTexts) != 2 || continuedTexts[1] != "echo pwned >/tmp/x" {
		t.Errorf("continued-delimiter segments = %q, want the cat command and the echo command", continuedTexts)
	}

	// An escaped quote inside a double-quoted delimiter is part of
	// the delimiter, not its end.
	escaped := scanShell("cat <<\"E\\\"F\"\n\"\nE\"F\necho pwned >/tmp/x", false)
	var escapedTexts []string
	for _, segment := range escaped.Segments {
		escapedTexts = append(escapedTexts, segment.Text)
	}
	if len(escapedTexts) != 2 || escapedTexts[1] != "echo pwned >/tmp/x" {
		t.Errorf("escaped-delimiter segments = %q, want the cat command and the echo command", escapedTexts)
	}
}

// TestShellRedirectNestedSubstitution checks that a redirection
// attached right after a nested substitution is still seen: skipping
// the inner span must not consume the outer closing paren.
func TestShellRedirectNestedSubstitution(t *testing.T) {
	work := t.TempDir()
	protectedGit := filepath.Join(work, ".git", "config")
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{
		Tables:    derivedTestTables,
		Mode:      ModeDefault,
		WorkDir:   work,
		Workspace: resolver,
		Lists:     []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
	})
	command := "echo $(echo $(true))>" + protectedGit
	got, reason, err := p.DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": command}})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny {
		t.Errorf("Decide(%q) = %v (reason %q), want Deny", command, got, reason)
	}
}

// TestSinkDevicesArePlatformSpecific checks that the device sinks are
// sinks only on the platform that has them: cmd.exe reads /dev/null
// as a path on the current drive (outside the area), and POSIX reads
// a bare nul as an ordinary relative file name.
func TestSinkDevicesArePlatformSpecific(t *testing.T) {
	work := t.TempDir()
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	newPolicy := func() *Policy {
		return NewPolicy(PolicyOptions{
			Tables:    derivedTestTables,
			Mode:      ModeDefault,
			WorkDir:   work,
			Workspace: resolver,
			Lists:     []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
	}

	if runtime.GOOS == "windows" {
		cmd := "echo hi > /dev/null"
		got, _, err := newPolicy().DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": cmd}})
		if err != nil {
			t.Fatalf("DecideWithReason: %v", err)
		}
		if got != Prompt {
			t.Errorf("Decide(%q) on Windows = %v, want Prompt (no /dev/null device there)", cmd, got)
		}
	} else {
		for _, tc := range []struct {
			command string
			want    Decision
		}{
			{"echo hi > nul", Allow},
			{"echo hi 2> /dev/null", Allow},
		} {
			got, _, err := newPolicy().DecideWithReason(context.Background(), ToolCall{Name: "shell", Args: map[string]any{"command": tc.command}})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != tc.want {
				t.Errorf("Decide(%q) on POSIX = %v, want %v", tc.command, got, tc.want)
			}
		}
	}
}

// TestShellRedirectLeadingEscapes checks that an escape at the very
// start of a word survives into the word source the extractor scans:
// a doubled escape followed by a real redirection is still a
// redirection, and a singly escaped `>` or quote is not.
func TestShellRedirectLeadingEscapes(t *testing.T) {
	work := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "evil.txt")
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	var tests []struct {
		name    string
		command string
		want    Decision
	}
	if runtime.GOOS == "windows" {
		// cmd.exe: ^^ is a literal caret, then > redirects.
		tests = append(tests,
			struct {
				name    string
				command string
				want    Decision
			}{"doubled caret then redirect", "echo ^^>" + outsideFile, Prompt},
			struct {
				name    string
				command string
				want    Decision
			}{"caret escaped quote does not open a quote", "echo ^\"x>" + outsideFile, Prompt},
		)
	} else {
		tests = append(tests,
			struct {
				name    string
				command string
				want    Decision
			}{"doubled backslash then redirect", `echo \\>` + outsideFile, Prompt},
			struct {
				name    string
				command string
				want    Decision
			}{"backslash escaped quote does not open a quote", `echo \"x>` + outsideFile, Prompt},
			struct {
				name    string
				command string
				want    Decision
			}{"singly escaped greater-than is no redirect", `echo \>x`, Allow},
		)
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{
				Tables:    derivedTestTables,
				Mode:      ModeDefault,
				WorkDir:   work,
				Workspace: resolver,
				Lists: []Allowlist{
					{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}},
				},
			})
			got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
				Name: "shell",
				Args: map[string]any{"command": tc.command},
			})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != tc.want {
				t.Errorf("Decide(%q) = %v (reason %q), want %v", tc.command, got, reason, tc.want)
			}
		})
	}
}
