package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mirza-src/agentsync/internal/model"
)

// ProviderConfig defines a named agent instance in config.json (for example,
// separate claude-work and claude-personal instances pointing to different CLAUDE_CONFIG_DIRs).
type ProviderConfig struct {
	Name      string `json:"name"`                // unique instance name used in rules (e.g. "claude-work")
	Type      string `json:"type"`                // harness type: "claude", "agy", or "opencode"
	Dir       string `json:"dir"`                 // primary data directory
	ConfigDir string `json:"configDir,omitempty"` // secondary config directory (for agy / opencode)
	Enabled   *bool  `json:"enabled,omitempty"`   // defaults to true when omitted
}

// ProjectRule configures syncing for a specific directory (and all subdirectories beneath it,
// resolved by longest matching prefix). UnmarshalJSON accepts either a plain path string
// ("/home/user/proj") or an object with per-project overrides.
type ProjectRule struct {
	Path          string              `json:"path"`
	Rules         []string            `json:"rules,omitempty"`         // e.g. ["claude <-> agy"], ["* -> agy"], ["none"]
	SyncSessions  *bool               `json:"syncSessions,omitempty"`
	SyncSkills    *bool               `json:"syncSkills,omitempty"`
	SyncMemories  *bool               `json:"syncMemories,omitempty"`
	AssetMode     model.AssetMode     `json:"assetMode,omitempty"`
	SessionEngine model.SessionEngine `json:"sessionEngine,omitempty"`
	ToolMode      model.ToolMode      `json:"toolMode,omitempty"`
}

func (p *ProjectRule) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		p.Path = s
		return nil
	}
	type alias ProjectRule
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*p = ProjectRule(a)
	return nil
}

type Config struct {
	ClaudeDir         string              `json:"claudeDir,omitempty"`
	AgyDir            string              `json:"agyDir,omitempty"`
	AgyConfigDir      string              `json:"agyConfigDir,omitempty"`
	OpenCodeDir       string              `json:"openCodeDir,omitempty"`
	OpenCodeConfigDir string              `json:"openCodeConfigDir,omitempty"`
	StateDir          string              `json:"stateDir,omitempty"`
	Providers         []ProviderConfig    `json:"providers,omitempty"` // optional custom/multi-instance providers; defaults to claude, agy, opencode
	DefaultRules      []string            `json:"defaultRules,omitempty"` // default sync rules, e.g. ["* <-> *"] or ["* -> agy"]
	GlobalRules       []string            `json:"globalRules,omitempty"`  // optional override for global skills/rules (defaults to defaultRules)
	AllProjects       bool                `json:"allProjects"`
	Projects          []ProjectRule       `json:"projects"`
	SyncSessions      bool                `json:"syncSessions"`
	SyncSkills        bool                `json:"syncSkills"`
	SyncMemories      bool                `json:"syncMemories"`
	AssetMode         model.AssetMode     `json:"assetMode"`
	SessionEngine     model.SessionEngine `json:"sessionEngine"`
	ToolMode          model.ToolMode      `json:"toolMode"`
	IntervalSeconds   int                 `json:"intervalSeconds"`
	BackupBeforeWrite bool                `json:"backupBeforeWrite"`
	PreserveSymlinks  bool                `json:"preserveSymlinks"`
}

func DefaultPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "agentsync", "config.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "agentsync", "config.json")
}

func DefaultStateDir() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "agentsync")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "agentsync")
}

func Default() Config {
	home, _ := os.UserHomeDir()
	return Config{
		ClaudeDir:         filepath.Join(home, ".claude"),
		AgyDir:            filepath.Join(home, ".gemini", "antigravity-cli"),
		AgyConfigDir:      filepath.Join(home, ".gemini", "config"),
		OpenCodeDir:       filepath.Join(home, ".local", "share", "opencode"),
		OpenCodeConfigDir: filepath.Join(home, ".config", "opencode"),
		StateDir:          DefaultStateDir(),
		DefaultRules:      []string{"* <-> *"},
		AllProjects:       true,
		Projects:          []ProjectRule{},
		SyncSessions:      true,
		SyncSkills:        true,
		SyncMemories:      true,
		AssetMode:         model.AssetModeCopy,
		SessionEngine:     model.EngineNative,
		ToolMode:          model.ToolModeNative,
		IntervalSeconds:   30,
		BackupBeforeWrite: true,
		PreserveSymlinks:  true,
	}
}

func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		path = DefaultPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	// Clear DefaultRules before unmarshaling so a config specifying legacy "direction"
	// or custom "defaultRules" doesn't get merged with the default slice.
	cfg.DefaultRules = nil
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	cfg.Normalize()
	return cfg, nil
}

func (c *Config) Normalize() {
	def := Default()
	if c.ClaudeDir == "" {
		c.ClaudeDir = def.ClaudeDir
	}
	if c.AgyDir == "" {
		c.AgyDir = def.AgyDir
	}
	if c.AgyConfigDir == "" {
		c.AgyConfigDir = def.AgyConfigDir
	}
	if c.OpenCodeDir == "" {
		c.OpenCodeDir = def.OpenCodeDir
	}
	if c.OpenCodeConfigDir == "" {
		c.OpenCodeConfigDir = def.OpenCodeConfigDir
	}
	if c.StateDir == "" {
		c.StateDir = def.StateDir
	}
	c.ClaudeDir = expandHome(c.ClaudeDir)
	c.AgyDir = expandHome(c.AgyDir)
	c.AgyConfigDir = expandHome(c.AgyConfigDir)
	c.OpenCodeDir = expandHome(c.OpenCodeDir)
	c.OpenCodeConfigDir = expandHome(c.OpenCodeConfigDir)
	c.StateDir = expandHome(c.StateDir)
	for i := range c.Providers {
		c.Providers[i].Name = strings.ToLower(strings.TrimSpace(c.Providers[i].Name))
		c.Providers[i].Type = strings.ToLower(strings.TrimSpace(c.Providers[i].Type))
		c.Providers[i].Dir = expandHome(strings.TrimSpace(c.Providers[i].Dir))
		c.Providers[i].ConfigDir = expandHome(strings.TrimSpace(c.Providers[i].ConfigDir))
	}

	c.DefaultRules = cleanRuleSlice(c.DefaultRules)
	if len(c.DefaultRules) == 0 {
		c.DefaultRules = []string{"* <-> *"}
	}
	c.GlobalRules = cleanRuleSlice(c.GlobalRules)
	if c.AssetMode == "" {
		c.AssetMode = model.AssetModeCopy
	}
	if c.SessionEngine == "" {
		c.SessionEngine = model.EngineNative
	}
	if c.ToolMode == "" {
		c.ToolMode = model.ToolModeNative
	}
	if c.IntervalSeconds <= 0 {
		c.IntervalSeconds = 30
	}

	byPath := make(map[string]ProjectRule, len(c.Projects))
	for _, p := range c.Projects {
		cp := filepath.Clean(expandHome(strings.TrimSpace(p.Path)))
		if cp == "" || cp == "." {
			continue
		}
		p.Path = cp
		p.Rules = cleanRuleSlice(p.Rules)
		byPath[cp] = p
	}
	clean := make([]ProjectRule, 0, len(byPath))
	for _, p := range byPath {
		clean = append(clean, p)
	}
	sort.Slice(clean, func(i, j int) bool {
		return clean[i].Path < clean[j].Path
	})
	c.Projects = clean
}

func cleanRuleSlice(in []string) []string {
	var out []string
	for _, r := range in {
		if t := strings.TrimSpace(r); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func Save(path string, cfg Config) error {
	if path == "" {
		path = DefaultPath()
	}
	cfg.Normalize()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// EffectiveGlobalRules returns the sync rules applied to global assets (global skills/rules).
func (c Config) EffectiveGlobalRules() []string {
	if len(c.GlobalRules) > 0 {
		return c.GlobalRules
	}
	if len(c.DefaultRules) > 0 {
		return c.DefaultRules
	}
	return []string{"* <-> *"}
}

// ProjectRuleFor finds the most specific (longest-prefix) ProjectRule matching workspace.
func (c Config) ProjectRuleFor(workspace string) *ProjectRule {
	if workspace == "" {
		return nil
	}
	ws := filepath.Clean(workspace)
	var best *ProjectRule
	bestLen := -1
	for i := range c.Projects {
		cp := filepath.Clean(c.Projects[i].Path)
		if ws == cp || strings.HasPrefix(ws, cp+string(os.PathSeparator)) {
			if len(cp) > bestLen {
				bestLen = len(cp)
				cpRule := c.Projects[i]
				best = &cpRule
			}
		}
	}
	return best
}

// RulesForProject returns the effective sync rules for workspace (longest-prefix override
// or DefaultRules), and whether the workspace is enabled for syncing at all.
func (c Config) RulesForProject(workspace string) (rules []string, enabled bool) {
	if workspace == "" {
		return nil, false
	}
	pr := c.ProjectRuleFor(workspace)
	if pr == nil {
		if !c.AllProjects {
			return nil, false
		}
		if len(c.DefaultRules) > 0 {
			return c.DefaultRules, !isDisabledRules(c.DefaultRules)
		}
		return []string{"* <-> *"}, true
	}
	if len(pr.Rules) > 0 {
		return pr.Rules, !isDisabledRules(pr.Rules)
	}
	if len(c.DefaultRules) > 0 {
		return c.DefaultRules, !isDisabledRules(c.DefaultRules)
	}
	return []string{"* <-> *"}, true
}

func (c Config) MatchesProject(workspace string) bool {
	_, ok := c.RulesForProject(workspace)
	return ok
}

func (c Config) AssetModeForProject(workspace string) model.AssetMode {
	if pr := c.ProjectRuleFor(workspace); pr != nil && pr.AssetMode != "" {
		return pr.AssetMode
	}
	if c.AssetMode != "" {
		return c.AssetMode
	}
	return model.AssetModeCopy
}

func (c Config) SessionEngineForProject(workspace string) model.SessionEngine {
	if pr := c.ProjectRuleFor(workspace); pr != nil && pr.SessionEngine != "" {
		return pr.SessionEngine
	}
	if c.SessionEngine != "" {
		return c.SessionEngine
	}
	return model.EngineNative
}

func (c Config) ToolModeForProject(workspace string) model.ToolMode {
	if pr := c.ProjectRuleFor(workspace); pr != nil && pr.ToolMode != "" {
		return pr.ToolMode
	}
	if c.ToolMode != "" {
		return c.ToolMode
	}
	return model.ToolModeNative
}

func (c Config) ProjectPaths() []string {
	out := make([]string, 0, len(c.Projects))
	for _, p := range c.Projects {
		out = append(out, p.Path)
	}
	return out
}

func (c *Config) UpsertProjectRule(path string, rules []string) {
	cp := filepath.Clean(expandHome(strings.TrimSpace(path)))
	if cp == "" || cp == "." {
		return
	}
	for i := range c.Projects {
		if filepath.Clean(c.Projects[i].Path) == cp {
			c.Projects[i].Rules = cleanRuleSlice(rules)
			return
		}
	}
	c.Projects = append(c.Projects, ProjectRule{
		Path:  cp,
		Rules: cleanRuleSlice(rules),
	})
	c.Normalize()
}

func (c *Config) RemoveProject(path string) {
	cp := filepath.Clean(expandHome(strings.TrimSpace(path)))
	var kept []ProjectRule
	for _, p := range c.Projects {
		if filepath.Clean(p.Path) != cp {
			kept = append(kept, p)
		}
	}
	c.Projects = kept
}

func isDisabledRules(rules []string) bool {
	if len(rules) == 0 {
		return false
	}
	for _, r := range rules {
		low := strings.ToLower(strings.TrimSpace(r))
		if low != "none" && low != "off" && low != "disabled" {
			return false
		}
	}
	return true
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
