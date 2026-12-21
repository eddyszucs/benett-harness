// System notifications and the terminal chime.
//
// A notification fires only while the terminal is unfocused: a focused
// terminal is already in front of the user, and a notification for
// something on the visible screen is noise. Each event has its own toggle
// (run finished, approval or plan presented, error, subagent complete),
// and the chime and the OS notification are independent switches.
//
// Delivery uses the configured command (run in the platform shell with
// BENNETT_NOTIFY_KIND, BENNETT_NOTIFY_TITLE and BENNETT_NOTIFY_BODY in its
// environment) or the per-platform default: osascript on macOS,
// notify-send on Linux when it is installed, and a PowerShell toast on
// Windows. The title and body of the Windows toast travel through the
// environment and are never interpolated into the script text, so no value
// can change the script.

package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Notification event kinds.
const (
	notifyKindFinish   = "finish"
	notifyKindApproval = "approval"
	notifyKindError    = "error"
	notifyKindSubagent = "subagent"
)

// notifyCommandTimeout is how long a notification command may take.
const notifyCommandTimeout = 5 * time.Second

// NotificationOptions is the resolved notification configuration of a
// session.
type NotificationOptions struct {
	// Enabled switches notifications on.
	Enabled bool
	// Sound switches the terminal bell on.
	Sound bool
	// Command overrides the platform notification program.
	Command string
	// OnFinish notifies when a run finishes while the user is not
	// looking.
	OnFinish bool
	// OnApproval notifies when an approval or plan modal is presented.
	OnApproval bool
	// OnError notifies when a run fails.
	OnError bool
	// OnSubagent notifies when a subagent completes.
	OnSubagent bool
}

// notifyResultMsg carries the outcome of a notification delivery.
type notifyResultMsg struct {
	err error
	// report says whether the error should be reported to the user. A
	// failure of the platform default notification is ignored; a failure
	// of the configured command is reported once.
	report bool
}

// notify delivers one notification: the gate is checked first, then a test
// seam when one is installed, and otherwise the bell rings here and the OS
// notification becomes a command that runs off the interface goroutine.
func (m *model) notify(kind, title, body string) tea.Cmd {
	opts := m.opts.Notifications
	if !opts.Enabled || m.focused || !notificationEventEnabled(opts, kind) {
		return nil
	}
	if m.notifyFn != nil {
		return m.notifyFn(kind, title, body)
	}

	if opts.Sound && m.bell != nil {
		m.bell()
	}

	env := map[string]string{
		"BENNETT_NOTIFY_KIND":  kind,
		"BENNETT_NOTIFY_TITLE": title,
		"BENNETT_NOTIFY_BODY":  body,
	}

	if command := strings.TrimSpace(opts.Command); command != "" {
		runner := m.notifyRunner
		if runner == nil {
			runner = defaultNotifyCommandRunner
		}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), notifyCommandTimeout)
			defer cancel()
			err := runner(ctx, command, env)
			return notifyResultMsg{err: err, report: true}
		}
	}

	name, args, ok := notifyCommandFor(runtime.GOOS, title, body)
	if !ok {
		return nil
	}
	if _, err := exec.LookPath(name); err != nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), notifyCommandTimeout)
		defer cancel()
		_, _, err := runProgramCommand(ctx, name, args, env, "")
		return notifyResultMsg{err: err, report: false}
	}
}

// notificationsEnabled reports whether notifications are switched on for
// the session, for the status bar segment.
func (m *model) notificationsEnabled() bool {
	return m.opts.Notifications.Enabled
}

// notificationEventEnabled reports whether the toggle of an event is on.
func notificationEventEnabled(opts NotificationOptions, kind string) bool {
	switch kind {
	case notifyKindFinish:
		return opts.OnFinish
	case notifyKindApproval:
		return opts.OnApproval
	case notifyKindError:
		return opts.OnError
	case notifyKindSubagent:
		return opts.OnSubagent
	}
	return false
}

// defaultNotifyCommandRunner runs the configured notification command in
// the platform shell.
func defaultNotifyCommandRunner(ctx context.Context, command string, env map[string]string) error {
	_, _, err := runShellScript(ctx, command, "", env, "")
	return err
}

// applyNotifyResult reports a failed notification command once.
func (m *model) applyNotifyResult(msg notifyResultMsg) {
	if msg.err == nil || !msg.report {
		return
	}
	if m.notifyFailed == nil {
		m.notifyFailed = map[string]bool{}
	}
	key := stripControlSequences(msg.err.Error())
	if m.notifyFailed[key] {
		return
	}
	m.notifyFailed[key] = true
	m.conv.addNote("notifications: " + key)
	m.scroll = 0
}

// ringBell writes the ASCII bell byte to standard output.
//
// The alt-screen renderer owns the screen, but BEL is a terminal control
// outside the rendered frame; writing it directly is the portable way to
// make the terminal chime without a screen redraw.
func ringBell() {
	_, _ = io.WriteString(os.Stdout, "\a")
}

// notifyCommandFor returns the platform default notification invocation
// for an operating system. The third value is false when there is no
// default for that platform.
//
// The title and the body of the Windows toast are not part of the script:
// the script reads them from the environment variables the caller sets.
func notifyCommandFor(goos, title, body string) (name string, args []string, ok bool) {
	switch goos {
	case "darwin":
		script := fmt.Sprintf("display notification %s with title %s",
			appleScriptString(body), appleScriptString(title))
		return "osascript", []string{"-e", script}, true
	case "linux":
		return "notify-send", []string{title, body}, true
	case "windows":
		return "powershell", []string{"-NoProfile", "-NonInteractive", "-Command", windowsToastScript}, true
	default:
		return "", nil, false
	}
}

// appleScriptString quotes a value as an AppleScript string literal.
func appleScriptString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	return `"` + s + `"`
}

// windowsToastScript shows a Windows toast with the title and body read
// from the environment. The try/catch keeps a missing notification runtime
// from surfacing as a dialog or a non-zero exit that matters.
const windowsToastScript = `
$ErrorActionPreference = 'SilentlyContinue'
try {
  [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
  [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
  $template = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
  $nodes = $template.GetElementsByTagName('text')
  $nodes.Item(0).AppendChild($template.CreateTextNode($env:BENNETT_NOTIFY_TITLE)) | Out-Null
  $nodes.Item(1).AppendChild($template.CreateTextNode($env:BENNETT_NOTIFY_BODY)) | Out-Null
  $toast = [Windows.UI.Notifications.ToastNotification]::new($template)
  [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('benett').Show($toast)
} catch { exit 1 }
`
