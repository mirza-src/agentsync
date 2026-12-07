package provider

import (
	"github.com/mirza-src/agentsync/internal/agy"
	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/opencode"
)

// DefaultRegistry registers the built-in agent providers (Claude Code, Antigravity, and OpenCode).
// New agent harnesses can be plugged in here by implementing Provider.
func DefaultRegistry(cfg config.Config) *Registry {
	return NewRegistry(
		claude.NewProvider(cfg.ClaudeDir),
		agy.NewProvider(cfg.AgyDir, cfg.AgyConfigDir),
		opencode.NewProvider(cfg.OpenCodeDir, cfg.OpenCodeConfigDir),
	)
}
