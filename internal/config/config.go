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

type Config struct {
	ClaudeDir         string              `json:"claudeDir,omitempty"`
	AgyDir            string              `json:"agyDir,omitempty"`
	AgyConfigDir      string              `json:"agyConfigDir,omitempty"`
	StateDir          string              `json:"stateDir,omitempty"`
	Direction         model.Direction     `json:"direction"`
	AllProjects       bool                `json:"allProjects"`
	Projects          []string            `json:"projects"`
	SyncSessions      bool                `json:"syncSessions"`
	SyncSkills        bool                `json:"syncSkills"`
	SyncMemories      bool                `json:"syncMemories"`
	AssetMode         model.AssetMode     `json:"assetMode"`
	SessionEngine     model.SessionEngine `json:"sessionEngine"`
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
		StateDir:          DefaultStateDir(),
		Direction:         model.DirectionBoth,
		AllProjects:       true,
		Projects:          []string{},
		SyncSessions:      true,
		SyncSkills:        true,
		SyncMemories:      true,
		AssetMode:         model.AssetModeCopy,
		SessionEngine:     model.EngineNative,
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
	if c.StateDir == "" {
		c.StateDir = def.StateDir
	}
	c.ClaudeDir = expandHome(c.ClaudeDir)
	c.AgyDir = expandHome(c.AgyDir)
	c.AgyConfigDir = expandHome(c.AgyConfigDir)
	c.StateDir = expandHome(c.StateDir)
	if c.Direction == "" {
		c.Direction = model.DirectionBoth
	}
	if c.AssetMode == "" {
		c.AssetMode = model.AssetModeCopy
	}
	if c.SessionEngine == "" {
		c.SessionEngine = model.EngineNative
	}
	if c.IntervalSeconds <= 0 {
		c.IntervalSeconds = 30
	}
	seen := make(map[string]struct{}, len(c.Projects))
	clean := make([]string, 0, len(c.Projects))
	for _, p := range c.Projects {
		p = filepath.Clean(expandHome(strings.TrimSpace(p)))
		if p == "" || p == "." {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		clean = append(clean, p)
	}
	sort.Strings(clean)
	c.Projects = clean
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

func (c Config) MatchesProject(workspace string) bool {
	if c.AllProjects {
		return true
	}
	if workspace == "" {
		return false
	}
	ws := filepath.Clean(workspace)
	for _, p := range c.Projects {
		cp := filepath.Clean(p)
		if ws == cp {
			return true
		}
		if strings.HasPrefix(ws, cp+string(os.PathSeparator)) {
			return true
		}
	}
	return false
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
