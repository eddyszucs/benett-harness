// Package env builds the environment of a child process that must not
// inherit the credentials of the harness.
//
// The shell tool, hooks and MCP servers all need a small, predictable set of
// variables. This package keeps that list in one place instead of copying it
// into three packages that will eventually drift apart.
package env

import (
	"os"
	"slices"
	"strings"
)

// DefaultNames are the variables a child may inherit when the user has not
// asked for more. It is deliberately small. HOME and USERPROFILE are kept
// because build tools need them; it does not make the files below HOME
// private.
var DefaultNames = []string{
	"PATH",
	"HOME",
	"USERPROFILE",
	"USERNAME",
	"LOGNAME",
	"TMPDIR",
	"TEMP",
	"TMP",
	"SYSTEMROOT",
	"WINDIR",
	"COMSPEC",
	"PATHEXT",
	"SHELL",
	"LANG",
	"LC_ALL",
	"TERM",
	// Build tools commonly need these to find their own caches and
	// toolchains. None of them is a credential by name.
	"GOPATH",
	"GOROOT",
	"GOCACHE",
	"GOMODCACHE",
	"GOFLAGS",
	"CC",
	"CXX",
	"JAVA_HOME",
	"MAVEN_HOME",
	"GRADLE_HOME",
	"NODE_PATH",
	"NVM_HOME",
	"NVM_SYMLINK",
	"PNPM_HOME",
	"CARGO_HOME",
	"RUSTUP_HOME",
	"DOTNET_ROOT",
	"NUGET_PACKAGES",
	"VIRTUAL_ENV",
	"CONDA_PREFIX",
	"PYTHONPATH",
}

// credentialSuffixes are the endings of names that carry a credential.
var credentialSuffixes = []string{
	"_API_KEY",
	"_TOKEN",
	"_SECRET",
	"_PASSWORD",
	"_PASSWD",
	"_CREDENTIALS",
	"_CREDENTIAL",
}

// credentialNames are names that carry a credential without a suffix.
var credentialNames = map[string]bool{
	"API_KEY":               true,
	"TOKEN":                 true,
	"SECRET":                true,
	"PASSWORD":              true,
	"AWS_SECRET_ACCESS_KEY": true,
	"AWS_SESSION_TOKEN":     true,
}

// credentialLastSegments are the final name segments that say the
// variable itself is a credential: STRIPE_SECRET_KEY ends in KEY,
// APP_PRIVATE_KEY likewise, and neither ends in a suffix above.
var credentialLastSegments = map[string]bool{
	"KEY":         true,
	"SECRET":      true,
	"TOKEN":       true,
	"PASSWORD":    true,
	"PASSWD":      true,
	"CREDENTIAL":  true,
	"CREDENTIALS": true,
}

// IsCredentialName reports whether the name of a variable says that it
// carries a credential. The rule is on the name, not the value: the
// suffixes above, an exact name, or a credential word as the final
// underscore-separated segment. A word that merely contains one
// ("monkey", "secretary", "API_KEYSTORE") is not a credential name.
func IsCredentialName(name string) bool {
	upper := strings.ToUpper(name)
	// The dedicated MCP secret namespace: every variable under it
	// holds a client secret by construction, whatever its suffix.
	if strings.HasPrefix(upper, "BENNETT_MCP_") {
		return true
	}
	if credentialNames[upper] {
		return true
	}
	for _, suffix := range credentialSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	last := upper
	if cut := strings.LastIndexByte(upper, '_'); cut >= 0 {
		last = upper[cut+1:]
	}
	return credentialLastSegments[last]
}

// Safe returns the process environment filtered to the default names and the
// caller's allowlist, with literal values added last.
//
// A variable whose name looks like a credential is not inherited. An explicit
// value supplied by the user is kept even when its name looks like one: the
// user made that decision, and some tools require such a variable.
func Safe(allow []string, extra map[string]string) []string {
	names := make(map[string]bool, len(DefaultNames)+len(allow))
	for _, name := range DefaultNames {
		names[strings.ToUpper(name)] = true
	}
	for _, name := range allow {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		names[strings.ToUpper(name)] = true
	}

	env := make([]string, 0, len(names)+len(extra))
	seen := make(map[string]bool, len(names))
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(name)
		if !names[upper] || IsCredentialName(upper) || seen[upper] {
			continue
		}
		env = append(env, name+"="+value)
		seen[upper] = true
	}

	keys := make([]string, 0, len(extra))
	for name := range extra {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	for _, name := range keys {
		env = append(env, name+"="+extra[name])
		seen[strings.ToUpper(name)] = true
	}

	return env
}

// Names returns a copy of the default allowlist. It is useful for
// documentation and for tests that need to prove a variable was not passed.
func Names() []string {
	out := make([]string, len(DefaultNames))
	copy(out, DefaultNames)
	return out
}
