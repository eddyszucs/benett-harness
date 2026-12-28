package config

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestEveryConfigFieldHasASpec fails when a field of Config, at any nesting
// level, has no entry in configFieldSpecs, and when an entry names a path
// that is not a field of Config.
func TestEveryConfigFieldHasASpec(t *testing.T) {
	want := map[string]bool{}
	for _, path := range configLeafFields(reflect.TypeOf(Config{}), "") {
		want[path] = true
	}

	got := map[string]bool{}
	for _, spec := range configFieldSpecs {
		if spec.path == "" {
			t.Fatal("configFieldSpecs holds an entry with an empty path")
		}
		if got[spec.path] {
			t.Errorf("configFieldSpecs has more than one entry for %q", spec.path)
		}
		got[spec.path] = true
	}

	var missing []string
	for path := range want {
		if !got[path] {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)
	for _, path := range missing {
		t.Errorf("Config field %q has no field spec", path)
	}

	var extra []string
	for path := range got {
		if !want[path] {
			extra = append(extra, path)
		}
	}
	sort.Strings(extra)
	for _, path := range extra {
		t.Errorf("field spec %q does not name a field of Config", path)
	}
}

// configLeafFields returns the dotted paths of the fields of t that need a
// spec: scalars, pointers, slices and maps are leaves; struct fields are
// descended into; a map or slice of structs needs both its own entry and
// the entries of the element struct's fields, joined with "*".
func configLeafFields(t reflect.Type, prefix string) []string {
	var paths []string
	switch t.Kind() {
	case reflect.Pointer:
		return configLeafFields(t.Elem(), prefix)
	case reflect.Map:
		if t.Elem().Kind() == reflect.Struct {
			paths = append(paths, configLeafFields(t.Elem(), prefix+"*.")...)
		}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Struct {
			paths = append(paths, configLeafFields(t.Elem(), prefix+"*.")...)
		}
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			fieldPath := prefix + field.Name
			if isConfigContainer(field.Type) {
				paths = append(paths, configLeafFields(field.Type, fieldPath+".")...)
			} else {
				paths = append(paths, fieldPath)
				if elem, ok := containerElement(field.Type); ok {
					paths = append(paths, configLeafFields(elem, fieldPath+".*.")...)
				}
			}
		}
	}
	return paths
}

// isConfigContainer reports whether a field of type t is a struct whose
// fields are specified individually rather than as one leaf.
func isConfigContainer(t reflect.Type) bool {
	return t.Kind() == reflect.Struct
}

// containerElement returns the struct element type of a map or slice of
// structs.
func containerElement(t reflect.Type) (reflect.Type, bool) {
	switch t.Kind() {
	case reflect.Map, reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Struct {
			return t.Elem(), true
		}
	}
	return nil, false
}

// TestFieldSpecsAreWellFormed checks that every spec path is well formed and
// every entry names a known merge strategy and trust class.
func TestFieldSpecsAreWellFormed(t *testing.T) {
	for _, spec := range configFieldSpecs {
		if strings.Contains(spec.path, "..") || strings.HasPrefix(spec.path, ".") || strings.HasSuffix(spec.path, ".") {
			t.Errorf("field spec path %q is malformed", spec.path)
		}
		if !validMergeStrategy(spec.merge) {
			t.Errorf("field spec %q has unknown merge strategy %d", spec.path, spec.merge)
		}
		if !validTrustClass(spec.trust) {
			t.Errorf("field spec %q has unknown trust class %d", spec.path, spec.trust)
		}
	}
}

func validMergeStrategy(s mergeStrategy) bool {
	switch s {
	case mergeNever, mergeNonZero, mergePositive, mergePointer, mergeReplaceList,
		mergeMapMerge, mergeOr, mergeProviders, mergeModels, mergePluginsDisabled:
		return true
	}
	return false
}

func validTrustClass(c trustClass) bool {
	switch c {
	case trustTrusted, trustUntrusted, trustUserOnly, trustRuntime, trustTighten:
		return true
	}
	return false
}

// TestFieldSpecTrustEncodesTheSecurityInvariants checks that the credential
// routing fields stay user-only and that verify_command is trusted-only while
// verify_disabled is an OR-merged flag an untrusted project may set.
func TestFieldSpecTrustEncodesTheSecurityInvariants(t *testing.T) {
	specs := make(map[string]fieldSpec, len(configFieldSpecs))
	for _, spec := range configFieldSpecs {
		specs[spec.path] = spec
	}

	userOnly := []string{
		"Providers.*.BaseURL",
		"Providers.*.APIKeyEnv",
		"Providers.*.Auth",
		"Providers.*.APIKey",
		"Web.Search.BaseURL",
		"Web.Search.APIKeyEnv",
	}
	for _, path := range userOnly {
		spec, ok := specs[path]
		if !ok {
			t.Errorf("security field %q has no field spec", path)
			continue
		}
		if spec.trust != trustUserOnly {
			t.Errorf("%s trust class = %d, want trustUserOnly", path, spec.trust)
		}
	}

	if spec := specs["Agent.VerifyCommand"]; spec.trust != trustTrusted {
		t.Errorf("Agent.VerifyCommand trust class = %d, want trustTrusted", spec.trust)
	}
	if spec := specs["Agent.VerifyDisabled"]; spec.trust != trustUntrusted || spec.merge != mergeOr {
		t.Errorf("Agent.VerifyDisabled = trust %d merge %d, want trustUntrusted and mergeOr", spec.trust, spec.merge)
	}
}
