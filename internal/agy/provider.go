package agy

import (
	"path/filepath"

	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/model"
)

// Provider implements provider.Provider for Antigravity CLI (agy).
type Provider struct {
	Dir       string // ~/.gemini/antigravity-cli
	ConfigDir string // ~/.gemini/config
	Alias     model.Source
}

func NewProvider(agyDir, agyConfigDir string) *Provider {
	return &Provider{
		Dir:       agyDir,
		ConfigDir: agyConfigDir,
		Alias:     model.SourceAgy,
	}
}

func NewNamedProvider(name model.Source, agyDir, agyConfigDir string) *Provider {
	if name == "" {
		name = model.SourceAgy
	}
	return &Provider{Dir: agyDir, ConfigDir: agyConfigDir, Alias: name}
}

func (p *Provider) Name() model.Source {
	if p.Alias != "" {
		return p.Alias
	}
	return model.SourceAgy
}

func (p *Provider) DisplayName() string {
	if p.Name() == model.SourceAgy {
		return "Antigravity (agy)"
	}
	return "Antigravity (" + string(p.Name()) + ")"
}

func (p *Provider) RootDir() string { return p.Dir }

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	sessions, err := ListSessions(p.Dir, workspaceFilter)
	for i := range sessions {
		sessions[i].Source = p.Name()
	}
	return sessions, err
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	s, err := ReadSession(p.Dir, id)
	if s != nil {
		s.Source = p.Name()
	}
	return s, err
}

func (p *Provider) FindSession(idOrPrefix string) (*model.Session, error) {
	s, err := FindSession(p.Dir, idOrPrefix)
	if s != nil {
		s.Source = p.Name()
	}
	return s, err
}

func (p *Provider) DiscoverProjects() ([]model.ProjectInfo, error) {
	projs, err := DiscoverProjects(p.Dir)
	if err != nil {
		return nil, err
	}
	for i := range projs {
		projs[i].Counts = map[model.Source]int{p.Name(): projs[i].AgyCount}
	}
	return projs, nil
}

func (p *Provider) CreateOrAppendSession(workspace, sessionID, title string, turns []model.Turn, _ string) (string, string, string, error) {
	convID, dbPath, err := CreateOrAppendSession(p.Dir, workspace, sessionID, title, turns)
	return convID, "", dbPath, err
}

func (p *Provider) MoveSession(sessionID, targetWorkspace string) (string, string, error) {
	oldWS, err := MoveSession(p.Dir, sessionID, targetWorkspace)
	return oldWS, ConversationDBPath(p.Dir, sessionID), err
}

func (p *Provider) SessionPath(_, sessionID string) string {
	return ConversationDBPath(p.Dir, sessionID)
}

func (p *Provider) GlobalSkillsDir() string {
	return filepath.Join(p.ConfigDir, "skills")
}

func (p *Provider) ProjectSkillsDir(workspace string) string {
	return filepath.Join(workspace, ".agents", "skills")
}

func (p *Provider) ProjectMemoryDir(workspace string) string {
	return filepath.Join(p.ConfigDir, "memory", claude.EncodeProjectPath(workspace))
}

func (p *Provider) ProjectRuleFile(workspace string) string {
	return filepath.Join(workspace, "AGENTS.md")
}

func (p *Provider) GlobalRuleFile() string {
	return filepath.Join(p.ConfigDir, "rules", "global.md")
}

func (p *Provider) WatchDirs() []string {
	return []string{
		filepath.Join(p.Dir, "conversations"),
		filepath.Join(p.ConfigDir, "skills"),
		filepath.Join(p.ConfigDir, "memory"),
	}
}
