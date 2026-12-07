package mover

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mirza-src/agentsync/internal/agy"
	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
	"github.com/mirza-src/agentsync/internal/syncer"
)

func TestMoveLinkedPair(t *testing.T) {
	tmp := t.TempDir()
	ws1 := filepath.Join(tmp, "old-proj")
	ws2 := filepath.Join(tmp, "new-proj")

	cfg := config.Default()
	cfg.ClaudeDir = filepath.Join(tmp, "claude")
	cfg.AgyDir = filepath.Join(tmp, "agy")
	cfg.AgyConfigDir = filepath.Join(tmp, "agy-cfg")
	cfg.OpenCodeDir = filepath.Join(tmp, "opencode")
	cfg.OpenCodeConfigDir = filepath.Join(tmp, "opencode-cfg")
	cfg.StateDir = filepath.Join(tmp, "state")

	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC().Truncate(time.Second)
	_, _, err = claude.CreateOrAppendSession(cfg.ClaudeDir, ws1, "claude-123", "Move Me", []model.Turn{
		{Role: model.RoleUser, Content: "hello", Timestamp: now},
		{Role: model.RoleAssistant, Content: "world", Timestamp: now.Add(time.Second)},
	}, "")
	if err != nil {
		t.Fatalf("create claude: %v", err)
	}

	stats, err := syncer.SyncSessions(cfg, reg, st, syncer.Options{})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if stats.SessionsCreatedAgy != 1 || stats.SessionsCreated[model.SourceOpenCode] != 1 {
		t.Fatalf("expected 1 agy and 1 opencode session created, got %+v", stats)
	}

	res, err := Move(cfg, reg, st, Request{SessionID: "claude-123", TargetDir: ws2, Source: "auto"})
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if len(res.Moved) != 3 {
		t.Fatalf("expected all 3 linked providers moved transitively, got %+v", res.Moved)
	}

	cs, err := claude.FindSession(cfg.ClaudeDir, "claude-123")
	if err != nil || cs.Workspace != ws2 {
		t.Fatalf("claude not moved: sess=%+v err=%v", cs, err)
	}
	var agyID string
	for _, m := range res.Moved {
		if m.Provider == model.SourceAgy {
			agyID = m.SessionID
		}
	}
	as, err := agy.FindSession(cfg.AgyDir, agyID)
	if err != nil || as.Workspace != ws2 {
		t.Fatalf("agy not moved: sess=%+v err=%v", as, err)
	}
}
