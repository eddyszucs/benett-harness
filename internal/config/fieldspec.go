package config

import (
	"reflect"
	"strings"
)

// mergeStrategy says how an overlay layer's value combines with the layer
// below it.
type mergeStrategy int

const (
	// mergeNever ignores the overlay value. It marks runtime-only fields.
	mergeNever mergeStrategy = iota
	// mergeNonZero takes the overlay value when it is non-zero.
	mergeNonZero
	// mergePositive takes the overlay number when it is greater than zero.
	mergePositive
	// mergePointer takes the overlay pointer when it is non-nil, copying the
	// pointed-to value.
	mergePointer
	// mergeReplaceList replaces the list with a copy when the overlay list is
	// non-empty.
	mergeReplaceList
	// mergeMapMerge merges the overlay map key by key into a copy.
	mergeMapMerge
	// mergeOr sets the flag when the overlay flag is true.
	mergeOr
	// mergeProviders merges a provider map additively and strips the
	// user-only fields of a project-scope layer.
	mergeProviders
	// mergeModels merges a model map by name, field by field per model.
	mergeModels
	// mergePluginsDisabled keeps the user and project disable lists in their
	// scopes.
	mergePluginsDisabled
)

// trustClass says which configuration layers may supply a field.
type trustClass int

const (
	// trustTrusted means the user, a profile or a trusted project may set the
	// field; an untrusted project's value is ignored with a warning.
	trustTrusted trustClass = iota
	// trustUntrusted means any layer, including an untrusted project, may set
	// the field because it only takes power away.
	trustUntrusted
	// trustUserOnly means the user, a profile or the environment may set the
	// field; no project layer may, trusted or not.
	trustUserOnly
	// trustRuntime means the field is not read from a file and is never merged.
	trustRuntime
	// trustTighten means an untrusted project may set the field only to
	// tighten it; the field's safe handler enforces the rule.
	trustTighten
)

// safeHandler filters an untrusted project's value of a special-trust field.
type safeHandler func(out *Config, value reflect.Value, userMode string) []string

// fieldSpec declares the merge rule, trust class and warnings of one Config
// field. The entries are ordered to keep the warnings of an untrusted project
// in a stable order.
type fieldSpec struct {
	path  string
	merge mergeStrategy
	trust trustClass
	// def and defFn supply the built-in default used by Default. Maps use
	// defFn so every Default call gets a fresh map.
	def   any
	defFn func() any
	// ignoredWarning is reported when an untrusted project sets a field that
	// has to be ignored.
	ignoredWarning string
	// credentialWarning is reported when a trusted project sets a user-only
	// credential-routing field.
	credentialWarning string
	// untrustedWarning is reported when an untrusted project sets a
	// trustUntrusted field that is applied.
	untrustedWarning string
	// safe handles a field whose untrusted-project rule is not a plain copy.
	safe safeHandler
}

const (
	warningProjectModel           = "the project model is ignored until the project is trusted"
	warningProjectEffort          = "the project effort is ignored until the project is trusted"
	warningProjectProfile         = "the project profile is ignored until the project is trusted"
	warningProjectPermissionMode  = "the project permission mode is ignored until the project is trusted"
	warningProjectModePlan        = "the project asks for the default permission mode while the user is in plan mode; the user mode wins"
	warningProjectAdditionalDirs  = "the project write directories are ignored until the project is trusted"
	warningProjectSensitivePaths  = "the project sensitive-path exceptions are ignored until the project is trusted"
	warningProjectRules           = "the project permission rules are ignored until the project is trusted"
	warningProjectAutoReview      = "the project auto-review settings are ignored until the project is trusted"
	warningProjectSandbox         = "the project sandbox settings are ignored until the project is trusted"
	warningProjectProviders       = "the project provider settings are ignored until the project is trusted"
	warningProjectVerifyDisabled  = "the project switches the verification gate off (verify_disabled only takes power away, so it applies without trust)"
	warningProjectAgent           = "the project agent settings are ignored until the project is trusted"
	warningProjectSessions        = "the project session settings are ignored until the project is trusted"
	warningProjectWeb             = "the project web settings are ignored until the project is trusted"
	warningProjectFactories       = "the project factory settings are ignored until the project is trusted"
	warningProjectWorktreeInclude = "the project worktree include list is ignored until the project is trusted"
	warningProjectWorktreeHooks   = "the project worktree hooks are ignored until the project is trusted"
	warningProjectUI              = "the project UI settings are ignored until the project is trusted"

	warningProviderBaseURL   = "the project provider base_url is ignored: endpoints and credential settings are user settings; move them to the user configuration"
	warningProviderAPIKeyEnv = "the project provider api_key_env is ignored: endpoints and credential settings are user settings; move them to the user configuration"
	warningProviderAuth      = "the project provider auth is ignored: endpoints and credential settings are user settings; move them to the user configuration"
	warningWebSearchBaseURL  = "the project web.search base_url is ignored: endpoints and credential settings are user settings; move them to the user configuration"
	warningWebSearchKeyEnv   = "the project web.search api_key_env is ignored: endpoints and credential settings are user settings; move them to the user configuration"
)

// configFieldSpecs is the single declaration of every Config field's merge
// rule and trust class. Default, merge and safeProjectConfig are all driven
// from it, and the reflection contract test fails when a Config field is
// missing from it.
var configFieldSpecs = []fieldSpec{
	{path: "Model", merge: mergeNonZero, trust: trustTrusted, def: DefaultModel, ignoredWarning: warningProjectModel},
	{path: "Effort", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectEffort},
	{path: "Profile", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectProfile},

	{path: "Permissions.Mode", merge: mergeNonZero, trust: trustTighten, def: "default", safe: safePermissionMode},
	{path: "Permissions.AdditionalDirs", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectAdditionalDirs},
	{path: "Permissions.SensitivePathsAllow", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectSensitivePaths},
	{path: "Permissions.Rules", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectRules},
	{path: "Permissions.AutoReview.Enabled", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectAutoReview},
	{path: "Permissions.AutoReview.ReviewerModel", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectAutoReview},
	{path: "Permissions.AutoReview.Categories", merge: mergeMapMerge, trust: trustTrusted, ignoredWarning: warningProjectAutoReview},

	{path: "Sandbox.Level", merge: mergeNonZero, trust: trustTrusted, def: "workspace-write", ignoredWarning: warningProjectSandbox},
	{path: "Sandbox.Network", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectSandbox},
	{path: "Sandbox.Writable", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectSandbox},

	{path: "Providers", merge: mergeProviders, trust: trustTrusted, defFn: func() any { return defaultProviders() }, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.APIType", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.BaseURL", merge: mergeNonZero, trust: trustUserOnly, ignoredWarning: warningProjectProviders, credentialWarning: warningProviderBaseURL},
	{path: "Providers.*.APIKeyEnv", merge: mergeNonZero, trust: trustUserOnly, ignoredWarning: warningProjectProviders, credentialWarning: warningProviderAPIKeyEnv},
	{path: "Providers.*.Auth", merge: mergeNonZero, trust: trustUserOnly, ignoredWarning: warningProjectProviders, credentialWarning: warningProviderAuth},
	{path: "Providers.*.APIKey", merge: mergeNonZero, trust: trustUserOnly, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models", merge: mergeModels, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.ContextWindow", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.PriceInputPerMTok", merge: mergePositive, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.PriceOutputPerMTok", merge: mergePositive, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.PriceCacheReadPerMTok", merge: mergePositive, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.PriceCacheWritePerMTok", merge: mergePositive, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.CacheTTL", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.EffortLevels", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.Models.*.DefaultEffort", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.WebSearch", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectProviders},
	{path: "Providers.*.CacheControl", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectProviders},

	{path: "Agent.VerifyDisabled", merge: mergeOr, trust: trustUntrusted, untrustedWarning: warningProjectVerifyDisabled},
	{path: "Agent.MaxTurns", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectAgent},
	{path: "Agent.ShellTimeoutMS", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectAgent},
	{path: "Agent.ShellEnvAllow", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectAgent},
	{path: "Agent.ShellEnv", merge: mergeMapMerge, trust: trustTrusted, ignoredWarning: warningProjectAgent},
	{path: "Agent.CompactionThreshold", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectAgent},
	{path: "Agent.CompactionKeepTail", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectAgent},
	{path: "Agent.MaxToolResultBytes", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectAgent},
	{path: "Agent.VerifyCommand", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectAgent},

	{path: "Sessions.MaxCount", merge: mergeNonZero, trust: trustTrusted, def: DefaultMaxSessions, ignoredWarning: warningProjectSessions},

	{path: "Web.Fetch.TimeoutMS", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectWeb},
	{path: "Web.Fetch.MaxBytes", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectWeb},
	{path: "Web.Fetch.MaxTextBytes", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectWeb},
	{path: "Web.Search.Provider", merge: mergeNonZero, trust: trustTrusted, def: DefaultWebSearchProvider, ignoredWarning: warningProjectWeb},
	{path: "Web.Search.BaseURL", merge: mergeNonZero, trust: trustUserOnly, def: "https://api.search.brave.com/res/v1/web/search", ignoredWarning: warningProjectWeb, credentialWarning: warningWebSearchBaseURL},
	{path: "Web.Search.APIKeyEnv", merge: mergeNonZero, trust: trustUserOnly, def: "BRAVE_SEARCH_API_KEY", ignoredWarning: warningProjectWeb, credentialWarning: warningWebSearchKeyEnv},
	{path: "Web.Search.MaxResults", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectWeb},
	{path: "Web.Search.TimeoutMS", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectWeb},

	{path: "Plugins.Disabled", merge: mergePluginsDisabled, trust: trustUntrusted},
	{path: "Plugins.ProjectDisabled", merge: mergeNever, trust: trustRuntime},

	{path: "Factories.Disabled", merge: mergeOr, trust: trustUntrusted},
	{path: "Factories.MaxBlockTokens", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectFactories},
	{path: "Factories.MaxReminders", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectFactories},
	{path: "Factories.MaxTraceEvents", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectFactories},
	{path: "Factories.SamplePrompts", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectFactories},

	{path: "Memory.Disabled", merge: mergeOr, trust: trustUntrusted},

	{path: "Worktrees.Include", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectWorktreeInclude},
	{path: "Worktrees.Hooks.Create", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectWorktreeHooks},
	{path: "Worktrees.Hooks.Remove", merge: mergeReplaceList, trust: trustTrusted, ignoredWarning: warningProjectWorktreeHooks},

	{path: "UI.Theme", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.ThemeMode", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.ShowThinking", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.VimMode", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.StatusLine.Command", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.StatusLine.IntervalSeconds", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.Notifications.Enabled", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.Notifications.Sound", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.Notifications.Command", merge: mergeNonZero, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.Notifications.OnFinish", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.Notifications.OnApproval", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.Notifications.OnError", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},
	{path: "UI.Notifications.OnSubagent", merge: mergePointer, trust: trustTrusted, ignoredWarning: warningProjectUI},

	{path: "ProjectWarnings", merge: mergeNever, trust: trustRuntime},
}

// safePermissionMode enforces the tightening rule of the permission mode of
// an untrusted project: plan is the strictest; default is safe only when the
// user is not already in plan mode.
func safePermissionMode(out *Config, value reflect.Value, userMode string) []string {
	switch value.String() {
	case "plan":
		out.Permissions.Mode = "plan"
	case "default":
		if userMode != "plan" {
			out.Permissions.Mode = "default"
		} else {
			return []string{warningProjectModePlan}
		}
	default:
		return []string{warningProjectPermissionMode}
	}
	return nil
}

// defaultConfigFromSpecs builds the built-in configuration from the default
// values of configFieldSpecs.
func defaultConfigFromSpecs() Config {
	var cfg Config
	root := reflect.ValueOf(&cfg).Elem()
	for _, spec := range configFieldSpecs {
		if strings.Contains(spec.path, "*") {
			continue
		}
		var def any
		switch {
		case spec.defFn != nil:
			def = spec.defFn()
		case spec.def != nil:
			def = spec.def
		default:
			continue
		}
		field, ok := fieldAtPath(root, spec.path)
		if !ok || !field.CanSet() {
			continue
		}
		setValueCopy(field, reflect.ValueOf(def))
	}
	return cfg
}

// mergeFromSpecs overlays other on top of c using configFieldSpecs.
func mergeFromSpecs(c Config, other Config, from fileScope) Config {
	out := c
	outV := reflect.ValueOf(&out).Elem()
	otherV := reflect.ValueOf(other)
	for _, spec := range configFieldSpecs {
		if strings.Contains(spec.path, "*") {
			continue
		}
		if spec.merge == mergeNever {
			continue
		}
		if from == projectScope && spec.trust == trustUserOnly {
			continue
		}
		switch spec.merge {
		case mergeProviders:
			out.Providers = mergeProviderMap(out.Providers, other.Providers, from)
		case mergePluginsDisabled:
			applyPluginsDisabled(&out, other, from)
		default:
			outField, ok := fieldAtPath(outV, spec.path)
			if !ok {
				continue
			}
			inField, ok := fieldAtPath(otherV, spec.path)
			if !ok {
				continue
			}
			mergeReflectValue(outField, inField, spec.merge)
		}
	}
	return out
}

// applyPluginsDisabled keeps the user and project disable lists in their
// scope: a project layer never disables a plugin of the user.
func applyPluginsDisabled(out *Config, other Config, from fileScope) {
	if len(other.Plugins.Disabled) == 0 {
		return
	}
	if from == projectScope {
		out.Plugins.ProjectDisabled = append([]string(nil), other.Plugins.Disabled...)
		return
	}
	out.Plugins.Disabled = append([]string(nil), other.Plugins.Disabled...)
}

// mergeProviders merges a provider map additively. A project-scope layer
// never supplies the user-only credential-routing fields, and a project-only
// provider with nothing left after those fields are stripped is not inserted.
// A provider that already exists merges whatever trusted settings the
// overlay carries — a cache_control-only overlay is a setting, not a
// hollow entry, and the higher layer that sets it wins.
func mergeProviderMap(base, overlay map[string]ProviderConfig, from fileScope) map[string]ProviderConfig {
	if len(overlay) == 0 {
		return base
	}
	merged := make(map[string]ProviderConfig, len(base)+len(overlay))
	for name, pc := range base {
		merged[name] = pc
	}
	for name, pc := range overlay {
		if from == projectScope {
			stripProjectProviderFields(&pc)
			_, exists := merged[name]
			if !exists && pc.APIType == "" && len(pc.Models) == 0 && pc.WebSearch == "" && pc.CacheControl == nil {
				continue
			}
		}
		if existing, ok := merged[name]; ok {
			merged[name] = existing.mergeProvider(pc)
			continue
		}
		merged[name] = pc
	}
	return merged
}

// stripProjectProviderFields clears every provider field that is user-only
// according to configFieldSpecs.
func stripProjectProviderFields(pc *ProviderConfig) {
	value := reflect.ValueOf(pc).Elem()
	for _, spec := range configFieldSpecs {
		rest, ok := strings.CutPrefix(spec.path, "Providers.*.")
		if !ok || strings.ContainsAny(rest, ".*") || spec.trust != trustUserOnly {
			continue
		}
		field := value.FieldByName(rest)
		if field.IsValid() && field.CanSet() {
			field.Set(reflect.Zero(field.Type()))
		}
	}
}

// mergeProviderFromSpecs overlays other on top of p, field by field, using
// the provider entries of configFieldSpecs.
func mergeProviderFromSpecs(p ProviderConfig, other ProviderConfig) ProviderConfig {
	out := p
	outV := reflect.ValueOf(&out).Elem()
	otherV := reflect.ValueOf(other)
	for _, spec := range configFieldSpecs {
		rest, ok := strings.CutPrefix(spec.path, "Providers.*.")
		if !ok || rest == "" || strings.ContainsAny(rest, ".*") {
			continue
		}
		switch spec.merge {
		case mergeNever:
			continue
		case mergeModels:
			out.Models = mergeModelMap(out.Models, other.Models)
		default:
			outField := outV.FieldByName(rest)
			inField := otherV.FieldByName(rest)
			if outField.IsValid() && inField.IsValid() {
				mergeReflectValue(outField, inField, spec.merge)
			}
		}
	}
	return out
}

// mergeModels merges a model map by name; an existing model inherits every
// field the overlay leaves empty.
func mergeModelMap(base, overlay map[string]ModelConfig) map[string]ModelConfig {
	if len(overlay) == 0 {
		return base
	}
	out := make(map[string]ModelConfig, len(base)+len(overlay))
	for name, mc := range base {
		out[name] = mc
	}
	for name, mc := range overlay {
		if existing, ok := out[name]; ok {
			mc = mergeModelConfig(existing, mc)
		}
		out[name] = mc
	}
	return out
}

// mergeModelConfig overlays one model declaration using the model entries of
// configFieldSpecs.
func mergeModelConfig(base, overlay ModelConfig) ModelConfig {
	out := base
	outV := reflect.ValueOf(&out).Elem()
	otherV := reflect.ValueOf(overlay)
	for _, spec := range configFieldSpecs {
		rest, ok := strings.CutPrefix(spec.path, "Providers.*.Models.*.")
		if !ok || strings.ContainsAny(rest, ".*") {
			continue
		}
		outField := outV.FieldByName(rest)
		inField := otherV.FieldByName(rest)
		if outField.IsValid() && inField.IsValid() {
			mergeReflectValue(outField, inField, spec.merge)
		}
	}
	return out
}

// filterProjectConfig strips every field an untrusted project may not
// supply, keeps the power-reducing ones, and reports each ignored section
// once, in the order of configFieldSpecs.
func filterProjectConfig(project Config, userMode string) (Config, []string) {
	var out Config
	var warnings []string
	projectV := reflect.ValueOf(project)
	outV := reflect.ValueOf(&out).Elem()
	for _, spec := range configFieldSpecs {
		if strings.Contains(spec.path, "*") || spec.merge == mergeNever {
			continue
		}
		inField, ok := fieldAtPath(projectV, spec.path)
		if !ok || !fieldSupplied(inField, spec.merge) {
			continue
		}
		switch spec.trust {
		case trustTrusted, trustUserOnly:
			appendWarning(&warnings, spec.ignoredWarning)
		case trustUntrusted, trustTighten:
			if spec.safe != nil {
				for _, warning := range spec.safe(&out, inField, userMode) {
					appendWarning(&warnings, warning)
				}
				continue
			}
			if outField, ok := fieldAtPath(outV, spec.path); ok {
				setValueCopy(outField, inField)
			}
			appendWarning(&warnings, spec.untrustedWarning)
		case trustRuntime:
		}
	}
	return out, warnings
}

// credentialWarningsFromSpecs reports the user-only credential-routing
// fields a trusted project tried to set, in the order of configFieldSpecs.
func credentialWarningsFromSpecs(project Config) []string {
	projectV := reflect.ValueOf(project)
	var warnings []string
	for _, spec := range configFieldSpecs {
		if spec.trust != trustUserOnly || spec.credentialWarning == "" {
			continue
		}
		for _, value := range valuesAtPath(projectV, spec.path) {
			if fieldNonZero(value) {
				warnings = append(warnings, spec.credentialWarning)
				break
			}
		}
	}
	return warnings
}

// mergeReflectValue writes the overlay field into the output field according
// to strategy.
func mergeReflectValue(dst, src reflect.Value, strategy mergeStrategy) {
	if !dst.IsValid() || !src.IsValid() || !dst.CanSet() {
		return
	}
	switch strategy {
	case mergeNonZero:
		if fieldNonZero(src) {
			setValueCopy(dst, src)
		}
	case mergePositive:
		switch src.Kind() {
		case reflect.Float32, reflect.Float64:
			if src.Float() > 0 {
				dst.Set(src)
			}
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if src.Int() > 0 {
				dst.Set(src)
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if src.Uint() > 0 {
				dst.Set(src)
			}
		}
	case mergePointer:
		if src.Kind() == reflect.Pointer && !src.IsNil() {
			p := reflect.New(src.Type().Elem())
			setValueCopy(p.Elem(), src.Elem())
			dst.Set(p)
		}
	case mergeReplaceList:
		if src.Kind() == reflect.Slice && src.Len() > 0 {
			copied := reflect.MakeSlice(src.Type(), src.Len(), src.Len())
			reflect.Copy(copied, src)
			dst.Set(copied)
		}
	case mergeMapMerge:
		if src.Kind() == reflect.Map && src.Len() > 0 {
			merged := reflect.MakeMapWithSize(dst.Type(), dst.Len()+src.Len())
			iter := dst.MapRange()
			for iter.Next() {
				merged.SetMapIndex(iter.Key(), iter.Value())
			}
			iter = src.MapRange()
			for iter.Next() {
				merged.SetMapIndex(iter.Key(), iter.Value())
			}
			dst.Set(merged)
		}
	case mergeOr:
		if src.Kind() == reflect.Bool && src.Bool() {
			dst.SetBool(true)
		}
	}
}

// setValueCopy stores src in dst, copying pointers, slices and maps so a
// merged configuration never shares mutable storage with its overlay.
func setValueCopy(dst, src reflect.Value) {
	if !dst.IsValid() || !src.IsValid() || !dst.CanSet() || !src.Type().AssignableTo(dst.Type()) {
		return
	}
	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() {
			dst.Set(reflect.Zero(dst.Type()))
			return
		}
		p := reflect.New(src.Type().Elem())
		setValueCopy(p.Elem(), src.Elem())
		dst.Set(p)
	case reflect.Slice:
		if src.IsNil() {
			dst.Set(reflect.Zero(dst.Type()))
			return
		}
		copied := reflect.MakeSlice(src.Type(), src.Len(), src.Len())
		reflect.Copy(copied, src)
		dst.Set(copied)
	case reflect.Map:
		if src.IsNil() {
			dst.Set(reflect.Zero(dst.Type()))
			return
		}
		copied := reflect.MakeMapWithSize(src.Type(), src.Len())
		iter := src.MapRange()
		for iter.Next() {
			copied.SetMapIndex(iter.Key(), iter.Value())
		}
		dst.Set(copied)
	default:
		dst.Set(src)
	}
}

// fieldAtPath returns the field addressed by a dotted path with no wildcards.
func fieldAtPath(root reflect.Value, path string) (reflect.Value, bool) {
	value := root
	for _, part := range strings.Split(path, ".") {
		if value.Kind() == reflect.Pointer {
			if value.IsNil() {
				return reflect.Value{}, false
			}
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		value = value.FieldByName(part)
		if !value.IsValid() {
			return reflect.Value{}, false
		}
	}
	return value, true
}

// valuesAtPath returns the values addressed by a dotted path, expanding "*"
// over the entries of a map or the elements of a slice.
func valuesAtPath(root reflect.Value, path string) []reflect.Value {
	return collectAtPath(root, strings.Split(path, "."))
}

func collectAtPath(value reflect.Value, parts []string) []reflect.Value {
	if len(parts) == 0 {
		return []reflect.Value{value}
	}
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}
	part := parts[0]
	if part == "*" {
		var out []reflect.Value
		switch value.Kind() {
		case reflect.Map:
			iter := value.MapRange()
			for iter.Next() {
				out = append(out, collectAtPath(iter.Value(), parts[1:])...)
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < value.Len(); i++ {
				out = append(out, collectAtPath(value.Index(i), parts[1:])...)
			}
		}
		return out
	}
	if value.Kind() != reflect.Struct {
		return nil
	}
	field := value.FieldByName(part)
	if !field.IsValid() {
		return nil
	}
	return collectAtPath(field, parts[1:])
}

// fieldSupplied reports whether an overlay value would be taken by the merge
// strategy.
func fieldSupplied(value reflect.Value, strategy mergeStrategy) bool {
	if strategy == mergeOr {
		return value.Kind() == reflect.Bool && value.Bool()
	}
	return fieldNonZero(value)
}

// fieldNonZero reports whether a field value is set in the sense of the
// merge: non-empty text, non-zero number, true flag, non-empty list or map,
// or non-nil pointer.
func fieldNonZero(value reflect.Value) bool {
	if !value.IsValid() {
		return false
	}
	switch value.Kind() {
	case reflect.String:
		return value.Len() > 0
	case reflect.Bool:
		return value.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return value.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return value.Uint() != 0
	case reflect.Float32, reflect.Float64:
		return value.Float() != 0
	case reflect.Slice, reflect.Map:
		return value.Len() > 0
	case reflect.Pointer, reflect.Interface:
		return !value.IsNil()
	default:
		return !value.IsZero()
	}
}

// appendWarning adds a warning unless it was already recorded, preserving
// the first-seen order.
func appendWarning(warnings *[]string, warning string) {
	if warning == "" {
		return
	}
	for _, existing := range *warnings {
		if existing == warning {
			return
		}
	}
	*warnings = append(*warnings, warning)
}
