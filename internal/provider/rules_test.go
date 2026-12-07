package provider

import (
	"testing"

	"github.com/mirza-src/agentsync/internal/model"
)

type stubProvider struct{ name model.Source }

func (s stubProvider) Name() model.Source                                     { return s.name }
func (s stubProvider) DisplayName() string                                    { return string(s.name) }
func (s stubProvider) RootDir() string                                        { return "" }
func (s stubProvider) ListSessions(string) ([]model.Session, error)           { return nil, nil }
func (s stubProvider) ReadSession(string) (*model.Session, error)             { return nil, nil }
func (s stubProvider) FindSession(string) (*model.Session, error)             { return nil, nil }
func (s stubProvider) DiscoverProjects() ([]model.ProjectInfo, error)         { return nil, nil }
func (s stubProvider) CreateOrAppendSession(string, string, string, []model.Turn, string) (string, string, string, error) {
	return "", "", "", nil
}
func (s stubProvider) MoveSession(string, string) (string, string, error) { return "", "", nil }
func (s stubProvider) SessionPath(string, string) string                  { return "" }
func (s stubProvider) GlobalSkillsDir() string                            { return "" }
func (s stubProvider) ProjectSkillsDir(string) string                     { return "" }
func (s stubProvider) ProjectMemoryDir(string) string                     { return "" }
func (s stubProvider) ProjectRuleFile(string) string                      { return "" }
func (s stubProvider) GlobalRuleFile() string                             { return "" }
func (s stubProvider) WatchDirs() []string                                { return nil }
func (s stubProvider) ReplaceSession(string, string, string, []model.Turn) (string, string, string, error) {
	return "", "", "", nil
}
func (s stubProvider) IsSynthesizedSession(string, string) bool { return false }

func TestResolveRulesMultiAgent(t *testing.T) {
	reg := NewRegistry(
		stubProvider{name: "claude"},
		stubProvider{name: "agy"},
		stubProvider{name: "opencode"},
	)

	// Fan-in: * -> agy (claude->agy and opencode->agy, never agy->*)
	pairs, err := reg.ResolveRules([]string{"* -> agy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 2 {
		t.Fatalf("expected 2 pairs for '* -> agy' with 3 agents, got %d", len(pairs))
	}
	if !reg.AllowsDirection([]string{"* -> agy"}, "claude", "agy") ||
		!reg.AllowsDirection([]string{"* -> agy"}, "opencode", "agy") ||
		reg.AllowsDirection([]string{"* -> agy"}, "agy", "claude") {
		t.Fatalf("unexpected direction resolution for '* -> agy'")
	}

	// Composite rules: claude <-> agy plus opencode -> agy
	comp := []string{"claude <-> agy", "opencode -> agy"}
	pairs, err = reg.ResolveRules(comp)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 3 {
		t.Fatalf("expected 3 pairs for composite rule, got %d", len(pairs))
	}

	// Full mesh: * <-> * (3 * 2 = 6 pairs)
	pairs, err = reg.ResolveRules([]string{"* <-> *"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 6 {
		t.Fatalf("expected 6 pairs for '* <-> *' with 3 agents, got %d", len(pairs))
	}

	// Disabled: none
	pairs, err = reg.ResolveRules([]string{"none"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 0 {
		t.Fatalf("expected 0 pairs for 'none', got %d", len(pairs))
	}

	// BuildRuleFromFlags CLI sugar
	r1, err := BuildRuleFromFlags("all", "agy", false)
	if err != nil || r1 != "* -> agy" {
		t.Fatalf("BuildRuleFromFlags(all, agy, false) = %q, %v", r1, err)
	}
	r2, err := BuildRuleFromFlags("claude,opencode", "agy", false)
	if err != nil || r2 != "claude+opencode -> agy" {
		t.Fatalf("BuildRuleFromFlags(claude,opencode, agy, false) = %q, %v", r2, err)
	}
	r3, err := BuildRuleFromFlags("claude", "agy", true)
	if err != nil || r3 != "claude <-> agy" {
		t.Fatalf("BuildRuleFromFlags(claude, agy, true) = %q, %v", r3, err)
	}

	// Negation: "* -> ~claude" means everyone sends to every agent except claude:
	// claude->agy, claude->opencode, agy->opencode, opencode->agy (4 pairs; nothing into claude).
	negPairs, err := reg.ResolveRules([]string{"* -> ~claude"})
	if err != nil {
		t.Fatal(err)
	}
	if len(negPairs) != 4 {
		t.Fatalf("expected 4 pairs for '* -> ~claude', got %d", len(negPairs))
	}
	if reg.AllowsDirection([]string{"* -> ~claude"}, "agy", "claude") ||
		reg.AllowsDirection([]string{"* -> ~claude"}, "opencode", "claude") {
		t.Fatalf("'* -> ~claude' must never allow writes into claude")
	}
	if !reg.AllowsDirection([]string{"* -> ~claude"}, "claude", "agy") ||
		!reg.AllowsDirection([]string{"* -> ~claude"}, "claude", "opencode") ||
		!reg.AllowsDirection([]string{"* -> ~claude"}, "agy", "opencode") ||
		!reg.AllowsDirection([]string{"* -> ~claude"}, "opencode", "agy") {
		t.Fatalf("'* -> ~claude' missing expected outgoing/peer pairs")
	}

	// "!claude" works identically to "~claude".
	bangPairs, err := reg.ResolveRules([]string{"* -> !claude"})
	if err != nil || len(bangPairs) != 4 {
		t.Fatalf("expected 4 pairs for '* -> !claude', got %d (err=%v)", len(bangPairs), err)
	}
}
