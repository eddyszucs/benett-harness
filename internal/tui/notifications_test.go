package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// notificationsOn returns a model with every notification event enabled.
func notificationsOn(t *testing.T) *model {
	t.Helper()
	m := newTestModel(t)
	m.opts.Notifications = NotificationOptions{
		Enabled:    true,
		Sound:      true,
		OnFinish:   true,
		OnApproval: true,
		OnError:    true,
		OnSubagent: true,
	}
	m.focused = false
	return m
}

// recordNotifications installs the notification seam and returns the kinds
// it saw.
func recordNotifications(m *model) *[]string {
	var kinds []string
	m.notifyFn = func(kind, title, body string) tea.Cmd {
		kinds = append(kinds, kind)
		return nil
	}
	return &kinds
}

// backgroundTab appends a second tab and makes it a background tab.
func backgroundTab(t *testing.T, m *model) *tab {
	t.Helper()
	other := m.newOpenedTab(&OpenedSession{SessionID: "bg", Title: "background"}, "background")
	m.tabs = append(m.tabs, other)
	return other
}

func TestNotificationsFireOnlyWhileBlurred(t *testing.T) {
	cases := []struct {
		name    string
		focused bool
		want    int
	}{
		{name: "focused terminal is silent", focused: true, want: 0},
		{name: "blurred terminal notifies", focused: false, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := notificationsOn(t)
			m.focused = tc.focused
			kinds := recordNotifications(m)
			m.Update(runFinishedMsg{})
			if got := len(*kinds); got != tc.want {
				t.Fatalf("notifications = %v (%d), want %d", *kinds, got, tc.want)
			}
		})
	}
}

func TestNotificationsRespectTheEnabledSwitchAndEventToggles(t *testing.T) {
	t.Run("enabled off is silent", func(t *testing.T) {
		m := notificationsOn(t)
		m.opts.Notifications.Enabled = false
		kinds := recordNotifications(m)
		m.Update(runFinishedMsg{})
		if len(*kinds) != 0 {
			t.Fatalf("notifications = %v, want none when disabled", *kinds)
		}
	})

	t.Run("an event switched off is silent", func(t *testing.T) {
		m := notificationsOn(t)
		m.opts.Notifications.OnError = false
		kinds := recordNotifications(m)
		m.Update(errorMsg{err: errString("failed")})
		if len(*kinds) != 0 {
			t.Fatalf("notifications = %v, want none when on_error is off", *kinds)
		}
	})

	t.Run("the other events still fire", func(t *testing.T) {
		m := notificationsOn(t)
		m.opts.Notifications.OnError = false
		kinds := recordNotifications(m)
		m.running = true
		m.Update(runFinishedMsg{})
		if len(*kinds) != 1 || (*kinds)[0] != notifyKindFinish {
			t.Fatalf("notifications = %v, want the finish event", *kinds)
		}
	})
}

func TestNotificationsAtTheFourFirePoints(t *testing.T) {
	t.Run("background run finished", func(t *testing.T) {
		m := notificationsOn(t)
		other := backgroundTab(t, m)
		kinds := recordNotifications(m)
		m.Update(tabEventMsg{tab: other, msg: runFinishedMsg{}})
		if len(*kinds) != 1 || (*kinds)[0] != notifyKindFinish {
			t.Fatalf("notifications = %v, want finish", *kinds)
		}
		if !other.unread {
			t.Error("the background tab was not marked unread")
		}
	})

	t.Run("error message", func(t *testing.T) {
		m := notificationsOn(t)
		kinds := recordNotifications(m)
		m.Update(errorMsg{err: errString("boom")})
		if len(*kinds) != 1 || (*kinds)[0] != notifyKindError {
			t.Fatalf("notifications = %v, want error", *kinds)
		}
	})

	t.Run("approval presented", func(t *testing.T) {
		m := notificationsOn(t)
		m.running = true
		kinds := recordNotifications(m)
		m.Update(approvalRequestMsg{
			call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "ls"}},
			respond: make(chan approvalResponse, 1),
		})
		if len(*kinds) != 1 || (*kinds)[0] != notifyKindApproval {
			t.Fatalf("notifications = %v, want approval", *kinds)
		}
	})

	t.Run("plan presented counts as approval", func(t *testing.T) {
		m := notificationsOn(t)
		m.running = true
		kinds := recordNotifications(m)
		m.Update(planRequestMsg{plan: "the plan", respond: make(chan bool, 1)})
		if len(*kinds) != 1 || (*kinds)[0] != notifyKindApproval {
			t.Fatalf("notifications = %v, want approval for the plan", *kinds)
		}
	})

	t.Run("subagent finished on a background tab", func(t *testing.T) {
		m := notificationsOn(t)
		other := backgroundTab(t, m)
		kinds := recordNotifications(m)
		m.Update(tabEventMsg{tab: other, msg: subagentFinishedMsg{
			name:  "reviewer",
			usage: provider.Usage{InputTokens: 1},
		}})
		if len(*kinds) != 1 || (*kinds)[0] != notifyKindSubagent {
			t.Fatalf("notifications = %v, want subagent", *kinds)
		}
		if !other.unread {
			t.Error("the background tab was not marked unread by the finished subagent")
		}
	})
}

func TestNotificationDeliveryRingsBellAndRunsCommandWithEnv(t *testing.T) {
	m := notificationsOn(t)
	m.opts.Notifications.Command = "notify-script"
	bell := 0
	m.bell = func() { bell++ }

	var gotCommand string
	var gotEnv map[string]string
	m.notifyRunner = func(_ context.Context, command string, env map[string]string) error {
		gotCommand, gotEnv = command, env
		return nil
	}

	cmd := m.notify(notifyKindFinish, "the title", "the body")
	if cmd == nil {
		t.Fatal("a notification produced no command")
	}
	if bell != 1 {
		t.Fatalf("bell rang %d times, want once", bell)
	}
	msg := cmd()
	if res, ok := msg.(notifyResultMsg); !ok || res.err != nil {
		t.Fatalf("notification command returned %#v", msg)
	}
	if gotCommand != "notify-script" {
		t.Errorf("command = %q, want notify-script", gotCommand)
	}
	if gotEnv["BENNETT_NOTIFY_KIND"] != notifyKindFinish ||
		gotEnv["BENNETT_NOTIFY_TITLE"] != "the title" ||
		gotEnv["BENNETT_NOTIFY_BODY"] != "the body" {
		t.Errorf("env = %v, want the kind, title and body", gotEnv)
	}
}

func TestNotificationSoundCanBeSwitchedOff(t *testing.T) {
	m := notificationsOn(t)
	m.opts.Notifications.Sound = false
	m.opts.Notifications.Command = "notify-script"
	bell := 0
	m.bell = func() { bell++ }
	m.notifyRunner = func(context.Context, string, map[string]string) error { return nil }

	cmd := m.notify(notifyKindFinish, "t", "b")
	if cmd == nil {
		t.Fatal("the notification command did not run without sound")
	}
	if bell != 0 {
		t.Fatalf("bell rang %d times, want silent", bell)
	}
}

func TestNotificationCommandFailureIsReportedOnce(t *testing.T) {
	m := notificationsOn(t)
	m.Update(notifyResultMsg{err: errString("notify failed"), report: true})
	m.Update(notifyResultMsg{err: errString("notify failed"), report: true})
	lines := conversationLines(m)
	if got := strings.Count(lines, "notifications: notify failed"); got != 1 {
		t.Errorf("the failure was reported %d times, want once:\n%s", got, lines)
	}
	// A failure of the platform default notification is not reported.
	m.Update(notifyResultMsg{err: errString("default failed"), report: false})
	if lines := conversationLines(m); strings.Contains(lines, "default failed") {
		t.Errorf("a silent platform failure was reported:\n%s", lines)
	}
}

func TestNotifyCommandForPlatforms(t *testing.T) {
	cases := []struct {
		name       string
		goos       string
		title      string
		body       string
		wantOK     bool
		wantName   string
		wantArgs   int
		wantScript string
	}{
		{name: "darwin uses osascript", goos: "darwin", title: `Ti"tle`, body: "Bo\\dy", wantOK: true, wantName: "osascript", wantArgs: 2},
		{name: "linux uses notify-send", goos: "linux", title: "Title", body: "Body", wantOK: true, wantName: "notify-send", wantArgs: 2},
		{name: "windows uses a powershell toast", goos: "windows", title: "Title", body: "Body", wantOK: true, wantName: "powershell", wantArgs: 4, wantScript: "BENNETT_NOTIFY_TITLE"},
		{name: "unknown platform has none", goos: "plan9", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, args, ok := notifyCommandFor(tc.goos, tc.title, tc.body)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if name != tc.wantName {
				t.Errorf("name = %q, want %q", name, tc.wantName)
			}
			if len(args) != tc.wantArgs {
				t.Errorf("args = %v, want %d entries", args, tc.wantArgs)
			}
			if tc.wantScript != "" {
				if !strings.Contains(args[len(args)-1], tc.wantScript) {
					t.Errorf("script does not read the environment:\n%s", args[len(args)-1])
				}
				if strings.Contains(args[len(args)-1], tc.title) || strings.Contains(args[len(args)-1], tc.body) {
					t.Errorf("title or body was interpolated into the script:\n%s", args[len(args)-1])
				}
			}
		})
	}
}

func TestDarwinNotificationEscapesAppleScript(t *testing.T) {
	_, args, ok := notifyCommandFor("darwin", `say "hi"`, `a\b`)
	if !ok || len(args) != 2 {
		t.Fatalf("args = %v", args)
	}
	if !strings.Contains(args[1], `\"hi\"`) {
		t.Errorf("quotes were not escaped: %s", args[1])
	}
	if !strings.Contains(args[1], `a\\b`) {
		t.Errorf("backslash was not escaped: %s", args[1])
	}
}

func TestStatusBarShowsNotifySegment(t *testing.T) {
	m := newTestModel(t)
	m.width = 200
	m.height = 24
	if strings.Contains(m.statusLine(200), "notify") {
		t.Error("the status bar shows notify while notifications are off")
	}
	m.opts.Notifications.Enabled = true
	if !strings.Contains(m.statusLine(200), "notify") {
		t.Errorf("the status bar does not show notify when notifications are on:\n%s", m.statusLine(200))
	}
}
