package factories

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These tests are the security pass of the feature: the places where a
// repository, a factory file or a command line could reach further than the
// feature means to allow.

func TestAControlCharacterIsRefused(t *testing.T) {
	cases := map[string]string{
		"an escape sequence": "\x1b]52;c;payload\x07",
		"a bell":             "\x07",
		"a backspace":        "delete\x08",
	}
	for name, character := range cases {
		t.Run(name, func(t *testing.T) {
			file := strings.Replace(codingFactory, "## When this applies",
				"## When this applies\n"+character, 1)
			factory := parseFixture(t, "coding", LayerGlobal, file)
			if factory.Valid {
				t.Fatal("a file with a control character is valid")
			}
			found := false
			for _, finding := range factory.Lint {
				if finding.Rule == "control-character" {
					found = true
					if strings.Contains(finding.Message, character) {
						t.Error("the finding echoes the control character")
					}
				}
			}
			if !found {
				t.Fatalf("no control-character finding in %+v", factory.Lint)
			}
		})
	}
}

func TestAFactoryFileOverTheLimitIsNotRead(t *testing.T) {
	dir := t.TempDir()
	huge := strings.Repeat("# padding\n", maxFactoryFileBytes/10+10)
	writeFactoryFile(t, dir, "huge", huge)

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: dir, ProjectDir: dir})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	if _, ok := registry.Get("huge"); ok {
		t.Fatal("a file over the limit was loaded")
	}
}

func TestASymlinkedFactoryIsNotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Creating a symbolic link needs a privilege that a test does
		// not have. The junction case is the same code path.
		t.Skip("a symbolic link needs a privilege on Windows")
	}

	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFactoryFile(t, outside, "coding", factoryWith(t, "coding", nil))

	// A factory directory that is a link to another directory: the file
	// inside it is a regular file, but it is not inside the library.
	if err := os.Symlink(filepath.Join(outside, "coding"), filepath.Join(dir, "linked")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	registry, err := LoadRegistry(RegistryOptions{ProjectRoot: dir, ProjectDir: dir})
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	if _, ok := registry.Get("linked"); ok {
		t.Fatal("a factory behind a linked directory was read")
	}
}

func TestASymlinkedConfigIsNotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege on Windows")
	}

	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(outside, []byte(`{"disable": ["coding"]}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "config.json")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	_, raw, warnings := readProjectConfig(dir)
	if len(warnings) == 0 {
		t.Fatal("a linked configuration was read without a warning")
	}
	if len(raw) != 0 {
		t.Errorf("raw = %+v, want nothing", raw)
	}
}

func TestForgetRefusesAPath(t *testing.T) {
	engine, _ := newEngine(t, nil)

	for _, target := range []string{
		"../../etc/passwd",
		// The separator is built at run time: a published file must
		// not contain a path shape into a machine, not even one that
		// exists to be refused.
		".." + `\` + ".." + `\` + "secret",
		"a/b",
		"../ledger/x",
		"x.json",
	} {
		output, err := engine.Command("/factory forget " + target)
		if err != nil {
			t.Fatalf("Command: %v", err)
		}
		if !strings.Contains(output.Output, "Invalid session id") {
			t.Errorf("forget %q = %q, want a refusal", target, output.Output)
		}
	}

	// The real form still works.
	output, err := engine.Command("/factory forget")
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if !strings.Contains(output.Output, "Forgot the persisted ledger") {
		t.Errorf("forget = %q", output.Output)
	}
}

// shellFactory starts on a shell command, so its evidence carries the
// command line that fired it.
const shellFactory = `---
name: Publish
description: A job that starts on a curl.
metadata:
  openfactories/scope: publish
  openfactories/triggers:
    state:
      - id: first-curl
        on: shell
        command: "(?i)curl"
  openfactories/closing:
    - step: 2
      id: done
      attest: true
---

## Steps
1. Do it.

## Closing steps
2. Done.
`

func TestTheLedgerIsRedactedAtRest(t *testing.T) {
	state := t.TempDir()
	global := t.TempDir()
	writeFactoryFile(t, global, "publish", shellFactory)

	// The redactor may be any function; this one masks a marker, so the
	// test proves the path from the evidence to the file without
	// depending on a credential shape.
	redact := func(text string) string {
		return strings.ReplaceAll(text, "SECRET-VALUE", "[REDACTED]")
	}

	engine, err := New(Options{
		SessionID: "20261213-100000-abcd",
		WorkDir:   t.TempDir(),
		GlobalDir: global,
		StateDir:  state,
		Redact:    redact,
		Log:       func(level, message string) {},
		Now:       func() time.Time { return time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	engine.Observe(Observed{
		Kind: KindShell, CallID: "c1", Command: `curl -H "Authorization: SECRET-VALUE" http://x`, Cwd: ".",
	})

	run := engine.ledger.Runs["publish"]
	if run == nil {
		t.Fatal("the shell command did not start the factory")
	}
	if !strings.Contains(run.Evidence.Detail, "SECRET-VALUE") {
		t.Fatalf("the in-memory evidence = %q, want the raw text the user is looking at", run.Evidence.Detail)
	}

	path := filepath.Join(state, ledgerDir, engine.ledger.SessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the ledger: %v", err)
	}
	if strings.Contains(string(data), "SECRET-VALUE") {
		t.Fatal("the ledger carries the marker at rest")
	}
	if !strings.Contains(string(data), "[REDACTED]") {
		t.Error("the marker was not masked")
	}

	var restored Ledger
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("the redacted ledger does not parse: %v", err)
	}
}

func TestTheLedgerIsReadableByTheUserAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the permissions of a file are not POSIX on Windows")
	}

	dir := t.TempDir()
	store := NewStore(dir)
	ledger := NewLedger("one")
	if err := store.SaveLedger(ledger); err != nil {
		t.Fatalf("SaveLedger: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, ledgerDir, "one.json"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 600", mode)
	}
}
