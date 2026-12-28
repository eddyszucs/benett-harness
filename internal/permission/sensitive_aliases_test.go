package permission

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSensitiveReadPathRefusesWindowsAliases checks the Windows alias
// handling of the sensitive comparison layer: intermediate trailing dots are
// trimmed, final trailing dots and spaces and alternate data streams are
// stripped, while error: literal intermediate trailing spaces and ".. " stay
// literal (the probes show Win32 does not normalize them), and verbatim
// namespace paths keep their trailing dots.
func TestSensitiveReadPathRefusesWindowsAliases(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("trailing dot/space and ADS aliases are Windows-only")
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id_rsa"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("machine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        t.TempDir(),
		SensitivePaths: []string{filepath.Join(home, ".ssh"), filepath.Join(home, ".netrc")},
	})

	positivePaths := []string{
		filepath.Join(home, ".ssh.", "id_rsa"),
		filepath.Join(home, ".netrc::$DATA"),
		filepath.Join(home, ".netrc."),
		filepath.Join(home, ".netrc "),
	}
	for _, path := range positivePaths {
		t.Run(path, func(t *testing.T) {
			if !p.SensitiveReadPath(path) {
				t.Errorf("SensitiveReadPath(%q) = false, want true", path)
			}
			got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": path},
			})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != Deny || reason != "sensitive path" {
				t.Errorf("Decide(%q) = %v (%q), want Deny %q", path, got, reason, "sensitive path")
			}
		})
	}

	// Win32 does not normalize an intermediate trailing space or ".. " with a
	// trailing space; they name literal components that do not exist here.
	for _, path := range []string{
		filepath.Join(home, ".ssh ", "id_rsa"),
		filepath.Join(home, "sub") + `\.. \.ssh\id_rsa`,
	} {
		t.Run("literal/"+path, func(t *testing.T) {
			if p.SensitiveReadPath(path) {
				t.Errorf("SensitiveReadPath(%q) = true, want false (literal intermediate component)", path)
			}
			got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": path},
			})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != Allow {
				t.Errorf("Decide(%q) = %v (%q), want Allow", path, got, reason)
			}
		})
	}
	if !p.SensitiveReadPath(filepath.Join(home, ".ssh") + `\.. \.ssh\id_rsa`) {
		t.Errorf("SensitiveReadPath under the sensitive .ssh with a literal ..  = false, want true")
	}
	finalDotDotSpace := filepath.Join(home, ".ssh") + `\.. `
	if !p.SensitiveReadPath(finalDotDotSpace) {
		t.Errorf("SensitiveReadPath(%q) = false, want true (Win32 resolves a final ..  to the .ssh directory itself)", finalDotDotSpace)
	}

	extendedADS := `\\?\` + filepath.Join(home, ".netrc") + `::$DATA`
	if !p.SensitiveReadPath(extendedADS) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", extendedADS)
	}

	devicePrefix := `\\` + `.\`
	deviceSSH := devicePrefix + filepath.Join(home, ".ssh", "id_rsa")
	if !p.SensitiveReadPath(deviceSSH) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", deviceSSH)
	}
	got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": deviceSSH},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny || reason != "sensitive path" {
		t.Errorf("Decide(%q) = %v (%q), want Deny %q", deviceSSH, got, reason, "sensitive path")
	}
	deviceNetrcADS := devicePrefix + filepath.Join(home, ".netrc") + `::$DATA`
	if !p.SensitiveReadPath(deviceNetrcADS) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", deviceNetrcADS)
	}
	deviceNetrcDot := devicePrefix + filepath.Join(home, ".netrc") + `.`
	if !p.SensitiveReadPath(deviceNetrcDot) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", deviceNetrcDot)
	}
	got, reason, err = p.DecideWithReason(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": deviceNetrcDot},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny || reason != "sensitive path" {
		t.Errorf("Decide(%q) = %v (%q), want Deny %q", deviceNetrcDot, got, reason, "sensitive path")
	}

	globalRoot := `\\?\` + `GLOBALROOT\Device\HarddiskVolume1` + `\id_rsa`
	if !p.SensitiveReadPath(globalRoot) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", globalRoot)
	}
	got, reason, err = p.DecideWithReason(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": globalRoot},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny || reason != "sensitive path" {
		t.Errorf("Decide(%q) = %v (%q), want Deny %q", globalRoot, got, reason, "sensitive path")
	}

	t.Run("root-local verbatim trailing dot literal directory", func(t *testing.T) {
		literalDir := `\\?\` + filepath.Join(home, ".ssh.")
		if err := os.Mkdir(literalDir, 0o755); err != nil {
			t.Skipf("cannot create a literal trailing-dot directory: %v", err)
		}
		if err := os.WriteFile(literalDir+`\id_rsa`, []byte("literal"), 0o600); err != nil {
			t.Skipf("cannot write into the literal trailing-dot directory: %v", err)
		}
		verbatimPath := `\??\` + filepath.Join(home, ".ssh.", "id_rsa")
		if p.SensitiveReadPath(verbatimPath) {
			t.Errorf("SensitiveReadPath(%q) = true, want false (a verbatim trailing-dot directory is distinct)", verbatimPath)
		}
	})

	slashSuffix := strings.ReplaceAll(filepath.Join(home, ".ssh", "id_rsa"), `\`, `/`)
	globalRootPaths := []string{
		`//?/GLOBALROOT/Device/HarddiskVolume3/` + slashSuffix,
		`\\?\` + `GLOBALROOT/Device/HarddiskVolume3/` + slashSuffix,
		// Non-sensitive suffixes: a device/global-root path is refused even
		// when the rest of the path is not under a sensitive location.
		`//?/GLOBALROOT/Device/HarddiskVolume3/Windows/win.ini`,
		`\\?\` + `GLOBALROOT/Device/HarddiskVolume3/Windows/win.ini`,
	}
	for _, path := range globalRootPaths {
		t.Run("global-root/"+path, func(t *testing.T) {
			if !p.SensitiveReadPath(path) {
				t.Errorf("SensitiveReadPath(%q) = false, want true (fail-closed global root)", path)
			}
			got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": path},
			})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != Deny || reason != "sensitive path" {
				t.Errorf("Decide(%q) = %v (%q), want Deny %q", path, got, reason, "sensitive path")
			}
		})
	}
}
