package provider

import (
	"github.com/mirza-src/agentsync/internal/agy"
	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/opencode"
)

// DefaultRegistry builds the provider registry from cfg.
// If cfg.Providers is non-empty, each configured named instance (e.g. claude-work,
// claude-personal, agy, opencode) is registered in order; otherwise the 3 standard
// built-in providers (claude, agy, opencode) are registered.
func DefaultRegistry(cfg config.Config) *Registry {
	if len(cfg.Providers) == 0 {
		return NewRegistry(
			claude.NewProvider(cfg.ClaudeDir),
			agy.NewProvider(cfg.AgyDir, cfg.AgyConfigDir),
			opencode.NewProvider(cfg.OpenCodeDir, cfg.OpenCodeConfigDir),
		)
	}

	reg := NewRegistry()
	for _, pc := range cfg.Providers {
		if pc.Enabled != nil && !*pc.Enabled {
			continue
		}
		name := model.Source(pc.Name)
		switch pc.Type {
		case "claude":
			dir := pc.Dir
			if dir == "" {
				dir = cfg.ClaudeDir
			}
			reg.Register(claude.NewNamedProvider(name, dir))
		case "agy", "antigravity":
			dir := pc.Dir
			if dir == "" {
				dir = cfg.AgyDir
			}
			cdir := pc.ConfigDir
			if cdir == "" {
				cdir = cfg.AgyConfigDir
			}
			reg.Register(agy.NewNamedProvider(name, dir, cdir))
		case "opencode":
			dir := pc.Dir
			if dir == "" {
				dir = cfg.OpenCodeDir
			}
			cdir := pc.ConfigDir
			if cdir == "" {
				cdir = cfg.OpenCodeConfigDir
			}
			reg.Register(opencode.NewNamedProvider(name, dir, cdir))
		}
	}
	return reg
}
