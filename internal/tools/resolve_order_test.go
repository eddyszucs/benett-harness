package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// TestReadFileResolvesDotDotAfterALinkInFilesystemOrder checks that the read
// tools do not clean ".." lexically before opening a path: after a symlink or
// junction the filesystem resolves ".." against the target, and permission
// checks resolve the same way.
func TestReadFileResolvesDotDotAfterALinkInFilesystemOrder(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	deep := filepath.Join(root, "deep", "dir", "dir")
	for _, dir := range []string{
		work,
		deep,
		filepath.Join(root, "deep", ".ssh"),
		filepath.Join(root, ".ssh"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "deep", ".ssh", "id_rsa"), []byte("ordinary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".ssh", "id_rsa"), []byte("canary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(work, "a"), deep); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	path := "a/../../.ssh/id_rsa"
	out, err := NewReadFile(WithWorkDir(work)).Run(context.Background(), map[string]any{"path": path})
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if strings.Contains(out, "canary") {
		t.Errorf("read_file opened the lexically cleaned canary:\n%s", out)
	}
	if !strings.Contains(out, "ordinary") {
		t.Errorf("read_file did not open the filesystem-order target:\n%s", out)
	}
}

// TestReadFileResolvesAbsoluteDotDotAfterALinkInFilesystemOrder checks the
// same agreement for an absolute path: Win32 collapses ".." lexically for
// absolute paths too, so the tool must pre-resolve them through the shared
// resolver like the permission layer does.
func TestReadFileResolvesAbsoluteDotDotAfterALinkInFilesystemOrder(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	deep := filepath.Join(root, "deep", "dir", "dir")
	for _, dir := range []string{
		work,
		deep,
		filepath.Join(root, "deep", ".ssh"),
		filepath.Join(root, ".ssh"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "deep", ".ssh", "id_rsa"), []byte("ordinary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".ssh", "id_rsa"), []byte("canary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(work, "a"), deep); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	sep := string(filepath.Separator)
	absolute := work + sep + "a" + sep + ".." + sep + ".." + sep + ".ssh" + sep + "id_rsa"
	out, err := NewReadFile(WithWorkDir(work)).Run(context.Background(), map[string]any{"path": absolute})
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if strings.Contains(out, "canary") {
		t.Errorf("read_file opened the lexically collapsed canary:\n%s", out)
	}
	if !strings.Contains(out, "ordinary") {
		t.Errorf("read_file did not open the filesystem-order target:\n%s", out)
	}
}

// TestGrepResolvesDotDotInTheRootBeforeWalking checks that a walker root
// containing ".." is canonical before filepath.WalkDir joins children onto
// it, so the walk searches the directory the filesystem-order root names.
func TestGrepResolvesDotDotInTheRootBeforeWalking(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	elsewhere := filepath.Join(root, "elsewhere")
	for _, dir := range []string{
		work,
		filepath.Join(elsewhere, "dir"),
		filepath.Join(elsewhere, "vault"),
		filepath.Join(work, "vault"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(elsewhere, "vault", "real.txt"), []byte("MARKER-REAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "vault", "lex.txt"), []byte("MARKER-LEXICAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(work, "link"), filepath.Join(elsewhere, "dir")); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	out, err := NewGrep(WithWorkDir(work)).Run(context.Background(), map[string]any{
		"pattern":     "MARKER",
		"path":        "link/../vault",
		"output_mode": "content",
	})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.Contains(out, "MARKER-REAL") {
		t.Errorf("grep did not search the filesystem-order root:\n%s", out)
	}
	if strings.Contains(out, "MARKER-LEXICAL") {
		t.Errorf("grep searched the lexically cleaned root:\n%s", out)
	}
}

// TestLiteralAllDotsDirectoryIsPreserved checks that a literal "..." directory
// created through the extended-length path is traversed literally by the
// resolver and the read tool, and that a .ssh inside it is not the sensitive
// home .ssh.
func TestLiteralAllDotsDirectoryIsPreserved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("literal all-dot directory creation through an extended path is Windows-only")
	}
	work := t.TempDir()
	sep := string(filepath.Separator)
	extWork := `\\?\` + work
	extDots := extWork + sep + "..."
	if err := os.Mkdir(extDots, 0o755); err != nil {
		t.Skipf("cannot create a literal all-dot directory: %v", err)
	}
	if err := os.Mkdir(extDots+sep+".ssh", 0o755); err != nil {
		t.Skipf("cannot create a literal all-dot .ssh directory: %v", err)
	}
	if err := os.WriteFile(extDots+sep+"file.txt", []byte("literal-dots\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extDots+sep+".ssh"+sep+"id_rsa", []byte("literal-ssh\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	litDir := work + sep + "..."
	litFile := litDir + sep + "file.txt"
	got, err := resolver.Resolve(litFile)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != litFile {
		t.Errorf("Resolve(%q) = %q, want the literal path", litFile, got)
	}

	out, err := NewReadFile(WithWorkDir(work)).Run(context.Background(), map[string]any{"path": litFile})
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if !strings.Contains(out, "literal-dots") {
		t.Errorf("read_file did not read the literal all-dot directory file:\n%s", out)
	}

	home := t.TempDir()
	p := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:           permission.ModeDefault,
		WorkDir:        work,
		Workspace:      resolver,
		SensitivePaths: []string{filepath.Join(home, ".ssh")},
	})
	literalSSH := litDir + sep + ".ssh" + sep + "id_rsa"
	if p.SensitiveReadPath(literalSSH) {
		t.Errorf("SensitiveReadPath(%q) = true, want false (the .ssh is inside the literal ... directory)", literalSSH)
	}
}

// TestFinalComponentAliasAgreementWithPermission checks that a final path
// component carrying a Windows alias (trailing dot or space, or an alternate
// data stream) is denied as sensitive by the policy and, when the user allows
// it, read by the tool through the resolver-resolved path.
func TestFinalComponentAliasAgreementWithPermission(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("final trailing dot/space and ADS aliases are Windows-only")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	secretDir := filepath.Join(root, "secret")
	for _, dir := range []string{work, secretDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(secretDir, ".netrc"), []byte("NETRC-MARKER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(work, "secret"), secretDir); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	basePolicy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:           permission.ModeDefault,
		WorkDir:        work,
		Workspace:      resolver,
		SensitivePaths: []string{secretDir},
	})
	allowedPolicy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:           permission.ModeDefault,
		WorkDir:        work,
		Workspace:      resolver,
		SensitivePaths: []string{secretDir},
		SensitiveAllow: []string{secretDir},
	})
	sep := string(filepath.Separator)
	for _, suffix := range []string{".netrc.", ".netrc ", ".netrc::$DATA"} {
		t.Run(suffix, func(t *testing.T) {
			path := "secret" + sep + suffix
			if !basePolicy.SensitiveReadPath(path) {
				t.Errorf("SensitiveReadPath(%q) = false, want true", path)
			}
			got, reason, err := basePolicy.DecideWithReason(context.Background(), permission.ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": path},
			})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != permission.Deny || reason != "sensitive path" {
				t.Errorf("Decide(%q) = %v (%q), want Deny %q", path, got, reason, "sensitive path")
			}

			if allowedPolicy.SensitiveReadPath(path) {
				t.Errorf("SensitiveReadPath(%q) = true with an explicit allow, want false", path)
			}
			got, reason, err = allowedPolicy.DecideWithReason(context.Background(), permission.ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": path},
			})
			if err != nil {
				t.Fatalf("DecideWithReason allowed: %v", err)
			}
			if got != permission.Allow {
				t.Errorf("Decide(%q) with an allow = %v (%q), want Allow", path, got, reason)
			}
			out, err := NewReadFile(WithWorkDir(work)).Run(context.Background(), map[string]any{"path": path})
			if err != nil {
				t.Fatalf("read_file(%q): %v", path, err)
			}
			if !strings.Contains(out, "NETRC-MARKER") {
				t.Errorf("read_file(%q) did not read the allowed sensitive target:\n%s", path, out)
			}
		})
	}
}

// TestReadFileResolvesAbsoluteDotDotWithNoWorkDir checks that an absolute
// path with a ".." component is resolved through a resolver built from its
// volume root when the tool has no working directory.
func TestReadFileResolvesAbsoluteDotDotWithNoWorkDir(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	elsewhere := filepath.Join(root, "elsewhere")
	for _, dir := range []string{
		work,
		filepath.Join(elsewhere, "dir"),
		filepath.Join(elsewhere, "vault"),
		filepath.Join(work, "vault"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(elsewhere, "vault", "real.txt"), []byte("MARKER-REAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "vault", "real.txt"), []byte("MARKER-LEXICAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(work, "link"), filepath.Join(elsewhere, "dir")); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	sep := string(filepath.Separator)
	absolute := work + sep + "link" + sep + ".." + sep + "vault" + sep + "real.txt"
	out, err := NewReadFile().Run(context.Background(), map[string]any{"path": absolute})
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if !strings.Contains(out, "MARKER-REAL") {
		t.Errorf("read_file did not resolve from the volume root:\n%s", out)
	}
	if strings.Contains(out, "MARKER-LEXICAL") {
		t.Errorf("read_file read the lexically collapsed path:\n%s", out)
	}
}

// TestNeedsResolverResolution checks the trigger of the resolver
// pre-resolution in resolveIn.
func TestNeedsResolverResolution(t *testing.T) {
	base := t.TempDir()
	volume := filepath.VolumeName(base)
	sep := string(filepath.Separator)
	rootedDrive := volume + sep + "foo"
	extendedDrive := `\\?\` + rootedDrive
	driveRelative := "C:foo"
	driveDotDot := "C:.."
	cases := []struct {
		name        string
		path        string
		want        bool
		windowsOnly bool
	}{
		{name: "dot dot", path: "..", want: true},
		{name: "dot dot trailing space", path: ".. ", want: true},
		{name: "middle dot dot", path: "a/../b", want: true},
		{name: "plain relative", path: "a/b", want: false},
		{name: "trailing slash", path: "a/", want: false},
		{name: "plain dot", path: "./file", want: false},
		{name: "double separator", path: "a//b", want: false},
		{name: "all dots", path: "...", want: true, windowsOnly: true},
		{name: "dot space dot", path: ". .", want: true, windowsOnly: true},
		{name: "drive relative", path: "C:..", want: true, windowsOnly: true},
		{name: "drive relative name", path: driveRelative, want: true, windowsOnly: true},
		{name: "drive relative dot dot", path: driveDotDot, want: true, windowsOnly: true},
		{name: "rooted drive", path: rootedDrive, want: false, windowsOnly: true},
		{name: "extended drive", path: extendedDrive, want: false, windowsOnly: true},
		{name: "intermediate all dots", path: "a/.../b", want: true, windowsOnly: true},
		{name: "intermediate dot dot trailing space", path: "a/.. /b", want: true},
		{name: "intermediate trailing dot", path: "a/.ssh./b", want: true, windowsOnly: true},
		{name: "intermediate trailing space", path: "a/.ssh /b", want: true, windowsOnly: true},
		{name: "final alternate data stream", path: "a/file:stream", want: true, windowsOnly: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if tc.windowsOnly && runtime.GOOS != "windows" {
				want = false
			}
			if got := needsResolverResolution(tc.path); got != want {
				t.Errorf("needsResolverResolution(%q) = %v, want %v", tc.path, got, want)
			}
		})
	}
}
