package app

import (
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
)

// resolveSandbox builds the OS sandbox of the shell tool from the
// configuration and the working directory of the session.
//
// It returns nil at the full level: no fence is applied and the shell tool
// stays unwrapped. A level below full that the platform cannot enforce is an
// error, never a silent run without a sandbox.
func resolveSandbox(cfg config.Config, workDir string) (*sandbox.Sandbox, error) {
	levelName := cfg.Sandbox.Level
	if levelName == "" {
		levelName = string(sandbox.LevelWorkspaceWrite)
	}
	level, err := sandbox.ParseLevel(levelName)
	if err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	if level == sandbox.LevelFull {
		return nil, nil
	}
	sc := sandbox.Config{
		Level:    level,
		Writable: append([]string(nil), cfg.Sandbox.Writable...),
	}
	if cfg.Sandbox.Network != nil {
		sc.Network = *cfg.Sandbox.Network
	}
	sb, err := sandbox.Resolve(sc, workDir)
	if err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	if sb.Level == sandbox.LevelFull {
		return nil, nil
	}
	return sb, nil
}

// sandboxDescription returns the level and capability of a resolved sandbox
// for the status bar, the permissions modal and the doctor check. A nil
// sandbox is the full level: no fence.
func sandboxDescription(sb *sandbox.Sandbox) (level, capability string) {
	if sb == nil {
		return string(sandbox.LevelFull), "none (full)"
	}
	return string(sb.Level), sb.Capability()
}
