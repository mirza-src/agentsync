package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLongestPrefixProjectRulesAndLegacyCompat(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	raw := `{
  "defaultRules": ["* -> agy"],
  "allProjects": true,
  "projects": [
    { "path": "/home/mirza/src/giantswarm", "rules": ["claude <-> agy"] },
    { "path": "/home/mirza/src/giantswarm/secret", "rules": ["none"] },
    "/home/mirza/.dotfiles"
  ]
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Subdirectory under giantswarm inherits "claude <-> agy".
	rules, ok := cfg.RulesForProject("/home/mirza/src/giantswarm/rbac-operator")
	if !ok || len(rules) != 1 || rules[0] != "claude <-> agy" {
		t.Fatalf("giantswarm subdir: got rules=%v ok=%v", rules, ok)
	}

	// More specific secret dir disables sync.
	rules, ok = cfg.RulesForProject("/home/mirza/src/giantswarm/secret/sub")
	if ok {
		t.Fatalf("expected secret dir disabled, got rules=%v ok=%v", rules, ok)
	}

	// Unlisted project falls back to defaultRules ("* -> agy").
	rules, ok = cfg.RulesForProject("/home/mirza/src/personal/agentsync")
	if !ok || len(rules) != 1 || rules[0] != "* -> agy" {
		t.Fatalf("personal project: got rules=%v ok=%v", rules, ok)
	}

	// String-only project entry inherits defaultRules.
	rules, ok = cfg.RulesForProject("/home/mirza/.dotfiles")
	if !ok || len(rules) != 1 || rules[0] != "* -> agy" {
		t.Fatalf("dotfiles project: got rules=%v ok=%v", rules, ok)
	}
}

func TestLegacyDirectionFieldMigration(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(cfgPath, []byte(`{"direction":"claude-to-agy","allProjects":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.DefaultRules) != 1 || cfg.DefaultRules[0] != "claude -> agy" {
		t.Fatalf("expected migrated defaultRules=['claude -> agy'], got %v", cfg.DefaultRules)
	}
}
