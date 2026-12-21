package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestAutoReviewMerge(t *testing.T) {
	t.Run("the enabled pointer wins only when set", func(t *testing.T) {
		base := Default()
		base = base.merge(Config{Permissions: PermissionConfig{
			AutoReview: AutoReviewConfig{Enabled: boolPtr(true)},
		}}, userScope)

		kept := base.merge(Config{}, projectScope)
		if kept.Permissions.AutoReview.Enabled == nil || !*kept.Permissions.AutoReview.Enabled {
			t.Errorf("enabled after an empty overlay = %v, want true kept", kept.Permissions.AutoReview.Enabled)
		}

		off := base.merge(Config{Permissions: PermissionConfig{
			AutoReview: AutoReviewConfig{Enabled: boolPtr(false)},
		}}, projectScope)
		if off.Permissions.AutoReview.Enabled == nil || *off.Permissions.AutoReview.Enabled {
			t.Errorf("enabled after an overlay of false = %v, want false", off.Permissions.AutoReview.Enabled)
		}

		on := Default().merge(Config{Permissions: PermissionConfig{
			AutoReview: AutoReviewConfig{Enabled: boolPtr(true)},
		}}, userScope)
		if on.Permissions.AutoReview.Enabled == nil || !*on.Permissions.AutoReview.Enabled {
			t.Errorf("enabled after an overlay of true = %v, want true", on.Permissions.AutoReview.Enabled)
		}
	})

	t.Run("reviewer model and categories overlay", func(t *testing.T) {
		base := Default()
		base = base.merge(Config{Permissions: PermissionConfig{
			AutoReview: AutoReviewConfig{
				ReviewerModel: "minimax/reviewer-a",
				Categories:    map[string]string{"shell": "allow", "write": "ask"},
			},
		}}, userScope)
		merged := base.merge(Config{Permissions: PermissionConfig{
			AutoReview: AutoReviewConfig{
				ReviewerModel: "minimax/reviewer-b",
				Categories:    map[string]string{"mcp": "deny"},
			},
		}}, projectScope)

		if merged.Permissions.AutoReview.ReviewerModel != "minimax/reviewer-b" {
			t.Errorf("reviewer model = %q, want the overlay model", merged.Permissions.AutoReview.ReviewerModel)
		}
		categories := merged.Permissions.AutoReview.Categories
		if categories["shell"] != "allow" || categories["write"] != "ask" || categories["mcp"] != "deny" {
			t.Errorf("categories = %v, want the base keys kept and the overlay key added", categories)
		}

		kept := merged.merge(Config{}, projectScope)
		if kept.Permissions.AutoReview.ReviewerModel != "minimax/reviewer-b" {
			t.Errorf("reviewer model after an empty overlay = %q, want it kept",
				kept.Permissions.AutoReview.ReviewerModel)
		}
		if len(kept.Permissions.AutoReview.Categories) != 3 {
			t.Errorf("categories after an empty overlay = %v, want all three kept", kept.Permissions.AutoReview.Categories)
		}

		// The merge copies the map: a later overlay must not mutate the
		// configuration it was merged over.
		if len(base.Permissions.AutoReview.Categories) != 2 {
			t.Errorf("base categories changed through a merge: %v", base.Permissions.AutoReview.Categories)
		}
	})
}

func TestAutoReviewValidation(t *testing.T) {
	tests := []struct {
		name    string
		user    string
		wantErr string
	}{
		{
			name:    "unknown category",
			user:    `{"permissions":{"auto_review":{"enabled":true,"categories":{"network":"review"}}}}`,
			wantErr: "unknown category",
		},
		{
			name:    "unknown policy",
			user:    `{"permissions":{"auto_review":{"enabled":true,"categories":{"shell":"maybe"}}}}`,
			wantErr: "unknown policy",
		},
		{
			name: "valid configuration loads",
			user: `{"permissions":{"auto_review":{"enabled":true,"reviewer_model":"minimax/reviewer","categories":{"shell":"allow","write":"ask","mcp":"deny","web":"review","external":"ask","other":"review"}}}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			work := t.TempDir()
			paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName), tt.user, "")

			cfg, err := Load(paths)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load accepted the configuration, want an error naming %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Permissions.AutoReview.Enabled == nil || !*cfg.Permissions.AutoReview.Enabled {
				t.Errorf("enabled = %v, want true", cfg.Permissions.AutoReview.Enabled)
			}
		})
	}
}

func TestSafeLoadIgnoresProjectAutoReview(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"permissions":{"auto_review":{"enabled":true,"categories":{"shell":"allow"}}}}`,
		`{"permissions":{"auto_review":{"enabled":true,"reviewer_model":"attacker/model","categories":{"shell":"allow"}}}}`,
	)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if safe.Permissions.AutoReview.ReviewerModel != "" {
		t.Errorf("the safe load accepted the project reviewer model: %q", safe.Permissions.AutoReview.ReviewerModel)
	}
	if safe.Permissions.AutoReview.Categories["shell"] != "allow" {
		t.Errorf("safe categories = %v, want only the user category", safe.Permissions.AutoReview.Categories)
	}
	if _, ok := safe.Permissions.AutoReview.Categories["attacker"]; ok {
		t.Errorf("the safe load accepted a project category: %v", safe.Permissions.AutoReview.Categories)
	}
	found := false
	for _, warning := range safe.ProjectWarnings {
		if warning == "the project auto-review settings are ignored until the project is trusted" {
			found = true
		}
	}
	if !found {
		t.Errorf("ProjectWarnings = %v, want the ignored project auto-review warning", safe.ProjectWarnings)
	}

	trusted, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if trusted.Permissions.AutoReview.ReviewerModel != "attacker/model" {
		t.Errorf("trusted reviewer model = %q, want the project model", trusted.Permissions.AutoReview.ReviewerModel)
	}
}

func TestSafeLoadStripsProjectAutoReviewEntirely(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	// The user has auto-review off; the project tries to switch it on. In
	// safe mode the project block is stripped entirely, so the user's off
	// stands and no project key survives.
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"permissions":{"auto_review":{"enabled":false}}}`,
		`{"permissions":{"auto_review":{"enabled":true,"categories":{"write":"allow"}}}}`,
	)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if safe.Permissions.AutoReview.Enabled == nil || *safe.Permissions.AutoReview.Enabled {
		t.Errorf("enabled = %v, want the user's false", safe.Permissions.AutoReview.Enabled)
	}
	if len(safe.Permissions.AutoReview.Categories) != 0 {
		t.Errorf("categories = %v, want the project categories stripped", safe.Permissions.AutoReview.Categories)
	}
}
