// The UI preferences of the user: the palette saved to the configuration and
// the custom theme files read at startup.
//
// The theme files live in the user directory and, when the project is
// trusted, in the project directory. A theme of the project shadows a theme
// of the user with the same name. A malformed file is reported and skipped:
// a broken theme must not take the session down.

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// SaveUITheme stores the palette and its mode in the user configuration.
//
// The choice lives in ~/.benett/config.json under "ui", outside the project,
// and the rest of the file is preserved: unrelated providers, keys and other
// UI settings stay as they are.
func SaveUITheme(name, mode string) error {
	name = strings.TrimSpace(name)
	mode = strings.TrimSpace(mode)
	if name == "" {
		return fmt.Errorf("no theme given")
	}
	switch mode {
	case "auto", "dark", "light":
	default:
		return fmt.Errorf("unknown theme mode %q: want auto, dark or light", mode)
	}

	paths, err := config.ResolvePaths("")
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	userPath := paths.UserConfigFile()

	return updateUserConfig(userPath, func(doc map[string]any) error {
		uiMap, ok := doc["ui"].(map[string]any)
		if !ok {
			if existing, exists := doc["ui"]; exists && existing != nil {
				return fmt.Errorf("the user config %s: ui must be an object", userPath)
			}
			uiMap = map[string]any{}
			doc["ui"] = uiMap
		}
		uiMap["theme"] = name
		uiMap["theme_mode"] = mode
		return nil
	})
}

// loadThemes reads the custom theme files of the user and of the project.
//
// projectDir is empty when the project is not trusted. The files are read in
// name order; a theme of the project shadows a theme of the user with the
// same name. The warnings are the files that could not be read or parsed.
func loadThemes(projectDir, userDir string) (map[string]tui.ThemeSpec, []error) {
	customs := map[string]tui.ThemeSpec{}
	var warnings []error

	for _, dir := range []string{userDir, projectDir} {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			warnings = append(warnings, fmt.Errorf("read the themes directory %s: %w", dir, err))
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			spec, err := readThemeFile(path)
			if err != nil {
				warnings = append(warnings, err)
				continue
			}
			name := strings.TrimSpace(spec.Name)
			if name == "" {
				name = strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			}
			if name == "" {
				warnings = append(warnings, fmt.Errorf("theme %s has no name", path))
				continue
			}
			spec.Name = name
			customs[name] = spec
		}
	}
	return customs, warnings
}

// readThemeFile reads one custom theme file.
func readThemeFile(path string) (tui.ThemeSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return tui.ThemeSpec{}, fmt.Errorf("read theme %s: %w", path, err)
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var spec tui.ThemeSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		return tui.ThemeSpec{}, fmt.Errorf("parse theme %s: %w", path, err)
	}
	return spec, nil
}
