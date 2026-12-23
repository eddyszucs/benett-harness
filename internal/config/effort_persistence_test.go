package config

import (
	"strings"
	"testing"
)

// effortTestPaths returns throwaway paths with the effort environment
// cleared, so a test never depends on the environment of the developer.
func effortTestPaths(t *testing.T) Paths {
	t.Helper()
	paths := profileTestPaths(t)
	t.Setenv(EnvEffort, "")
	return paths
}

func TestDefaultEffortIsOff(t *testing.T) {
	if got := Default().Effort; got != "" {
		t.Errorf("default effort = %q, want empty", got)
	}

	paths := effortTestPaths(t)
	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Effort != "" {
		t.Errorf("effort = %q, want empty", cfg.Effort)
	}
}

func TestEffortFromFileIsNormalized(t *testing.T) {
	tests := []struct {
		name string
		file string
		want string
	}{
		{name: "lower case", file: "low", want: "low"},
		{name: "upper case", file: "HIGH", want: "high"},
		{name: "mixed with spaces", file: "  Medium  ", want: "medium"},
		{name: "off clears", file: "off", want: ""},
		{name: "off case insensitive", file: "OFF", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			paths := effortTestPaths(t)
			writeUserConfig(t, paths, `{"effort":"`+tt.file+`"}`)

			cfg, err := Load(paths)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Effort != tt.want {
				t.Errorf("effort = %q, want %q", cfg.Effort, tt.want)
			}
		})
	}
}

func TestEnvEffortBeatsFile(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"effort":"low"}`)
	t.Setenv(EnvEffort, " HIGH ")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Effort != "high" {
		t.Errorf("effort = %q, want high from the environment", cfg.Effort)
	}
}

func TestEnvEffortOffClearsFile(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"effort":"high"}`)
	t.Setenv(EnvEffort, "off")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Effort != "" {
		t.Errorf("effort = %q, want empty when the environment says off", cfg.Effort)
	}
}

func TestInvalidEffortInFileFailsLoad(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"effort":"turbo"}`)

	_, err := Load(paths)
	if err == nil {
		t.Fatal("Load of an unknown effort returned no error")
	}
	if !strings.Contains(err.Error(), "effort") || !strings.Contains(err.Error(), "turbo") {
		t.Errorf("error = %q, want it to name the effort and the bad value", err)
	}
}

func TestInvalidEffortInEnvFailsLoad(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"effort":"low"}`)
	t.Setenv(EnvEffort, "extreme")

	_, err := Load(paths)
	if err == nil {
		t.Fatal("Load of an unknown effort in the environment returned no error")
	}
	if !strings.Contains(err.Error(), "effort") || !strings.Contains(err.Error(), "extreme") {
		t.Errorf("error = %q, want it to name the effort and the bad value", err)
	}
}

func TestHigherLayerOffClearsLowerEffort(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"effort":"high"}`)
	writeProjectConfig(t, paths, `{"effort":"off"}`)

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Effort != "" {
		t.Errorf("effort = %q, want empty when the project says off", cfg.Effort)
	}
}

func TestProfileEffortOverridesUserEffort(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"effort":"low"}`)
	writeProfileFile(t, paths, "deep", `{"effort":"high"}`)

	cfg, err := LoadWithProfile(paths, "deep")
	if err != nil {
		t.Fatalf("LoadWithProfile: %v", err)
	}
	if cfg.Effort != "high" {
		t.Errorf("effort = %q, want high from the profile", cfg.Effort)
	}
}

func TestSafeLoadStripsProjectEffort(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"effort":"low"}`)
	writeProjectConfig(t, paths, `{"effort":"high"}`)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if safe.Effort != "low" {
		t.Errorf("safe effort = %q, want the user's low", safe.Effort)
	}
	joined := strings.Join(safe.ProjectWarnings, "\n")
	want := "the project effort is ignored until the project is trusted"
	if !strings.Contains(joined, want) {
		t.Errorf("ProjectWarnings = %v, want %q", safe.ProjectWarnings, want)
	}

	trusted, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if trusted.Effort != "high" {
		t.Errorf("trusted effort = %q, want the project high", trusted.Effort)
	}
}

func TestNormalizeEffort(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty", in: "", want: ""},
		{name: "off", in: "off", want: ""},
		{name: "off upper", in: "OFF", want: ""},
		{name: "off padded", in: "  off  ", want: ""},
		{name: "whitespace only", in: "   ", want: ""},
		{name: "low", in: "low", want: "low"},
		{name: "low upper", in: "LOW", want: "low"},
		{name: "medium", in: "medium", want: "medium"},
		{name: "medium padded mixed", in: " Medium ", want: "medium"},
		{name: "high", in: "high", want: "high"},
		{name: "high upper", in: "HIGH", want: "high"},
		{name: "none", in: "none", want: "none"},
		{name: "none padded upper", in: " NONE ", want: "none"},
		{name: "minimal", in: "minimal", want: "minimal"},
		{name: "xhigh", in: "xhigh", want: "xhigh"},
		{name: "max", in: "max", want: "max"},
		{name: "max upper", in: "MAX", want: "max"},
		{name: "unknown", in: "turbo", wantErr: true},
		{name: "unknown padded", in: "  extreme ", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeEffort(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NormalizeEffort(%q) = %q, nil; want an error", tt.in, got)
				}
				if !strings.Contains(err.Error(), "unknown effort") || !strings.Contains(err.Error(), tt.in) {
					t.Errorf("error = %q, want it to name the unknown effort and the value", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeEffort(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("NormalizeEffort(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
