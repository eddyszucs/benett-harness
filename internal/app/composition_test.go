package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// writeProjectConfig writes the configuration of a project.
//
// The file lives in the directory of the project, because that is where the
// harness looks for it.
func writeProjectConfig(t *testing.T, work, body string) {
	t.Helper()

	projectDir := filepath.Join(work, config.DirName)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("create the project directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "config.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write the project configuration: %v", err)
	}
}

// TestBuildWiresTheSession checks the facts of the session that is built.
//
// The composition root is the only place that knows every other package, so
// the session it hands over is the contract of the whole harness.
func TestBuildWiresTheSession(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	// The identifier of the session names the transcript on the disk: the
	// identifier is what --resume takes.
	if sess.SessionID == "" {
		t.Fatal("the session has no identifier")
	}
	path := sess.Store.Path(sess.SessionID)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the transcript %s is not there: %v", path, err)
	}

	// The mode of the session is the mode of the policy, and the mode
	// changes while the session runs.
	if got := sess.Mode(); got != string(permission.ModeDefault) {
		t.Errorf("the mode is %q, want %q", got, permission.ModeDefault)
	}

	// The task list of the model starts empty, and the tool and the panel
	// share it.
	if items := sess.Todos.Items(); len(items) != 0 {
		t.Errorf("the task list holds %d items, want none", len(items))
	}

	// The session knows the model it talks to and the window of that
	// model: the two drive the request and the compaction.
	if sess.Model != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("the model is %q, want %q", sess.Model, "minimax/MiniMax-M3.1-Flash")
	}
	if sess.ContextWindow != 1000000 {
		t.Errorf("the context window is %d, want 1000000", sess.ContextWindow)
	}

	// The provider of the session is the one of the model.
	if got := sess.Provider.Name(); got != "anthropic" {
		t.Errorf("the provider is %q, want %q", got, "anthropic")
	}
}

// TestBuildResolvesThePathsOfTheConfiguration checks the locations the
// session reads and writes.
//
// The paths are the promise the harness makes to the user: the configuration
// of the user lives in the home directory, the one of the project in the
// directory the session runs in.
func TestBuildResolvesThePathsOfTheConfiguration(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	userDir := filepath.Join(home, config.DirName)
	projectDir := filepath.Join(work, config.DirName)

	cases := []struct {
		name string
		got  string
		want string
	}{
		{name: "the user directory", got: sess.Paths.UserDir, want: userDir},
		{name: "the project directory", got: sess.Paths.ProjectDir, want: projectDir},
		{name: "the working directory", got: sess.Paths.WorkDir, want: work},
		{name: "the configuration of the user", got: sess.Paths.UserConfigFile(), want: filepath.Join(userDir, "config.json")},
		{name: "the configuration of the project", got: sess.Paths.ProjectConfigFile(), want: filepath.Join(projectDir, "config.json")},
		{name: "the transcripts", got: sess.Paths.SessionsDir(), want: filepath.Join(userDir, "sessions")},
		{name: "the prompts of the user", got: sess.Paths.PromptsDir(), want: filepath.Join(userDir, "prompts")},
		{name: "the skills of the user", got: sess.Paths.UserSkillsDir(), want: filepath.Join(userDir, "skills")},
		{name: "the skills of the project", got: sess.Paths.ProjectSkillsDir(), want: filepath.Join(projectDir, "skills")},
		{name: "the agents of the user", got: sess.Paths.UserAgentsDir(), want: filepath.Join(userDir, "agents")},
		{name: "the agents of the project", got: sess.Paths.ProjectAgentsDir(), want: filepath.Join(projectDir, "agents")},
		{name: "the servers of the user", got: sess.Paths.UserMCPServersFile(), want: filepath.Join(userDir, ".mcp.json")},
		{name: "the servers of the project", got: sess.Paths.ProjectMCPServersFile(), want: filepath.Join(projectDir, ".mcp.json")},
		{name: "the plugins of the user", got: sess.Paths.UserPluginsDir(), want: filepath.Join(userDir, "plugins")},
		{name: "the plugins of the project", got: sess.Paths.ProjectPluginsDir(), want: filepath.Join(projectDir, "plugins")},
		{name: "the hooks of the user", got: sess.Paths.UserHooksFile(), want: filepath.Join(userDir, "hooks", "hooks.json")},
		{name: "the hooks of the project", got: sess.Paths.ProjectHooksFile(), want: filepath.Join(projectDir, "hooks", "hooks.json")},
		{name: "the global allowlist", got: sess.Paths.UserAllowlistFile(), want: filepath.Join(userDir, "permissions.json")},
		{name: "the policy of the project", got: sess.Paths.ProjectAllowlistFile(), want: filepath.Join(projectDir, "permissions.json")},
		{name: "the personal allowlist of the project", got: sess.Paths.LocalAllowlistFile(), want: filepath.Join(projectDir, "permissions.local.json")},
		{name: "the system prompt of the user", got: sess.Paths.UserPromptFile("system"), want: filepath.Join(userDir, "prompts", "system.md")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("the path is %q, want %q", tc.got, tc.want)
			}
		})
	}
}

// TestBuildFailsWhenTheSessionCannotBeBuilt checks the failures of the
// composition root.
//
// A session that cannot be built is a session that does not start: the user
// has to read what is missing, and the message has to name it.
func TestBuildFailsWhenTheSessionCannotBeBuilt(t *testing.T) {
	home, _ := appTestEnv(t)

	cases := []struct {
		name string
		// model is the model the session is built for.
		model string
		// key is the API key of the provider of the model. Empty means
		// that the key is missing from the environment.
		key string
		// permissionMode is the mode the session runs in.
		permissionMode string
		// config is the configuration of the project.
		config string
		// userConfig is the configuration of the user.
		userConfig string
		want       string
	}{
		{
			name:  "a missing key",
			model: "minimax/MiniMax-M3.1-Flash",
			want:  "MINIMAX_API_KEY",
		},
		{
			name:  "an unknown model",
			model: "nosuch/model",
			key:   "test-key",
			want:  "unknown provider",
		},
		{
			name:  "an unknown api type",
			model: "broken/model",
			key:   "test-key",
			userConfig: `{"providers":{"broken":{"api_type":"nonsense","base_url":"http://127.0.0.1",` +
				`"api_key_env":"MINIMAX_API_KEY"}}}`,
			want: "nonsense",
		},
		{
			name:           "a permission mode that does not exist",
			model:          "minimax/MiniMax-M3.1-Flash",
			key:            "test-key",
			permissionMode: "nonsense",
			want:           "permission mode",
		},
		{
			name:   "a configuration file that does not parse",
			model:  "minimax/MiniMax-M3.1-Flash",
			key:    "test-key",
			config: `{"model":`,
			want:   "parse config",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MINIMAX_API_KEY", tc.key)

			work := t.TempDir()
			if tc.config != "" {
				writeProjectConfig(t, work, tc.config)
			}
			if tc.userConfig != "" {
				writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), tc.userConfig)
			}

			_, err := Build(Options{
				Model:          tc.model,
				WorkDir:        work,
				PermissionMode: tc.permissionMode,
				TrustedProject: true,
			})
			if err == nil {
				t.Fatal("Build returned no error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not hold %q", err, tc.want)
			}
		})
	}
}

// TestBuildWarnsWhenTheSearchOfTheHarnessHasNoKey checks the warning of a
// search the session cannot answer.
//
// A search without a key is a request that cannot be answered, and the
// session says so instead of offering a tool that always fails.
func TestBuildWarnsWhenTheSearchOfTheHarnessHasNoKey(t *testing.T) {
	cases := []struct {
		name string
		key  string
		// wantTool says that the tool of the search is registered.
		wantTool bool
	}{
		{name: "without a key", key: ""},
		{name: "with a key", key: "the-search-key", wantTool: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			appTestEnv(t)
			t.Setenv("MINIMAX_API_KEY", "test-key")
			t.Setenv("BRAVE_SEARCH_API_KEY", tc.key)

			work := t.TempDir()
			writeProjectConfig(t, work, `{"providers":{"minimax":{"web_search":"harness"}}}`)

			sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work, TrustedProject: true})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			defer sess.Close("test")

			hasTool := false
			for _, name := range sess.Tools.Names() {
				if name == "web_search" {
					hasTool = true
				}
			}
			if hasTool != tc.wantTool {
				t.Errorf("the tool of the search is registered = %v, want %v", hasTool, tc.wantTool)
			}

			if tc.wantTool {
				if len(sess.Warnings) != 0 {
					t.Errorf("the session holds the warnings %v, want none", sess.Warnings)
				}
				return
			}

			if len(sess.Warnings) != 1 {
				t.Fatalf("the session holds %d warnings, want 1: %v", len(sess.Warnings), sess.Warnings)
			}
			if !strings.Contains(sess.Warnings[0].Error(), "BRAVE_SEARCH_API_KEY") {
				t.Errorf("the warning %q does not name the environment variable to set", sess.Warnings[0])
			}
		})
	}
}

// TestBuildFailsWhenAnAllowlistCannotBeRead checks the allowlist of the
// project.
//
// The allowlist is a policy the user wrote: a policy that cannot be read is
// a policy that cannot be honored, and the session does not start on a guess.
func TestBuildFailsWhenAnAllowlistCannotBeRead(t *testing.T) {
	appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	work := t.TempDir()
	projectDir := filepath.Join(work, config.DirName)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("create the project directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "permissions.json"), []byte(`{"allow":`), 0o644); err != nil {
		t.Fatalf("write the allowlist: %v", err)
	}

	_, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work, TrustedProject: true})
	if err == nil {
		t.Fatal("Build returned no error")
	}
	if !strings.Contains(err.Error(), "parse allowlist") {
		t.Errorf("the error %q does not say that the allowlist cannot be read", err)
	}
}

// TestBuildReportsHooksThatCannotBeRead checks the hooks of the project.
//
// A hook that cannot run is a check that does not happen: the session says
// so and carries on, because a broken hooks.json must not take the session
// down.
func TestBuildReportsHooksThatCannotBeRead(t *testing.T) {
	appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	work := t.TempDir()
	hooksDir := filepath.Join(work, config.DirName, "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatalf("create the hooks directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "hooks.json"), []byte(`{"hooks":`), 0o644); err != nil {
		t.Fatalf("write the hooks: %v", err)
	}

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work, TrustedProject: true})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	if len(sess.HookWarnings) != 1 {
		t.Fatalf("the session holds %d warnings, want 1: %v", len(sess.HookWarnings), sess.HookWarnings)
	}
	if !strings.Contains(sess.HookWarnings[0].Error(), "parse hooks") {
		t.Errorf("the warning %q does not say that the hooks cannot be read", sess.HookWarnings[0])
	}
}

// TestBuildReportsAMissingSessionToResume checks the resume of a session
// that does not exist.
//
// There is no session to continue, and the session does not start a new one
// in its place: a resume that quietly starts something else is a lie.
func TestBuildReportsAMissingSessionToResume(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	empty := ""
	_, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
		Resume:  &empty,
	})
	if err == nil {
		t.Fatal("Build returned no error although there is no session to resume")
	}
	if !strings.Contains(err.Error(), "session") {
		t.Errorf("the error %q does not name the session", err)
	}
}

// TestBuildClosesTheTranscriptWithTheReason checks that the end of a
// session is written down.
//
// A transcript that is read later tells a finished session from one that
// died, and the reason says which one it was.
func TestBuildClosesTheTranscriptWithTheReason(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	sess.Close("completed")
	// A second close writes nothing: the transcript of a session holds
	// one end, not two.
	sess.Close("completed")

	transcript, err := sess.Store.Open(sess.SessionID)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(transcript.Events) == 0 {
		t.Fatal("the transcript holds no event")
	}

	last := transcript.Events[len(transcript.Events)-1]
	if last.Type != session.EventSessionEnd {
		t.Errorf("the last event is %q, want %q", last.Type, session.EventSessionEnd)
	}
	if last.Session == nil {
		t.Fatal("the last event holds no information about the session")
	}
	if last.Session.Reason != "completed" {
		t.Errorf("the reason is %q, want %q", last.Session.Reason, "completed")
	}

	ends := 0
	for _, ev := range transcript.Events {
		if ev.Type == session.EventSessionEnd {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("the transcript holds %d ends, want 1", ends)
	}
}
