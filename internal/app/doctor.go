package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/trust"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// ProbeFunc reaches a URL for the reachability check. Any HTTP response is a
// reachable endpoint, whatever its status code; an error is unreachable.
type ProbeFunc func(ctx context.Context, url string) (statusCode int, latency time.Duration, err error)

// doctorProbeTimeout bounds one reachability probe.
const doctorProbeTimeout = 5 * time.Second

// defaultProbe is the real reachability probe: an HTTP GET with a five
// second timeout. Any response, 401 included, means the endpoint answered.
func defaultProbe(ctx context.Context, url string) (int, time.Duration, error) {
	probeCtx, cancel := context.WithTimeout(ctx, doctorProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if err != nil {
		return 0, 0, err
	}
	client := &http.Client{Timeout: doctorProbeTimeout}
	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start)
	if err != nil {
		return 0, latency, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()
	return resp.StatusCode, latency, nil
}

// MCPChecker checks the MCP servers of a setup. The default checker starts
// the configured servers, which has the side effect of running them.
type MCPChecker interface {
	Check(ctx context.Context, paths config.Paths, trusted bool) []tui.DoctorCheck
}

// DoctorOptions configures RunDoctorChecks. A zero Probe or MCP uses the real
// implementation; the seam exists so the checks can be tested without the
// network or a subprocess.
type DoctorOptions struct {
	// Version is the version of the binary for the bench line.
	Version string

	// Probe reaches the base URL of a provider.
	Probe ProbeFunc

	// MCP checks the MCP servers.
	MCP MCPChecker
}

// doctorMCPChecker is the real MCP check: it loads the user and (when
// trusted) project servers, starts them with a ten second budget and reports
// one line per server.
type doctorMCPChecker struct{}

// Check implements MCPChecker.
func (doctorMCPChecker) Check(ctx context.Context, paths config.Paths, trusted bool) []tui.DoctorCheck {
	servers, warnings, err := loadMCPServers(paths, trusted)

	var checks []tui.DoctorCheck
	if err != nil {
		checks = append(checks, tui.DoctorCheck{Status: tui.DoctorFail, Name: "mcp", Detail: err.Error()})
		return checks
	}
	for _, warning := range warnings {
		checks = append(checks, tui.DoctorCheck{Status: tui.DoctorWarn, Name: "mcp", Detail: warning.Error()})
	}
	if len(servers) == 0 {
		return checks
	}

	reg := tools.NewRegistry()
	manager := mcp.NewManager(servers, reg, nil)
	manager.SetTokenStore(mcp.NewTokenStore(paths.MCPAuthDir()))
	defer func() { _ = manager.Close() }()

	startCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_ = manager.Start(startCtx)

	started := map[string]mcp.Session{}
	for _, session := range manager.Sessions() {
		started[session.Name] = session
	}
	failures := manager.Failures()

	for _, server := range servers {
		name := "mcp " + server.Name
		if server.Disabled {
			checks = append(checks, tui.DoctorCheck{
				Status: tui.DoctorWarn,
				Name:   name,
				Detail: "disabled in the configuration",
			})
			continue
		}
		if _, ok := started[server.Name]; ok {
			deferredDefs, eagerDefs := doctorDefsForServer(reg, servers, server.Name)
			checks = append(checks, doctorMCPStartedCheck(server, deferredDefs, eagerDefs))
			continue
		}
		detail := "did not start (check the server command and its logs)"
		for _, failure := range failures {
			if strings.Contains(failure.Error(), `"`+server.Name+`"`) {
				detail = singleLine(failure.Error())
				break
			}
		}
		checks = append(checks, tui.DoctorCheck{Status: tui.DoctorFail, Name: name, Detail: detail})
	}
	return checks
}

// doctorDefsForServer collects the tool definitions of one server from the
// registry, split into deferred and eager definitions.
//
// A server name may be a prefix of another (a plugin "plugin" and a server
// "plugin/demo" inside it), so a tool of "plugin/demo/tool" starts with the
// prefix of both. The longest server name in servers that prefixes the
// display name owns the tool.
func doctorDefsForServer(reg *tools.Registry, servers []mcp.Server, name string) (deferredDefs, eagerDefs []provider.ToolDefinition) {
	if reg == nil {
		return nil, nil
	}
	for _, t := range reg.List() {
		if !doctorOwnsTool(tools.DisplayName(t), name, servers) {
			continue
		}
		def := provider.ToolDefinition{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		}
		if tools.IsDeferred(t) {
			deferredDefs = append(deferredDefs, def)
		} else {
			eagerDefs = append(eagerDefs, def)
		}
	}
	return deferredDefs, eagerDefs
}

// doctorOwnsTool reports whether a tool display name belongs to the server
// named name among servers: the longest server name whose "<name>/" prefix
// matches owns it.
func doctorOwnsTool(display, name string, servers []mcp.Server) bool {
	if !strings.HasPrefix(display, name+"/") {
		return false
	}
	for _, server := range servers {
		if server.Name == name || len(server.Name) <= len(name) {
			continue
		}
		if strings.HasPrefix(display, server.Name+"/") {
			return false
		}
	}
	return true
}

// doctorMCPStartedCheck renders the doctor line of one started server from
// its deferred and eager tool definitions.
//
// The deferrable definitions are the schemas that deferral would withhold.
// For an always_load server the tools are eager, so every eager definition
// is deferrable and its tokens are the ones sent on every request.
func doctorMCPStartedCheck(server mcp.Server, deferredDefs, eagerDefs []provider.ToolDefinition) tui.DoctorCheck {
	deferredTokens := provider.EstimateTokens(deferredDefs)
	eagerTokens := provider.EstimateTokens(eagerDefs)
	check := tui.DoctorCheck{
		Name: "mcp " + server.Name,
		Detail: fmt.Sprintf("started (%d tools: %d deferred, %d eager, ~%d schema tokens)",
			len(deferredDefs)+len(eagerDefs), len(deferredDefs), len(eagerDefs), deferredTokens+eagerTokens),
	}
	if server.AlwaysLoad && eagerTokens > 20000 {
		check.Status = tui.DoctorWarn
		check.Detail += fmt.Sprintf("; ~%d tokens of deferrable tool schemas are sent on every request because always_load is set — remove it to defer them", eagerTokens)
		return check
	}
	check.Status = tui.DoctorOK
	return check
}

// RunDoctorChecks walks the setup and returns one line per check: the
// configuration, credential presence (never values), provider reachability,
// MCP server health, the sessions directory and the runtime info.
func RunDoctorChecks(ctx context.Context, paths config.Paths, opts DoctorOptions) []tui.DoctorCheck {
	probe := opts.Probe
	if probe == nil {
		probe = defaultProbe
	}
	mcpChecker := opts.MCP
	if mcpChecker == nil {
		mcpChecker = doctorMCPChecker{}
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}

	var checks []tui.DoctorCheck
	add := func(status, name, detail string) {
		checks = append(checks, tui.DoctorCheck{Status: status, Name: name, Detail: detail})
	}

	trusted := trust.NewStore(paths.UserDir).IsTrusted(paths.WorkDir)

	cfg, err := loadConfig(paths, trusted, "")
	if err != nil {
		add(tui.DoctorFail, "config", err.Error())
	} else {
		add(tui.DoctorOK, "config", fmt.Sprintf("loaded (model %s)", cfg.Model))
		for _, warning := range cfg.ProjectWarnings {
			add(tui.DoctorWarn, "config", warning)
		}
		if sb, sbErr := resolveSandbox(cfg, paths.WorkDir); sbErr != nil {
			add(tui.DoctorFail, "sandbox", sbErr.Error())
		} else {
			level, capability := sandboxDescription(sb)
			add(tui.DoctorOK, "sandbox", fmt.Sprintf("%s (%s)", level, capability))
		}
		for _, name := range sortedProviderNames(cfg.Providers) {
			pc := cfg.Providers[name]
			checks = append(checks, providerKeyCheck(name, pc))
			checks = append(checks, providerReachabilityCheck(ctx, cfg, name, pc, probe))
		}
	}

	checks = append(checks, mcpChecker.Check(ctx, paths, trusted)...)

	sessionsDir := paths.SessionsDir()
	if info, statErr := os.Stat(sessionsDir); statErr != nil {
		if os.IsNotExist(statErr) {
			add(tui.DoctorWarn, "sessions", "will be created on first session")
		} else {
			add(tui.DoctorFail, "sessions", statErr.Error())
		}
	} else if !info.IsDir() {
		add(tui.DoctorFail, "sessions", "the sessions path is not a directory")
	} else if file, createErr := os.CreateTemp(sessionsDir, ".doctor-*.tmp"); createErr != nil {
		add(tui.DoctorFail, "sessions", "not writable: "+createErr.Error())
	} else {
		name := file.Name()
		_ = file.Close()
		_ = os.Remove(name)
		add(tui.DoctorOK, "sessions", "writable")
	}

	add(tui.DoctorOK, "bench", fmt.Sprintf("benett %s · go %s · %s/%s",
		version, runtime.Version(), runtime.GOOS, runtime.GOARCH))

	return checks
}

// providerKeyCheck reports whether a credential is present for a provider.
// It never reads or prints the value: only where it was found.
func providerKeyCheck(name string, pc config.ProviderConfig) tui.DoctorCheck {
	check := tui.DoctorCheck{Name: "provider " + name + " key"}
	if !pc.RequiresAPIKey() {
		check.Status = tui.DoctorWarn
		check.Detail = "no key (auth none)"
		return check
	}

	envNames := []string{config.KeyEnvName(name)}
	if pc.APIKeyEnv != "" && pc.APIKeyEnv != envNames[0] {
		envNames = append(envNames, pc.APIKeyEnv)
	}
	for _, envName := range envNames {
		if value, ok := os.LookupEnv(envName); ok && strings.TrimSpace(value) != "" {
			check.Status = tui.DoctorOK
			check.Detail = "key found (env " + envName + ")"
			return check
		}
	}
	if strings.TrimSpace(pc.APIKey) != "" {
		check.Status = tui.DoctorOK
		check.Detail = "key found (user config)"
		return check
	}

	baseURL := pc.BaseURL
	if isLoopbackURL(baseURL) {
		check.Status = tui.DoctorWarn
		check.Detail = "local provider without a key"
		return check
	}
	check.Status = tui.DoctorFail
	check.Detail = fmt.Sprintf("set %s or paste one with /connect", keyEnvName(pc, name))
	return check
}

// providerReachabilityCheck probes the base URL of a provider. An error from a
// loopback endpoint is a warning, not a failure: the local runtime (for
// example Ollama) is simply not running, nothing is misconfigured. An
// unreachable remote endpoint fails.
func providerReachabilityCheck(ctx context.Context, cfg config.Config, name string, pc config.ProviderConfig, probe ProbeFunc) tui.DoctorCheck {
	check := tui.DoctorCheck{Name: "provider " + name + " reachability"}
	baseURL := pc.BaseURL
	if override := cfg.OverrideBaseURL(name); override != "" {
		baseURL = override
	}
	if baseURL == "" {
		check.Status = tui.DoctorFail
		check.Detail = "no base_url configured"
		return check
	}

	status, latency, err := probe(ctx, baseURL)
	if err != nil {
		if isLoopbackURL(baseURL) {
			check.Status = tui.DoctorWarn
			check.Detail = fmt.Sprintf("unreachable: %s (local endpoint not running)", singleLine(err.Error()))
			return check
		}
		check.Status = tui.DoctorFail
		check.Detail = fmt.Sprintf("unreachable: %v (check network/proxy)", err)
		return check
	}
	check.Status = tui.DoctorOK
	check.Detail = fmt.Sprintf("reachable: HTTP %d in %dms", status, latency.Milliseconds())
	return check
}

// isLoopbackURL reports whether a base URL points at this machine.
func isLoopbackURL(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Doctor returns the setup checks of the session for the /doctor modal.
func (s *Session) Doctor(ctx context.Context) []tui.DoctorCheck {
	if s == nil {
		return nil
	}
	return RunDoctorChecks(ctx, s.Paths, DoctorOptions{Version: s.Version})
}

// RunDoctor runs the setup checks of a working directory and writes the
// report. It returns the exit code of the command: 0 when every check passed
// or only warned, 1 when any check failed.
func RunDoctor(out io.Writer, workDir, version string, jsonOut bool) (int, error) {
	paths, err := config.ResolvePaths(workDir)
	if err != nil {
		return 1, fmt.Errorf("resolve paths: %w", err)
	}
	return runDoctor(out, paths, version, jsonOut, DoctorOptions{})
}

// doctorExitCode returns the exit code of a report: 1 when any check failed,
// 0 when every check passed or only warned.
func doctorExitCode(checks []tui.DoctorCheck) int {
	for _, check := range checks {
		if check.Status == tui.DoctorFail {
			return 1
		}
	}
	return 0
}

// runDoctor writes the doctor report of already-resolved paths. The options
// inject the prober and the MCP checker for tests.
func runDoctor(out io.Writer, paths config.Paths, version string, jsonOut bool, opts DoctorOptions) (int, error) {
	if opts.Version == "" {
		opts.Version = version
	}
	checks := RunDoctorChecks(context.Background(), paths, opts)
	exitCode := doctorExitCode(checks)

	if jsonOut {
		payload := struct {
			Checks []tui.DoctorCheck `json:"checks"`
		}{Checks: checks}
		if payload.Checks == nil {
			payload.Checks = []tui.DoctorCheck{}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			return 1, fmt.Errorf("write the doctor report: %w", err)
		}
		return exitCode, nil
	}

	for _, check := range checks {
		glyph := "?"
		switch check.Status {
		case tui.DoctorOK:
			glyph = "✓"
		case tui.DoctorWarn:
			glyph = "!"
		case tui.DoctorFail:
			glyph = "✗"
		}
		if _, err := fmt.Fprintf(out, "%s %s: %s\n", glyph, check.Name, check.Detail); err != nil {
			return 1, fmt.Errorf("write the doctor report: %w", err)
		}
	}
	return exitCode, nil
}
