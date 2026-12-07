package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mirza-src/agentsync/internal/agy"
	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/opencode"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
)

func TestDaemonWatchesAndSyncsChanges(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.ClaudeDir = filepath.Join(tmp, "claude")
	cfg.AgyDir = filepath.Join(tmp, "agy")
	cfg.AgyConfigDir = filepath.Join(tmp, "agy-cfg")
	cfg.OpenCodeDir = filepath.Join(tmp, "opencode")
	cfg.OpenCodeConfigDir = filepath.Join(tmp, "opencode-cfg")
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.IntervalSeconds = 60 // long interval so fsnotify must drive the sync

	// Pre-create watch roots so fsnotify attaches immediately.
	if err := os.MkdirAll(filepath.Join(cfg.ClaudeDir, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.ClaudeDir, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.AgyDir, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}

	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	cfgPath := filepath.Join(tmp, "config.json")
	_ = config.Save(cfgPath, cfg)
	go func() {
		done <- Run(ctx, cfg, reg, st, RunOptions{
			ConfigPath:   cfgPath,
			SyncSessions: true,
			SyncSkills:   true,
			SyncMemories: true,
			Log:          func(string, ...any) {},
		})
	}()

	// Wait briefly for startup cycle + watcher setup.
	time.Sleep(250 * time.Millisecond)

	// Drop a new Claude session & skill while daemon is running.
	now := time.Now().UTC()
	if _, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "live-watch-1", "Live Watch", []model.Turn{
		{Role: model.RoleUser, Content: "hello daemon", Timestamp: now},
		{Role: model.RoleAssistant, Content: "synced automatically", Timestamp: now.Add(time.Second)},
	}, ""); err != nil {
		t.Fatal(err)
	}
	skDir := filepath.Join(cfg.ClaudeDir, "skills", "watch-skill")
	if err := os.MkdirAll(skDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte("---\nname: watch-skill\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Wait up to 5s for debounced fsnotify sync (1.5s debounce + execution).
	deadline := time.Now().Add(5 * time.Second)
	synced := false
	for time.Now().Before(deadline) {
		sessions, _ := agy.ListSessions(cfg.AgyDir, ws)
		_, skErr := os.Stat(filepath.Join(cfg.AgyConfigDir, "skills", "watch-skill", "SKILL.md"))
		if len(sessions) == 1 && skErr == nil {
			synced = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	status := ReadStatus(cfg.StateDir)
	if !status.Running {
		t.Fatalf("expected daemon status running=true while active")
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon exited with error: %v", err)
	}
	if !synced {
		t.Fatalf("daemon did not sync new session and skill via fsnotify within timeout")
	}
}

func TestDaemonHotReloadsConfig(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.ClaudeDir = filepath.Join(tmp, "claude")
	cfg.AgyDir = filepath.Join(tmp, "agy")
	cfg.AgyConfigDir = filepath.Join(tmp, "agy-cfg")
	cfg.OpenCodeDir = filepath.Join(tmp, "opencode")
	cfg.OpenCodeConfigDir = filepath.Join(tmp, "opencode-cfg")
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.DefaultRules = []string{"none"} // start disabled
	cfg.IntervalSeconds = 60

	_ = os.MkdirAll(filepath.Join(cfg.ClaudeDir, "projects"), 0o755)
	_ = os.MkdirAll(filepath.Join(cfg.AgyDir, "conversations"), 0o755)

	cfgPath := filepath.Join(tmp, "cfg", "config.json")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	// Create a Claude session upfront.
	now := time.Now().UTC()
	if _, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "reload-1", "Reload Test", []model.Turn{
		{Role: model.RoleUser, Content: "hello reload", Timestamp: now},
	}, ""); err != nil {
		t.Fatal(err)
	}

	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, cfg, reg, st, RunOptions{
			ConfigPath:   cfgPath,
			SyncSessions: true,
			SyncSkills:   false,
			SyncMemories: false,
			Log:          func(string, ...any) {},
		})
	}()

	time.Sleep(300 * time.Millisecond)
	if sessions, _ := agy.ListSessions(cfg.AgyDir, ws); len(sessions) != 0 {
		t.Fatalf("expected 0 agy sessions while defaultRules=none, got %d", len(sessions))
	}

	// Update config.json at runtime (atomic rename via config.Save) -> enable * -> agy.
	cfg.DefaultRules = []string{"* -> agy"}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	synced := false
	for time.Now().Before(deadline) {
		if sessions, _ := agy.ListSessions(cfg.AgyDir, ws); len(sessions) == 1 {
			synced = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon error: %v", err)
	}
	if !synced {
		t.Fatalf("daemon did not hot-reload updated config.json and sync session")
	}
}

func TestDaemonThreeProvidersWithNegationRules(t *testing.T) {
	tmp := t.TempDir()
	gsRoot := filepath.Join(tmp, "src", "giantswarm")
	gsRepo := filepath.Join(gsRoot, "rbac-operator")
	personalRepo := filepath.Join(tmp, "src", "personal", "notes")
	_ = os.MkdirAll(gsRepo, 0o755)
	_ = os.MkdirAll(personalRepo, 0o755)

	cfg := config.Default()
	cfg.ClaudeDir = filepath.Join(tmp, "claude")
	cfg.AgyDir = filepath.Join(tmp, "agy")
	cfg.AgyConfigDir = filepath.Join(tmp, "agy-cfg")
	cfg.OpenCodeDir = filepath.Join(tmp, "opencode")
	cfg.OpenCodeConfigDir = filepath.Join(tmp, "opencode-cfg")
	cfg.StateDir = filepath.Join(tmp, "state")
	// User's exact rule: work Claude only receives giantswarm; outside giantswarm everyone syncs to ~claude.
	cfg.DefaultRules = []string{"* -> ~claude"}
	cfg.AllProjects = true
	cfg.Projects = []config.ProjectRule{
		{Path: gsRoot, Rules: []string{"* <-> *"}},
	}
	cfg.IntervalSeconds = 60

	_ = os.MkdirAll(filepath.Join(cfg.ClaudeDir, "projects"), 0o755)
	_ = os.MkdirAll(filepath.Join(cfg.AgyDir, "conversations"), 0o755)
	_ = os.MkdirAll(cfg.OpenCodeDir, 0o755)

	cfgPath := filepath.Join(tmp, "cfg", "config.json")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, cfg, reg, st, RunOptions{
			ConfigPath:   cfgPath,
			SyncSessions: true,
			SyncSkills:   false,
			SyncMemories: false,
			Log:          func(string, ...any) {},
		})
	}()

	time.Sleep(250 * time.Millisecond)
	now := time.Now().UTC().Truncate(time.Second)

	// 1. Personal agy session -> should reach OpenCode, MUST NOT reach Claude.
	if _, _, err := agy.CreateOrAppendSession(cfg.AgyDir, personalRepo, "", "Personal Agy", []model.Turn{
		{Role: model.RoleUser, Content: "personal agy note", Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Personal Claude session -> should export to BOTH agy and OpenCode.
	if _, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, personalRepo, "c-pers-1", "Personal Claude", []model.Turn{
		{Role: model.RoleUser, Content: "old personal claude thread", Timestamp: now},
	}, ""); err != nil {
		t.Fatal(err)
	}

	// 3. Giant Swarm OpenCode session -> should sync bidirectionally to BOTH Claude and agy.
	if _, _, err := opencode.CreateOrAppendSession(cfg.OpenCodeDir, gsRepo, "", "GS RBAC", []model.Turn{
		{Role: model.RoleUser, Content: "check rbac operator PR", Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(6 * time.Second)
	okAll := false
	for time.Now().Before(deadline) {
		pClaude, _ := claude.ListSessions(cfg.ClaudeDir, personalRepo)
		pAgy, _ := agy.ListSessions(cfg.AgyDir, personalRepo)
		pOC, _ := opencode.ListSessions(cfg.OpenCodeDir, personalRepo)
		gClaude, _ := claude.ListSessions(cfg.ClaudeDir, gsRepo)
		gAgy, _ := agy.ListSessions(cfg.AgyDir, gsRepo)
		gOC, _ := opencode.ListSessions(cfg.OpenCodeDir, gsRepo)
		if len(pClaude) == 1 && len(pAgy) == 2 && len(pOC) == 2 &&
			len(gClaude) == 1 && len(gAgy) == 1 && len(gOC) == 1 {
			okAll = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon error: %v", err)
	}
	if !okAll {
		pClaude, _ := claude.ListSessions(cfg.ClaudeDir, personalRepo)
		pAgy, _ := agy.ListSessions(cfg.AgyDir, personalRepo)
		pOC, _ := opencode.ListSessions(cfg.OpenCodeDir, personalRepo)
		gClaude, _ := claude.ListSessions(cfg.ClaudeDir, gsRepo)
		gAgy, _ := agy.ListSessions(cfg.AgyDir, gsRepo)
		gOC, _ := opencode.ListSessions(cfg.OpenCodeDir, gsRepo)
		t.Fatalf("unexpected 3-provider counts: personal(claude=%d agy=%d oc=%d) giantswarm(claude=%d agy=%d oc=%d)",
			len(pClaude), len(pAgy), len(pOC), len(gClaude), len(gAgy), len(gOC))
	}
}
