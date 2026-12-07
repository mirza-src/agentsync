package syncer

import (
	"os"
	"path/filepath"
	"strings"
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

func setupTestEnv(t *testing.T) (config.Config, *provider.Registry, *state.Store, string) {
	t.Helper()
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

	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return cfg, reg, st, ws
}

func TestBidirectionalSessionSyncAndIdempotency(t *testing.T) {
	cfg, reg, st, ws := setupTestEnv(t)
	now := time.Now().UTC().Truncate(time.Second)

	// 1. Create a Claude session.
	leaf, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "c-1", "Sync Test", []model.Turn{
		{Role: model.RoleUser, Content: "initial question", Timestamp: now},
		{Role: model.RoleAssistant, Content: "initial answer", Timestamp: now.Add(time.Second)},
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	// Sync -> creates agy session.
	s1, err := SyncSessions(cfg, reg, st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s1.SessionsCreatedAgy != 1 || s1.SessionsCreatedClaude != 0 {
		t.Fatalf("unexpected first sync stats: %+v", s1)
	}

	// Re-sync -> idempotent (0 changes).
	s2, err := SyncSessions(cfg, reg, st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s2.SessionsCreatedAgy != 0 || s2.SessionsUpdatedAgy != 0 || s2.SessionsCreatedClaude != 0 || s2.SessionsUpdatedClaude != 0 {
		t.Fatalf("expected idempotent re-sync, got %+v", s2)
	}

	// 2. Continue on agy side (+2 turns).
	link, err := st.GetLinkByClaudeID("c-1")
	if err != nil || link == nil {
		t.Fatalf("expected link for c-1")
	}
	agyID := link.IDFor(model.SourceAgy)
	if _, _, err := agy.CreateOrAppendSession(cfg.AgyDir, ws, agyID, "Sync Test", []model.Turn{
		{Role: model.RoleUser, Content: "continued in agy", Timestamp: now.Add(2 * time.Second)},
		{Role: model.RoleAssistant, Content: "agy response", Timestamp: now.Add(3 * time.Second)},
	}); err != nil {
		t.Fatal(err)
	}

	s3, err := SyncSessions(cfg, reg, st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s3.SessionsUpdatedClaude != 1 {
		t.Fatalf("expected 1 claude update, got %+v", s3)
	}

	cs, err := claude.FindSession(cfg.ClaudeDir, "c-1")
	if err != nil || len(cs.Turns) != 4 {
		t.Fatalf("expected 4 turns in claude after agy->claude delta, got %d (err=%v)", len(cs.Turns), err)
	}

	// 3. Continue back on Claude side (+1 turn).
	_, _, err = claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "c-1", "", []model.Turn{
		{Role: model.RoleUser, Content: "back in claude", Timestamp: now.Add(4 * time.Second)},
	}, leaf)
	if err != nil {
		t.Fatal(err)
	}

	s4, err := SyncSessions(cfg, reg, st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s4.SessionsUpdatedAgy != 1 {
		t.Fatalf("expected 1 agy update, got %+v", s4)
	}

	as, err := agy.ReadSession(cfg.AgyDir, agyID)
	if err != nil || len(as.Turns) != 5 {
		t.Fatalf("expected 5 turns in agy after round-trip, got %d (err=%v)", len(as.Turns), err)
	}
}

func TestSkillsAndMemoriesCopyAndSymlink(t *testing.T) {
	cfg, reg, st, ws := setupTestEnv(t)

	// Create a Claude global skill and project memory.
	skillDir := filepath.Join(cfg.ClaudeDir, "skills", "my-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: my-skill\n---\nhello"), 0o644); err != nil {
		t.Fatal(err)
	}

	memDir := claude.MemoryDir(cfg.ClaudeDir, ws)
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("- [Style](style.md)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "style.md"), []byte("keep commits short\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Copy mode sync across 3 agents (claude -> agy and claude -> opencode).
	skCount, errs := SyncSkills(cfg, reg, st, Options{AssetMode: model.AssetModeCopy})
	if len(errs) > 0 || skCount < 1 {
		t.Fatalf("skills copy sync: count=%d errs=%v", skCount, errs)
	}
	agySkill := filepath.Join(cfg.AgyConfigDir, "skills", "my-skill", "SKILL.md")
	if _, err := os.Stat(agySkill); err != nil {
		t.Fatalf("expected agy skill copied at %s: %v", agySkill, err)
	}

	memCount, errs := SyncMemories(cfg, reg, st, Options{AssetMode: model.AssetModeCopy, ProjectFilter: ws})
	if len(errs) > 0 || memCount < 2 {
		t.Fatalf("memory copy sync: count=%d errs=%v", memCount, errs)
	}

	// Modify memory on agy side -> syncs back to Claude (and OpenCode).
	agyStyle := filepath.Join(cfg.AgyConfigDir, "memory", claude.EncodeProjectPath(ws), "style.md")
	if err := os.WriteFile(agyStyle, []byte("keep commits short and atomic\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	memCount2, errs := SyncMemories(cfg, reg, st, Options{AssetMode: model.AssetModeCopy, ProjectFilter: ws})
	if len(errs) > 0 || memCount2 < 1 {
		t.Fatalf("memory reverse sync: count=%d errs=%v", memCount2, errs)
	}
	got, _ := os.ReadFile(filepath.Join(memDir, "style.md"))
	if string(got) != "keep commits short and atomic\n" {
		t.Fatalf("expected updated claude memory, got %q", string(got))
	}

	// Symlink mode for a new skill on agy -> links into Claude and OpenCode.
	agySkill2 := filepath.Join(cfg.AgyConfigDir, "skills", "agy-only")
	if err := os.MkdirAll(agySkill2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agySkill2, "SKILL.md"), []byte("agy skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	skLink, errs := SyncSkills(cfg, reg, st, Options{AssetMode: model.AssetModeSymlink})
	if len(errs) > 0 || skLink < 1 {
		t.Fatalf("skills symlink sync: count=%d errs=%v", skLink, errs)
	}
	fi, err := os.Lstat(filepath.Join(cfg.ClaudeDir, "skills", "agy-only"))
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink in claude skills dir, got fi=%v err=%v", fi, err)
	}
}

func TestPreserveSymlinksProtectsExternalSymlinks(t *testing.T) {
	cfg, reg, st, _ := setupTestEnv(t)

	// Simulate a Nix-store / Home-Manager symlinked skill dir in Claude skills.
	storeDir := filepath.Join(t.TempDir(), "nix-store-skill")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "SKILL.md"), []byte("from nix store"), 0o444); err != nil {
		t.Fatal(err)
	}
	claudeSkills := filepath.Join(cfg.ClaudeDir, "skills")
	if err := os.MkdirAll(claudeSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(claudeSkills, "hm-skill")
	if err := os.Symlink(storeDir, linkPath); err != nil {
		t.Fatal(err)
	}

	// Copy out to agy and opencode succeeds.
	n, errs := SyncSkills(cfg, reg, st, Options{AssetMode: model.AssetModeCopy})
	if len(errs) > 0 || n < 1 {
		t.Fatalf("expected skill copied out, got n=%d errs=%v", n, errs)
	}
	agyFile := filepath.Join(cfg.AgyConfigDir, "skills", "hm-skill", "SKILL.md")
	if data, err := os.ReadFile(agyFile); err != nil || string(data) != "from nix store" {
		t.Fatalf("unexpected agy skill copy: %q err=%v", string(data), err)
	}

	// Edit agy copy -> reverse sync must NOT overwrite the Claude symlink when PreserveSymlinks is true.
	if err := os.WriteFile(agyFile, []byte("edited in agy"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errs = SyncSkills(cfg, reg, st, Options{AssetMode: model.AssetModeCopy})
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	fi, err := os.Lstat(linkPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected Claude symlink preserved, got fi=%v err=%v", fi, err)
	}
}

func TestPerProjectMultiAgentRules(t *testing.T) {
	cfg, reg, st, _ := setupTestEnv(t)
	tmp := t.TempDir()
	gsRoot := filepath.Join(tmp, "giantswarm")
	gsRepo := filepath.Join(gsRoot, "rbac-operator")
	otherRepo := filepath.Join(tmp, "personal", "notes")
	_ = os.MkdirAll(gsRepo, 0o755)
	_ = os.MkdirAll(otherRepo, 0o755)

	// Default: everything flows into agy only ("* -> agy").
	// Override: ~/giantswarm/** syncs bidirectionally ("claude <-> agy").
	cfg.DefaultRules = []string{"* -> agy"}
	cfg.AllProjects = true
	cfg.Projects = []config.ProjectRule{
		{Path: gsRoot, Rules: []string{"claude <-> agy"}},
	}

	now := time.Now().UTC().Truncate(time.Second)

	// Create an agy session in gsRepo (should sync back to Claude) and one in otherRepo (must NOT sync to Claude).
	if _, _, err := agy.CreateOrAppendSession(cfg.AgyDir, gsRepo, "", "GS Agy Thread", []model.Turn{
		{Role: model.RoleUser, Content: "gs question", Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agy.CreateOrAppendSession(cfg.AgyDir, otherRepo, "", "Personal Agy Thread", []model.Turn{
		{Role: model.RoleUser, Content: "personal question", Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}

	// Create a Claude session in otherRepo (SHOULD sync into agy).
	if _, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, otherRepo, "c-personal", "Personal Claude", []model.Turn{
		{Role: model.RoleUser, Content: "from claude", Timestamp: now},
	}, ""); err != nil {
		t.Fatal(err)
	}

	stats, err := SyncSessions(cfg, reg, st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if stats.SessionsCreatedAgy != 1 {
		t.Fatalf("expected 1 agy session created from personal claude, got %+v", stats)
	}
	if stats.SessionsCreatedClaude != 1 {
		t.Fatalf("expected ONLY 1 claude session created (giantswarm only), got %+v", stats)
	}

	gsClaude, _ := claude.ListSessions(cfg.ClaudeDir, gsRepo)
	if len(gsClaude) != 1 {
		t.Fatalf("expected giantswarm agy session synced to claude, got %d", len(gsClaude))
	}
	otherClaude, _ := claude.ListSessions(cfg.ClaudeDir, otherRepo)
	if len(otherClaude) != 1 || otherClaude[0].ID != "c-personal" {
		t.Fatalf("expected personal agy session NOT synced to claude, got %+v", otherClaude)
	}
}

func TestThreeAgentMeshSyncNoDuplicates(t *testing.T) {
	cfg, reg, st, ws := setupTestEnv(t)
	cfg.DefaultRules = []string{"* <-> *"}
	now := time.Now().UTC().Truncate(time.Second)

	// Start with 1 session in OpenCode -> full mesh sync should create exactly 1 in Claude and 1 in Agy (0 duplicates).
	ocID, _, err := opencode.CreateOrAppendSession(cfg.OpenCodeDir, ws, "", "Three Way", []model.Turn{
		{Role: model.RoleUser, Content: "started in opencode", Timestamp: now},
		{Role: model.RoleAssistant, Content: "replied in opencode", Timestamp: now.Add(time.Second)},
	})
	if err != nil {
		t.Fatal(err)
	}

	s1, err := SyncSessions(cfg, reg, st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s1.SessionsCreated[model.SourceClaude] != 1 || s1.SessionsCreated[model.SourceAgy] != 1 || s1.SessionsCreated[model.SourceOpenCode] != 0 {
		t.Fatalf("expected 1 claude + 1 agy created and 0 opencode duplicates, got %+v", s1)
	}

	// Second full-mesh sync must be completely idempotent (0 created, 0 updated).
	s2, err := SyncSessions(cfg, reg, st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s2.TotalSessionChanges() != 0 {
		t.Fatalf("expected idempotent 3-agent re-sync, got %+v", s2)
	}

	// Verify exact counts: 1 session in each of the 3 providers.
	cs, _ := claude.ListSessions(cfg.ClaudeDir, ws)
	as, _ := agy.ListSessions(cfg.AgyDir, ws)
	osess, _ := opencode.ListSessions(cfg.OpenCodeDir, ws)
	if len(cs) != 1 || len(as) != 1 || len(osess) != 1 || osess[0].ID != ocID {
		t.Fatalf("expected 1 session per provider, got claude=%d agy=%d opencode=%d", len(cs), len(as), len(osess))
	}
}

func TestNamedMultiInstanceClaudeProviders(t *testing.T) {
	tmp := t.TempDir()
	gsRepo := filepath.Join(tmp, "src", "giantswarm", "cluster")
	personalRepo := filepath.Join(tmp, "src", "personal", "blog")
	_ = os.MkdirAll(gsRepo, 0o755)
	_ = os.MkdirAll(personalRepo, 0o755)

	workClaudeDir := filepath.Join(tmp, "claude-work")
	personalClaudeDir := filepath.Join(tmp, "claude-personal")

	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.Providers = []config.ProviderConfig{
		{Name: "claude-work", Type: "claude", Dir: workClaudeDir},
		{Name: "claude-personal", Type: "claude", Dir: personalClaudeDir},
		{Name: "agy", Type: "agy", Dir: filepath.Join(tmp, "agy"), ConfigDir: filepath.Join(tmp, "agy-cfg")},
		{Name: "opencode", Type: "opencode", Dir: filepath.Join(tmp, "opencode"), ConfigDir: filepath.Join(tmp, "opencode-cfg")},
	}
	// Personal projects: exclude claude-work completely; claude-personal, agy, opencode sync bidirectionally.
	cfg.DefaultRules = []string{"~claude-work <-> ~claude-work"}
	cfg.AllProjects = true
	// Giant Swarm projects: claude-work, agy, opencode sync bidirectionally (exclude claude-personal).
	cfg.Projects = []config.ProjectRule{
		{Path: filepath.Join(tmp, "src", "giantswarm"), Rules: []string{"~claude-personal <-> ~claude-personal"}},
	}

	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now().UTC().Truncate(time.Second)
	// Create a personal agy session and a giantswarm agy session.
	if _, _, err := agy.CreateOrAppendSession(cfg.Providers[2].Dir, personalRepo, "", "Personal Post", []model.Turn{
		{Role: model.RoleUser, Content: "personal blog draft", Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agy.CreateOrAppendSession(cfg.Providers[2].Dir, gsRepo, "", "GS Cluster", []model.Turn{
		{Role: model.RoleUser, Content: "giantswarm cluster fix", Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncSessions(cfg, reg, st, Options{}); err != nil {
		t.Fatal(err)
	}

	workSessions, _ := claude.ListSessions(workClaudeDir, "")
	personalSessions, _ := claude.ListSessions(personalClaudeDir, "")
	if len(workSessions) != 1 || workSessions[0].Workspace != gsRepo {
		t.Fatalf("claude-work should ONLY have giantswarm session, got %+v", workSessions)
	}
	if len(personalSessions) != 1 || personalSessions[0].Workspace != personalRepo {
		t.Fatalf("claude-personal should ONLY have personal session, got %+v", personalSessions)
	}
}

func TestProviderSessionCacheReflectsExternalChanges(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	cp := claude.NewProvider(filepath.Join(tmp, "claude"))
	ap := agy.NewProvider(filepath.Join(tmp, "agy"), filepath.Join(tmp, "agy-cfg"))
	op := opencode.NewProvider(filepath.Join(tmp, "opencode"), filepath.Join(tmp, "opencode-cfg"))

	now := time.Now().UTC().Truncate(time.Second)

	// External writes directly to disk (not through Provider methods) to verify
	// mtime/size/WAL cache invalidation catches live agent writes.
	leaf, cpath, err := claude.CreateOrAppendSession(cp.Dir, ws, "c-1", "C1", []model.Turn{
		{Role: model.RoleUser, Content: "hello c", Timestamp: now},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	aid, _, err := agy.CreateOrAppendSession(ap.Dir, ws, "", "A1", []model.Turn{
		{Role: model.RoleUser, Content: "hello a", Timestamp: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	oid, _, err := opencode.CreateOrAppendSession(op.DataDir, ws, "", "O1", []model.Turn{
		{Role: model.RoleUser, Content: "hello o", Timestamp: now},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range []provider.Provider{cp, ap, op} {
		// Prime cache twice.
		s1, err := p.ListSessions("")
		if err != nil || len(s1) != 1 || len(s1[0].Turns) != 1 {
			t.Fatalf("%s initial list = %v, %+v", p.Name(), err, s1)
		}
		s2, err := p.ListSessions("")
		if err != nil || len(s2) != 1 || len(s2[0].Turns) != 1 {
			t.Fatalf("%s cached list = %v, %+v", p.Name(), err, s2)
		}
		projs, err := p.DiscoverProjects()
		if err != nil || len(projs) != 1 || projs[0].Path != ws {
			t.Fatalf("%s discover projects = %v, %+v", p.Name(), err, projs)
		}
	}

	// External appends directly on disk.
	if _, _, err := claude.CreateOrAppendSession(cp.Dir, ws, "c-1", "C1", []model.Turn{
		{Role: model.RoleAssistant, Content: "reply c", Timestamp: now.Add(time.Second)},
	}, leaf); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agy.CreateOrAppendSession(ap.Dir, ws, aid, "A1", []model.Turn{
		{Role: model.RoleAssistant, Content: "reply a", Timestamp: now.Add(time.Second)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := opencode.CreateOrAppendSession(op.DataDir, ws, oid, "O1", []model.Turn{
		{Role: model.RoleAssistant, Content: "reply o", Timestamp: now.Add(time.Second)},
	}); err != nil {
		t.Fatal(err)
	}

	for _, p := range []provider.Provider{cp, ap, op} {
		s, err := p.ListSessions("")
		if err != nil || len(s) != 1 || len(s[0].Turns) != 2 {
			t.Fatalf("%s after external append: err=%v sessions=%+v", p.Name(), err, s)
		}
	}

	// External deletion of Claude file should evict from cache.
	if err := os.Remove(cpath); err != nil {
		t.Fatal(err)
	}
	cs, err := cp.ListSessions("")
	if err != nil || len(cs) != 0 {
		t.Fatalf("claude after remove: err=%v sessions=%+v", err, cs)
	}
}

func TestToolCallSyncNativeAndProseModes(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("native maps tool_use/tool_result and drops noise tools", func(t *testing.T) {
		tmp := t.TempDir()
		ws := filepath.Join(tmp, "repo")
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
		cfg.DefaultRules = []string{"* <-> *"}
		cfg.AllProjects = true
		cfg.ToolMode = model.ToolModeNative

		reg := provider.DefaultRegistry(cfg)
		st, err := state.Open(cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()

		// Seed a Claude session with a Read tool_use + tool_result and an internal TodoWrite noise tool.
		readTool, ok := model.NormalizeToolCall("toolu_orig_1", "read_file", map[string]any{"Path": "/tmp/foo.go"})
		if !ok {
			t.Fatal("expected read_file to normalize")
		}
		readTool.Result = "package foo"
		if _, ok := model.NormalizeToolCall("toolu_noise", "update_steps", map[string]any{"steps": []any{}}); ok {
			t.Fatal("expected update_steps to be filtered as noise")
		}

		// Write directly into Claude (with native tool_use + tool_result), then sync to OpenCode and back.
		_, cpath, err := claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "sess-tool-1", "Tool Sync", []model.Turn{
			{Role: model.RoleUser, Content: "please inspect foo.go", Timestamp: now},
			{Role: model.RoleAssistant, Content: "Checking foo.go now.", ToolCalls: []model.ToolCall{readTool}, Timestamp: now.Add(time.Second)},
			{Role: model.RoleAssistant, ToolCalls: []model.ToolCall{{
				ID:      "call_2",
				Name:    "bash",
				Input:   map[string]any{"command": "go test ./...", "description": "Run tests"},
				Summary: "Ran: Run tests",
			}}, Timestamp: now.Add(2 * time.Second)},
		}, "")
		if err != nil {
			t.Fatal(err)
		}

		// Verify raw Claude JSONL contains structured tool_use + tool_result and ZERO "[tool:" text dumps.
		rawBytes, err := os.ReadFile(cpath)
		if err != nil {
			t.Fatal(err)
		}
		raw := string(rawBytes)
		if strings.Contains(raw, "[tool:") {
			t.Fatalf("Claude JSONL should not contain raw [tool: ...] text dumps:\n%s", raw)
		}
		if !strings.Contains(raw, `"type":"tool_use"`) || !strings.Contains(raw, `"name":"Read"`) || !strings.Contains(raw, `"name":"Bash"`) {
			t.Fatalf("Claude JSONL missing structured tool_use blocks:\n%s", raw)
		}
		if !strings.Contains(raw, `"type":"tool_result"`) {
			t.Fatalf("Claude JSONL missing paired tool_result blocks:\n%s", raw)
		}

		// Sync to OpenCode and Agy.
		if _, err := SyncSessions(cfg, reg, st, Options{}); err != nil {
			t.Fatal(err)
		}

		// Re-read OpenCode session: should have preserved structured ToolCalls.
		ocProv, _ := reg.Get(model.SourceOpenCode)
		ocSessions, err := ocProv.ListSessions("")
		if err != nil || len(ocSessions) != 1 {
			t.Fatalf("expected 1 opencode session, got err=%v len=%d", err, len(ocSessions))
		}
		if len(ocSessions[0].Turns) != 3 {
			t.Fatalf("expected 3 turns in opencode, got %d: %+v", len(ocSessions[0].Turns), ocSessions[0].Turns)
		}
		if len(ocSessions[0].Turns[1].ToolCalls) != 1 || ocSessions[0].Turns[1].ToolCalls[0].Name != "read" {
			t.Fatalf("expected normalized 'read' tool in opencode turn 1, got %+v", ocSessions[0].Turns[1].ToolCalls)
		}
		if ocSessions[0].Turns[1].ToolCalls[0].Result != "package foo" {
			t.Fatalf("expected preserved tool result in opencode, got %q", ocSessions[0].Turns[1].ToolCalls[0].Result)
		}

		// Second sync must be a no-op (idempotent).
		stats2, err := SyncSessions(cfg, reg, st, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(stats2.SessionsCreated) != 0 || len(stats2.SessionsUpdated) != 0 {
			t.Fatalf("expected idempotent second sync, got %+v", stats2)
		}
	})

	t.Run("none mode syncs prose only", func(t *testing.T) {
		tmp := t.TempDir()
		ws := filepath.Join(tmp, "repo")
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
		cfg.DefaultRules = []string{"* <-> *"}
		cfg.AllProjects = true
		cfg.ToolMode = model.ToolModeNone

		reg := provider.DefaultRegistry(cfg)
		st, err := state.Open(cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()

		readTool, _ := model.NormalizeToolCall("toolu_p1", "Read", map[string]any{"file_path": "/tmp/a.go"})
		if _, _, err := claude.CreateOrAppendSession(cfg.ClaudeDir, ws, "sess-prose-1", "Prose Only", []model.Turn{
			{Role: model.RoleUser, Content: "summarize a.go", Timestamp: now},
			{Role: model.RoleAssistant, ToolCalls: []model.ToolCall{readTool}, Timestamp: now.Add(time.Second)},
			{Role: model.RoleAssistant, Content: "a.go defines the HTTP server.", Timestamp: now.Add(2 * time.Second)},
		}, ""); err != nil {
			t.Fatal(err)
		}

		if _, err := SyncSessions(cfg, reg, st, Options{}); err != nil {
			t.Fatal(err)
		}

		// OpenCode should have ONLY the 2 prose turns (tool-only turn dropped, zero ToolCalls).
		ocProv, _ := reg.Get(model.SourceOpenCode)
		ocSessions, err := ocProv.ListSessions("")
		if err != nil || len(ocSessions) != 1 {
			t.Fatalf("expected 1 opencode session, got err=%v len=%d", err, len(ocSessions))
		}
		if len(ocSessions[0].Turns) != 2 {
			t.Fatalf("expected 2 prose turns in opencode, got %d: %+v", len(ocSessions[0].Turns), ocSessions[0].Turns)
		}
		for _, turn := range ocSessions[0].Turns {
			if len(turn.ToolCalls) != 0 {
				t.Fatalf("expected 0 tool calls in prose mode, got %+v", turn.ToolCalls)
			}
		}

		// Idempotent second sync.
		stats2, err := SyncSessions(cfg, reg, st, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(stats2.SessionsCreated) != 0 || len(stats2.SessionsUpdated) != 0 {
			t.Fatalf("expected idempotent second sync in prose mode, got %+v", stats2)
		}
	})
}

func TestForceReapplyRebuildsSynthesizedOnly(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "repo")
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
	cfg.DefaultRules = []string{"* <-> *"}
	cfg.AllProjects = true
	cfg.ToolMode = model.ToolModeNative

	// Write a native Claude JSONL directly (model: claude-opus-4-6, thinking, Read tool_use + tool_result, prose reply).
	cpath := claude.SessionPath(cfg.ClaudeDir, ws, "native-claude-1")
	if err := os.MkdirAll(filepath.Dir(cpath), 0o755); err != nil {
		t.Fatal(err)
	}
	nativeJSONL := strings.Join([]string{
		`{"type":"user","uuid":"u1","sessionId":"native-claude-1","cwd":"` + ws + `","timestamp":"2026-12-07T10:00:00Z","message":{"role":"user","content":"check main.go"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"native-claude-1","cwd":"` + ws + `","timestamp":"2026-12-07T10:00:01Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"thinking","thinking":"I should inspect main.go first."},{"type":"tool_use","id":"toolu_native_1","name":"Read","input":{"file_path":"/tmp/main.go"}}]}}`,
		`{"type":"user","uuid":"u2","parentUuid":"a1","sessionId":"native-claude-1","cwd":"` + ws + `","timestamp":"2026-12-07T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_native_1","content":"package main\nfunc main() {}"}]}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","sessionId":"native-claude-1","cwd":"` + ws + `","timestamp":"2026-12-07T10:00:03Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"main.go is an empty entry point."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(cpath, []byte(nativeJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Initial sync with native tools.
	if _, err := SyncSessions(cfg, reg, st, Options{}); err != nil {
		t.Fatal(err)
	}

	cp, _ := reg.Get(model.SourceClaude)
	op, _ := reg.Get(model.SourceOpenCode)
	ap, _ := reg.Get(model.SourceAgy)

	if cp.IsSynthesizedSession(ws, "native-claude-1") {
		t.Fatal("native Claude session must not be marked synthesized")
	}

	ocList, _ := op.ListSessions("")
	if len(ocList) != 1 || len(ocList[0].Turns) != 3 {
		t.Fatalf("expected 1 opencode session with 3 turns, got %+v", ocList)
	}
	ocID := ocList[0].ID
	if !op.IsSynthesizedSession(ws, ocID) {
		t.Fatal("opencode copy should be marked synthesized")
	}
	if ocList[0].Turns[1].Thinking != "I should inspect main.go first." {
		t.Fatalf("expected thinking preserved in opencode, got %q", ocList[0].Turns[1].Thinking)
	}
	if len(ocList[0].Turns[1].ToolCalls) != 1 || ocList[0].Turns[1].ToolCalls[0].Result != "package main\nfunc main() {}" {
		t.Fatalf("expected tool_result preserved in opencode, got %+v", ocList[0].Turns[1].ToolCalls)
	}

	agyList, _ := ap.ListSessions("")
	if len(agyList) != 1 || !ap.IsSynthesizedSession(ws, agyList[0].ID) {
		t.Fatalf("expected 1 synthesized agy session, got %+v", agyList)
	}

	// Reapply with Force + ToolModeNone: OpenCode should rebuild in place (same ID) with 2 prose turns;
	// native Claude session must remain untouched.
	statsForceNone, err := SyncSessions(cfg, reg, st, Options{Force: true, ToolMode: model.ToolModeNone})
	if err != nil {
		t.Fatal(err)
	}
	if statsForceNone.SessionsUpdated[model.SourceOpenCode] != 1 {
		t.Fatalf("expected opencode session reapplied, got %+v", statsForceNone)
	}
	if statsForceNone.SessionsUpdated[model.SourceClaude] != 0 {
		t.Fatalf("native claude session must not be overwritten by --force, got %+v", statsForceNone)
	}
	ocAfterNone, _ := op.ListSessions("")
	if len(ocAfterNone) != 1 || ocAfterNone[0].ID != ocID || len(ocAfterNone[0].Turns) != 2 {
		t.Fatalf("expected opencode %s rebuilt with 2 prose turns, got %+v", ocID, ocAfterNone)
	}

	// Reapply again with Force + ToolModeNative: OpenCode rebuilds back to 3 turns with tool + result!
	if _, err := SyncSessions(cfg, reg, st, Options{Force: true, ToolMode: model.ToolModeNative}); err != nil {
		t.Fatal(err)
	}
	ocAfterNative, _ := op.ListSessions("")
	if len(ocAfterNative) != 1 || ocAfterNative[0].ID != ocID || len(ocAfterNative[0].Turns) != 3 {
		t.Fatalf("expected opencode %s rebuilt with 3 native turns, got %+v", ocID, ocAfterNative)
	}
	if len(ocAfterNative[0].Turns[1].ToolCalls) != 1 || ocAfterNative[0].Turns[1].ToolCalls[0].Result != "package main\nfunc main() {}" {
		t.Fatalf("expected tool_result restored after --force native, got %+v", ocAfterNative[0].Turns[1].ToolCalls)
	}
}
