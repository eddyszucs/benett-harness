//go:build linux

package sandbox

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// legacyEnvRules is the pre-hardening name that carried the rules
// themselves in the environment. The launcher and the wrapper strip
// it wherever it appears, so a stale or forged value can never be read
// as rules.
const legacyEnvRules = "BENNETT_SANDBOX_RULES"

// maxSignedRulesBytes bounds one rules envelope read from the pipe.
const maxSignedRulesBytes = 1 << 20

// platformState is the state of a Linux sandbox. Landlock is applied per
// process by the launcher, so the parent keeps nothing across Wrap and
// Release. It does keep the ephemeral session keypair that signs the
// rules of every wrapped command: the private half never leaves this
// process, and the launcher receives only the public half.
type platformState struct {
	abi int

	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

// landlockABI returns the Landlock ABI version of the running kernel, or 0
// when Landlock is unavailable (an old kernel or a kernel without the LSM).
//
// landlock_create_ruleset(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION) is the
// documented ABI probe: it returns the version and creates no ruleset.
func landlockABI() int {
	r1, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	return int(r1)
}

// probePlatform checks that the kernel can enforce the requested level.
//
// A non-full level needs Landlock ABI 3 (Linux 6.2+), where TRUNCATE can be
// fenced; an older ABI could truncate files outside the writable roots.
// Turning the network off needs ABI 4 (Linux 6.7+), which is where the TCP
// bind/connect rules arrived. If either requirement is missing the session
// fails to build rather than run unsandboxed.
func probePlatform(level Level, network bool) (string, *platformState, error) {
	abi := landlockABI()
	if err := probeABI(level, network, abi); err != nil {
		return "", nil, err
	}
	pub, priv, err := newSandboxKeyPair()
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("landlock abi %d", abi), &platformState{abi: abi, pub: pub, priv: priv}, nil
}

// probeABI decides whether a Landlock ABI can enforce the requested level
// and network switch. It is pure so the decision is testable on any kernel.
func probeABI(level Level, network bool, abi int) error {
	if level == LevelFull {
		return nil
	}
	if abi < 1 {
		return errors.New(
			"the OS sandbox needs Landlock, which this kernel does not provide (Linux 5.13+ with CONFIG_SECURITY_LANDLOCK); pass --sandbox full to run without a sandbox")
	}
	if abi < 3 {
		return fmt.Errorf(
			"landlock ABI %d cannot fence truncate(2) writes (they need ABI 3, Linux 6.2+); pass --sandbox full to run without a sandbox", abi)
	}
	if !network && abi < 4 {
		return fmt.Errorf(
			"the network is off but Landlock ABI %d has no network rules (they need ABI 4, Linux 6.7+); set sandbox.network true or pass --sandbox full", abi)
	}
	return nil
}

// wrapPlatform rewrites the command to the hidden launcher subcommand of this
// binary. The launcher applies the rules and replaces itself with the
// original command, so the command keeps its stdio and its process group.
//
// The rules do not travel in the environment: they are signed with the
// session key and handed over a one-shot pipe the launcher inherits as
// an extra file. The environment carries only the public key and the
// descriptor number, both stripped before the payload runs, so nothing
// the payload inherits describes its own fence — and a payload that
// re-invokes the launcher cannot forge a signature under the session
// public key. The write runs on a goroutine: the envelope can exceed a
// pipe buffer, and the launcher is the reader that drains it.
func wrapPlatform(s *Sandbox, cmd *exec.Cmd) error {
	if len(cmd.Args) == 0 {
		return errors.New("the command has no arguments")
	}
	if s.platform == nil || len(s.platform.priv) == 0 {
		return errors.New("the sandbox has no signing key: refusing to wrap a command it cannot sign")
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the benett executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	encoded, err := encodeRules(s)
	if err != nil {
		return err
	}
	envelope, err := signSandboxRules(s.platform.priv, []byte(encoded))
	if err != nil {
		return err
	}
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create the sandbox rules pipe: %w", err)
	}
	go func() {
		_, _ = writeEnd.Write(envelope)
		_ = writeEnd.Close()
	}()

	original := append([]string(nil), cmd.Args...)
	if cmd.Path != "" {
		// The payload must execute the binary exec.Command resolved, not
		// look up argv[0] a second time in another directory.
		original[0] = cmd.Path
	}
	fd := 3 + len(cmd.ExtraFiles)
	cmd.Path = self
	cmd.Args = append([]string{self, Subcommand, "--"}, original...)
	cmd.ExtraFiles = append(cmd.ExtraFiles, readEnd)
	env := setEnv(cmd.Env, EnvRulesPubKey, hex.EncodeToString(s.platform.pub))
	env = setEnv(env, EnvRulesFD, strconv.Itoa(fd))
	cmd.Env = removeEnv(env, legacyEnvRules)
	return nil
}

// releasePlatform closes the parent's copy of the rules pipe: os/exec
// does not close ExtraFiles in the parent, and the launcher is the
// only reader — closing the read end also unblocks the writer
// goroutine with EPIPE if the launcher exited before reading. Wrap
// appended the pipe last, so only that entry is closed; a second
// Release finds it nil and does nothing.
func releasePlatform(_ *Sandbox, cmd *exec.Cmd) {
	if cmd == nil || len(cmd.ExtraFiles) == 0 {
		return
	}
	last := len(cmd.ExtraFiles) - 1
	if cmd.ExtraFiles[last] != nil {
		_ = cmd.ExtraFiles[last].Close()
		cmd.ExtraFiles[last] = nil
	}
}

// runLauncher applies the Landlock ruleset to the current process and execs
// the payload. Any error leaves the process dead with exit code 127: the
// payload never runs without the fence.
//
// A launcher invoked from inside an already-sandboxed payload refuses
// before it reads anything: the parent launcher sets no_new_privs
// before restricting itself, the bit is inherited across exec and
// cannot be cleared by the payload, so its presence proves the caller
// is (or descends from) a fenced command. A fenced command must not be
// able to raise its own level through any channel it controls —
// environment, inherited descriptors or a forged pipe reopened as one —
// so the re-invocation is refused outright. The benett parent process
// never sets the bit, so the legitimate wrap is unaffected; the cost is
// that a benett started inside a sandboxed shell cannot wrap its own
// shell commands, which fails loudly instead of silently unfenced.
func runLauncher(args []string) error {
	// PR_SET_NO_NEW_PRIVS and Landlock restrict_self are per-thread:
	// pin this goroutine to its OS thread so a preemption between
	// them cannot make the restrict fail spuriously. Never unlocked:
	// exec or exit ends the process.
	runtime.LockOSThread()
	if len(args) == 0 || args[0] != "--" {
		return fmt.Errorf("usage: %s -- <command> [args...]", Subcommand)
	}
	payload := args[1:]
	if len(payload) == 0 {
		return errors.New("the sandbox launcher has no command to run")
	}
	inside, err := noNewPrivsSet()
	if err != nil {
		return err
	}
	if inside {
		return errors.New("the sandbox launcher was invoked from an already-sandboxed process: a sandboxed command cannot raise its own sandbox rules")
	}
	rulesJSON, err := readSignedRules()
	if err != nil {
		return err
	}
	r, err := decodeRulesBytes(rulesJSON)
	if err != nil {
		return err
	}
	if err := applyRules(r); err != nil {
		return err
	}
	environment := removeEnv(os.Environ(), EnvRulesPubKey)
	environment = removeEnv(environment, EnvRulesFD)
	environment = removeEnv(environment, legacyEnvRules)
	return syscall.Exec(payload[0], payload, environment)
}

// noNewPrivsSet reports whether PR_SET_NO_NEW_PRIVS is in force for this
// process, through PR_GET_NO_NEW_PRIVS.
func noNewPrivsSet() (bool, error) {
	result, _, errno := unix.Syscall6(unix.SYS_PRCTL,
		uintptr(unix.PR_GET_NO_NEW_PRIVS), 0, 0, 0, 0, 0)
	if errno != 0 {
		return false, fmt.Errorf("read no_new_privs: %w", errno)
	}
	return result == 1, nil
}

// readSignedRules reads the signed rules envelope from the inherited
// pipe named by EnvRulesFD, verifies it under the session public key of
// EnvRulesPubKey, and closes the descriptor. The payload never inherits
// it: the launcher is its only reader.
func readSignedRules() ([]byte, error) {
	rawFD := strings.TrimSpace(os.Getenv(EnvRulesFD))
	if rawFD == "" {
		return nil, fmt.Errorf("the sandbox launcher has no rules descriptor (%s)", EnvRulesFD)
	}
	fd, err := strconv.Atoi(rawFD)
	if err != nil || fd < 3 {
		return nil, fmt.Errorf("the sandbox rules descriptor %q is not a valid inherited descriptor", rawFD)
	}
	pubHex := strings.TrimSpace(os.Getenv(EnvRulesPubKey))
	pub, err := hex.DecodeString(pubHex)
	if err != nil {
		return nil, fmt.Errorf("parse the sandbox public key: %w", err)
	}
	rulesFile := os.NewFile(uintptr(fd), "sandbox-rules")
	envelope, readErr := io.ReadAll(io.LimitReader(rulesFile, maxSignedRulesBytes+1))
	_ = rulesFile.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read the sandbox rules: %w", readErr)
	}
	if len(envelope) > maxSignedRulesBytes {
		return nil, fmt.Errorf("the signed sandbox rules exceed %d bytes", maxSignedRulesBytes)
	}
	return verifySandboxRules(ed25519.PublicKey(pub), envelope)
}

// applyRules creates a Landlock ruleset, allows reading everywhere, allows
// writing to the writable directories and denies TCP bind/connect when the
// network switch is off, then restricts the current process.
func applyRules(r rules) error {
	abi := landlockABI()
	if abi < 1 {
		return errors.New("landlock is not available on this kernel")
	}
	level, err := ParseLevel(string(r.Level))
	if err != nil {
		return err
	}
	if level == LevelFull {
		return nil
	}

	handledFS := landlockHandledFS(abi)
	var handledNet uint64
	if !r.Network {
		if abi < 4 {
			return fmt.Errorf("the network is off but Landlock ABI %d has no network rules", abi)
		}
		handledNet = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
	}

	attr := unix.LandlockRulesetAttr{Access_fs: handledFS, Access_net: handledNet}
	// Landlock grows its ruleset attribute structure with each ABI; the
	// kernel accepts any size from the first field up to its own struct,
	// so pass only the fields the running kernel knows.
	size := uintptr(8)
	if abi >= 4 {
		size = 16
	}
	if abi >= 6 {
		size = 24
	}
	rulesetFD, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(&attr)), size, 0)
	runtime.KeepAlive(&attr)
	if errno != 0 {
		return fmt.Errorf("create the Landlock ruleset: %w", errno)
	}
	defer unix.Close(int(rulesetFD))

	// Reading and executing stay open everywhere: the fence is about
	// writes and the network, not about reading the machine.
	readAccess := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR)
	if err := addPathRule(int(rulesetFD), "/", readAccess); err != nil {
		return fmt.Errorf("allow reading /: %w", err)
	}
	for _, dir := range r.Writable {
		if err := addWritableRule(int(rulesetFD), dir, handledFS); err != nil {
			return err
		}
	}

	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no_new_privs: %w", err)
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, rulesetFD, 0, 0)
	if errno != 0 {
		return fmt.Errorf("apply the Landlock ruleset: %w", errno)
	}
	return nil
}

// landlockHandledFS builds the file access mask for an ABI version. A kernel
// rejects a mask with a bit its ABI does not know, so the mask grows with
// the ABI: REFER arrived in ABI 2 and TRUNCATE in ABI 3. IOCTL_DEV (ABI 5)
// is deliberately not handled: it is not a write fence and handling it would
// break ioctls on terminals and devices.
func landlockHandledFS(abi int) uint64 {
	m := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE |
		unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM)
	if abi >= 2 {
		m |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		m |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	return m
}

// addWritableRule allows every handled access beneath a writable directory.
// A directory that does not exist yet (a GOCACHE that was never built) is
// skipped instead of failing every command of the session.
func addWritableRule(rulesetFD int, dir string, allowed uint64) error {
	stat, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("writable directory %s: %w", dir, err)
	}
	if !stat.IsDir() {
		return fmt.Errorf("the writable path %s is not a directory", dir)
	}
	if err := addPathRule(rulesetFD, dir, allowed); err != nil {
		return fmt.Errorf("allow writing %s: %w", dir, err)
	}
	return nil
}

// addPathRule adds one path-beneath rule to a Landlock ruleset.
func addPathRule(rulesetFD int, path string, allowed uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	rule := unix.LandlockPathBeneathAttr{
		Allowed_access: allowed,
		Parent_fd:      int32(fd),
	}
	_, _, errno := unix.Syscall(unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(rulesetFD),
		uintptr(unix.LANDLOCK_RULE_PATH_BENEATH),
		uintptr(unsafe.Pointer(&rule)))
	runtime.KeepAlive(&rule)
	if errno != 0 {
		return errno
	}
	return nil
}

// rules is the JSON document the Linux launcher reads from the signed
// envelope on its inherited pipe.
type rules struct {
	Level    Level    `json:"level"`
	Network  bool     `json:"network"`
	Writable []string `json:"writable"`
}

// encodeRules serializes the rules of a sandbox for the launcher.
func encodeRules(s *Sandbox) (string, error) {
	data, err := json.Marshal(rules{Level: s.Level, Network: s.Network, Writable: s.Writable})
	if err != nil {
		return "", fmt.Errorf("encode the sandbox rules: %w", err)
	}
	return string(data), nil
}

// decodeRulesBytes parses a verified rules document.
func decodeRulesBytes(raw []byte) (rules, error) {
	var r rules
	if err := json.Unmarshal(raw, &r); err != nil {
		return rules{}, fmt.Errorf("parse the sandbox rules: %w", err)
	}
	if r.Level == "" {
		return rules{}, errors.New("the sandbox rules name no level")
	}
	return r, nil
}

// setEnv sets an environment variable in an explicit environment list,
// replacing an existing entry. A nil list means the environment of the
// process, as exec.Cmd does.
func setEnv(env []string, name, value string) []string {
	if env == nil {
		env = os.Environ()
	}
	prefix := name + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}

// removeEnv returns the environment list without the named variable.
func removeEnv(env []string, name string) []string {
	prefix := name + "="
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return out
}
