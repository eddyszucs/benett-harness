package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestMain lets the Linux integration tests run the hidden launcher through
// the test binary: Wrap rewrites the command to this executable with the
// __sandbox subcommand, and Main handles it exactly as cmd/benett does.
func TestMain(m *testing.M) {
	if Main(os.Args) {
		return
	}
	os.Exit(m.Run())
}

func TestParseLevel(t *testing.T) {
	tests := []struct {
		in      string
		want    Level
		wantErr bool
	}{
		{in: "read-only", want: LevelReadOnly},
		{in: "readonly", want: LevelReadOnly},
		{in: "workspace-write", want: LevelWorkspaceWrite},
		{in: "full", want: LevelFull},
		{in: "", wantErr: true},
		{in: "readonly ", wantErr: true},
		{in: "nonsense", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseLevel(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseLevel(%q) = %q, want an error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseLevel(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("ParseLevel(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// sandboxScratch creates a throwaway base directory and points the temp
// directory at a subdirectory of it, so the writable set is deterministic on
// every platform.
func sandboxScratch(t *testing.T) (base, sysTemp string) {
	t.Helper()
	base = t.TempDir()
	sysTemp = filepath.Join(base, "systmp")
	if err := os.MkdirAll(sysTemp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", sysTemp)
	t.Setenv("TMP", sysTemp)
	t.Setenv("TEMP", sysTemp)
	return base, sysTemp
}

func TestResolveWorkspaceWriteWritableSet(t *testing.T) {
	base, _ := sandboxScratch(t)
	gocache := filepath.Join(base, "gocache")
	t.Setenv("GOCACHE", gocache)

	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(base, "extra")

	sb, err := Resolve(Config{
		Level:    LevelWorkspaceWrite,
		Writable: []string{"rel", extra, "rel", workDir, "."},
	}, workDir)
	if err != nil {
		if runtime.GOOS == "linux" {
			t.Skipf("Landlock sandbox unavailable on this kernel: %v", err)
		}
		t.Fatalf("Resolve: %v", err)
	}

	want := []string{
		filepath.Clean(os.TempDir()),
		workDir,
		filepath.Join(workDir, "rel"),
		extra,
		gocache,
	}
	if len(sb.Writable) != len(want) {
		t.Fatalf("Writable = %v, want %v", sb.Writable, want)
	}
	for _, path := range want {
		if !slices.Contains(sb.Writable, path) {
			t.Errorf("Writable = %v, missing %q", sb.Writable, path)
		}
	}
}

func TestResolveReadOnlyWritableSetIsTempOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows sandbox cannot enforce the read-only level")
	}
	base, _ := sandboxScratch(t)
	t.Setenv("GOCACHE", filepath.Join(base, "gocache"))
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	sb, err := Resolve(Config{
		Level:    LevelReadOnly,
		Writable: []string{filepath.Join(base, "extra")},
	}, workDir)
	if err != nil {
		if runtime.GOOS == "linux" {
			t.Skipf("Landlock sandbox unavailable on this kernel: %v", err)
		}
		t.Fatalf("Resolve: %v", err)
	}
	want := filepath.Clean(os.TempDir())
	if len(sb.Writable) != 1 || sb.Writable[0] != want {
		t.Errorf("Writable = %v, want only the temp directory %q", sb.Writable, want)
	}
}

func TestResolveFullIsNoOp(t *testing.T) {
	workDir := t.TempDir()
	sb, err := Resolve(Config{Level: LevelFull, Network: false}, workDir)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if sb.Level != LevelFull {
		t.Errorf("level = %q, want full", sb.Level)
	}
	if got := sb.Capability(); got != "none (full)" {
		t.Errorf("Capability = %q, want none (full)", got)
	}
	cmd := exec.Command("true")
	before := cmd.Path
	if err := sb.Wrap(cmd); err != nil {
		t.Fatalf("Wrap at full: %v", err)
	}
	if cmd.Path != before {
		t.Errorf("Wrap at full changed the command path to %q", cmd.Path)
	}
	sb.Release(cmd)
}

func TestResolveRejectsInvalidRequests(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		cfg     Config
		workDir string
		want    string
	}{
		{
			name:    "unknown level",
			cfg:     Config{Level: "wide-open"},
			workDir: workDir,
			want:    "unknown sandbox level",
		},
		{
			name:    "empty workdir",
			cfg:     Config{Level: LevelFull},
			workDir: "  ",
			want:    "working directory is empty",
		},
		{
			name:    "missing workdir",
			cfg:     Config{Level: LevelFull},
			workDir: filepath.Join(base, "nope"),
			want:    "working directory",
		},
		{
			name:    "workdir is a file",
			cfg:     Config{Level: LevelFull},
			workDir: file,
			want:    "not a directory",
		},
		{
			name:    "newline in writable",
			cfg:     Config{Level: LevelFull, Writable: []string{"bad\npath"}},
			workDir: workDir,
			want:    "control character",
		},
		{
			name:    "empty writable",
			cfg:     Config{Level: LevelFull, Writable: []string{""}},
			workDir: workDir,
			want:    "writable path is empty",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Resolve(tt.cfg, tt.workDir)
			if err == nil {
				t.Fatalf("Resolve(%+v, %q) returned no error, want %q", tt.cfg, tt.workDir, tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestNilSandboxIsANoOp(t *testing.T) {
	var sb *Sandbox
	cmd := exec.Command("true")
	if err := sb.Wrap(cmd); err != nil {
		t.Errorf("Wrap on a nil sandbox: %v", err)
	}
	sb.Release(cmd)
	if got := sb.Capability(); got != "none (full)" {
		t.Errorf("Capability on a nil sandbox = %q, want none (full)", got)
	}
}
