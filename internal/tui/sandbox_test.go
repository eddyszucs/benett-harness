package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestStatusBarShowsTheSandboxSegment(t *testing.T) {
	m := newTestModel(t)
	m.permissionsFn = func() PermissionsInfo {
		return PermissionsInfo{SandboxLevel: "workspace-write", SandboxCapability: "landlock abi 4"}
	}
	line := m.statusLine(140)
	if !strings.Contains(line, "sandbox:workspace-write") {
		t.Errorf("the status bar = %q, want the sandbox segment", line)
	}
	if strings.Contains(line, "degraded") {
		t.Errorf("the status bar = %q, want no degraded label for a full fence", line)
	}

	m.permissionsFn = func() PermissionsInfo {
		return PermissionsInfo{SandboxLevel: "workspace-write", SandboxCapability: "windows: degraded (privilege strip only)"}
	}
	line = m.statusLine(160)
	if !strings.Contains(line, "sandbox:workspace-write (degraded)") {
		t.Errorf("the status bar = %q, want the degraded label on Windows", line)
	}
}

func TestStatusBarHidesTheSandboxAtFullAndWhenUnset(t *testing.T) {
	m := newTestModel(t)
	m.permissionsFn = func() PermissionsInfo {
		return PermissionsInfo{SandboxLevel: "full", SandboxCapability: "none (full)"}
	}
	if line := m.statusLine(140); strings.Contains(line, "sandbox:") {
		t.Errorf("the status bar = %q, want no sandbox segment at full", line)
	}

	m.permissionsFn = func() PermissionsInfo { return PermissionsInfo{} }
	if line := m.statusLine(140); strings.Contains(line, "sandbox:") {
		t.Errorf("the status bar = %q, want no sandbox segment when unset", line)
	}
}

func TestPermissionsModalShowsTheSandbox(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	info := testPermissionsInfo(t)
	info.SandboxLevel = "workspace-write"
	info.SandboxCapability = "landlock abi 4"
	m.permissionsFn = func() PermissionsInfo { return info }

	sendPrompt(t, m, "/permissions")
	if m.permissions == nil {
		t.Fatal("the permissions modal did not open")
	}
	box := strings.Join(m.permissionsBox(100), "\n")
	want := "sandbox: workspace-write (landlock abi 4)"
	if !strings.Contains(box, want) {
		t.Errorf("the permissions modal does not show %q:\n%s", want, box)
	}
}
