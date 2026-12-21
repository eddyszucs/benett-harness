//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// platformState holds the restricted tokens created for wrapped commands.
// The token is closed by Release once the process has been created.
type platformState struct {
	mu     sync.Mutex
	tokens map[*exec.Cmd]windows.Token
}

// disableMaxPrivilege is the CreateRestrictedToken flag that removes every
// privilege from the new token (DISABLE_MAX_PRIVILEGE).
const disableMaxPrivilege = 0x1

var (
	advapi32                  = windows.NewLazySystemDLL("advapi32.dll")
	procCreateRestrictedToken = advapi32.NewProc("CreateRestrictedToken")
)

// probePlatform checks that the Windows sandbox can enforce the requested
// level.
//
// A restricted token strips privileges but a token alone cannot fence
// same-user ACL writes and it does not fence the network. Only workspace-write
// is accepted, reported as degraded: the level is recorded and the capability
// says what it got (stripped privileges, writes outside the workspace and
// network access not fenced). Read-only is an error because the platform
// cannot enforce it, and the session fails to build rather than run without
// the fence it asked for.
func probePlatform(level Level, network bool) (string, *platformState, error) {
	if level == LevelReadOnly {
		return "", nil, errors.New(
			"the Windows sandbox cannot enforce the read-only level (a restricted token does not fence filesystem writes); pass --sandbox full to run without a sandbox")
	}
	return "windows: degraded (privilege strip only)", &platformState{}, nil
}

// createRestrictedToken creates a restricted copy of the process token with
// every privilege removed.
func createRestrictedToken() (windows.Token, error) {
	// TOKEN_ASSIGN_PRIMARY is what CreateProcessAsUser requires on the
	// restricted token: CreateRestrictedToken hands back a handle with the
	// access rights of the existing token, so the source is opened with it
	// as well (with TOKEN_IMPERSONATE, which CreateProcessAsUser also
	// opens on the caller's token).
	var current windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_IMPERSONATE,
		&current); err != nil {
		return 0, fmt.Errorf("open the process token: %w", err)
	}
	defer func() { _ = windows.CloseHandle(windows.Handle(current)) }()

	var restricted windows.Token
	r1, _, callErr := procCreateRestrictedToken.Call(
		uintptr(current),
		uintptr(disableMaxPrivilege),
		0, 0, // SidsToDisable
		0, 0, // PrivilegesToDelete
		0, 0, // SidsToRestrict
		uintptr(unsafe.Pointer(&restricted)),
	)
	if r1 == 0 {
		return 0, fmt.Errorf("CreateRestrictedToken: %w", callErr)
	}
	return restricted, nil
}

// wrapPlatform spawns the command under a restricted token.
func wrapPlatform(s *Sandbox, cmd *exec.Cmd) error {
	token, err := createRestrictedToken()
	if err != nil {
		return fmt.Errorf("create the restricted token: %w", err)
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Token = syscall.Token(uintptr(token))

	s.platform.mu.Lock()
	if s.platform.tokens == nil {
		s.platform.tokens = map[*exec.Cmd]windows.Token{}
	}
	if old, ok := s.platform.tokens[cmd]; ok {
		_ = windows.CloseHandle(windows.Handle(old))
	}
	s.platform.tokens[cmd] = token
	s.platform.mu.Unlock()
	return nil
}

// releasePlatform closes the token of a command after Start. A second
// Release of the same command finds nothing and is a no-op.
func releasePlatform(s *Sandbox, cmd *exec.Cmd) {
	s.platform.mu.Lock()
	token, ok := s.platform.tokens[cmd]
	if ok {
		delete(s.platform.tokens, cmd)
	}
	s.platform.mu.Unlock()
	if ok {
		_ = windows.CloseHandle(windows.Handle(token))
	}
}

// runLauncher is unused on Windows: the __sandbox launcher is the Linux
// mechanism.
func runLauncher([]string) error {
	return errors.New("the sandbox launcher is only used on Linux")
}
