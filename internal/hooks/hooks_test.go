package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
)

func TestInstallUninstallAndSessionHooks(t *testing.T) {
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
	cfg.SessionEngine = model.EngineHooks

	// Install preserves unrelated hooks.
	if err := os.MkdirAll(cfg.AgyConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(HooksFilePath(cfg), []byte(`{"custom-hook":{"enabled":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(cfg, "/usr/local/bin/agentsync"); err != nil {
		t.Fatalf("install: %v", err)
	}
	if !IsInstalled(cfg) {
		t.Fatalf("expected hooks installed")
	}
	raw, _ := os.ReadFile(HooksFilePath(cfg))
	if !strings.Contains(string(raw), "custom-hook") {
		t.Fatalf("install dropped existing custom-hook")
	}

	// Create Claude project memory + staged handoff.
	memDir := claude.MemoryDir(cfg.ClaudeDir, ws)
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("- [Prefs](prefs.md) — short commits\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now().UTC()
	leaf, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "hook-c1", "Hook Test", []model.Turn{
		{Role: model.RoleUser, Content: "first question", Timestamp: now},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	sess, _ := claude.FindSession(cfg.ClaudeDir, "hook-c1")
	if _, err := WriteWorkspaceHandoff(cfg.StateDir, ws, *sess); err != nil {
		t.Fatal(err)
	}

	reg := provider.DefaultRegistry(cfg)
	// SessionStart should inject both MEMORY.md and the workspace handoff.
	startOut := HandleSessionStart(cfg, reg, st, Input{ConversationID: "agy-h1", CWD: ws})
	if len(startOut.InjectSteps) != 2 {
		t.Fatalf("expected 2 injectSteps on SessionStart, got %d: %+v", len(startOut.InjectSteps), startOut.InjectSteps)
	}
	if !strings.Contains(startOut.InjectSteps[0].SystemMessage.SystemMessage, "short commits") {
		t.Fatalf("expected MEMORY.md injected")
	}
	if !strings.Contains(startOut.InjectSteps[1].SystemMessage.SystemMessage, "first question") {
		t.Fatalf("expected handoff injected")
	}

	// Link session and add a new Claude turn -> PreInvocation should inject delta only.
	if err := st.UpsertLink(state.SessionLink{
		LeftProvider:     model.SourceAgy,
		LeftID:           "agy-h1",
		RightProvider:    model.SourceClaude,
		RightID:          "hook-c1",
		Workspace:        ws,
		RightTurnsSynced: 1,
		RightCursor:      leaf,
		Engine:           string(model.EngineHooks),
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "hook-c1", "", []model.Turn{
		{Role: model.RoleUser, Content: "second delta turn", Timestamp: now.Add(time.Second)},
	}, leaf); err != nil {
		t.Fatal(err)
	}

	preOut := HandlePreInvocation(cfg, reg, st, Input{ConversationID: "agy-h1", CWD: ws})
	if len(preOut.InjectSteps) != 1 || !strings.Contains(preOut.InjectSteps[0].SystemMessage.SystemMessage, "second delta turn") {
		t.Fatalf("expected delta turn on PreInvocation, got %+v", preOut)
	}

	// Second PreInvocation with no new turns should inject nothing.
	preOut2 := HandlePreInvocation(cfg, reg, st, Input{ConversationID: "agy-h1", CWD: ws})
	if len(preOut2.InjectSteps) != 0 {
		t.Fatalf("expected 0 injectSteps on repeat PreInvocation, got %+v", preOut2)
	}

	// Uninstall removes only agentsync hook.
	if _, err := Uninstall(cfg); err != nil {
		t.Fatal(err)
	}
	if IsInstalled(cfg) {
		t.Fatalf("expected hooks uninstalled")
	}
	raw2, _ := os.ReadFile(HooksFilePath(cfg))
	if !strings.Contains(string(raw2), "custom-hook") {
		t.Fatalf("uninstall dropped existing custom-hook")
	}
}
