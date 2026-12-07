package claude

import (
	"path/filepath"

	"github.com/mirza-src/agentsync/internal/model"
)

// Provider implements provider.Provider for Claude Code (supports multiple named instances).
type Provider struct {
	Dir   string
	Alias model.Source
}

func NewProvider(claudeDir string) *Provider {
	return &Provider{Dir: claudeDir, Alias: model.SourceClaude}
}

func NewNamedProvider(name model.Source, claudeDir string) *Provider {
	if name == "" {
		name = model.SourceClaude
	}
	return &Provider{Dir: claudeDir, Alias: name}
}

func (p *Provider) Name() model.Source {
	if p.Alias != "" {
		return p.Alias
	}
	return model.SourceClaude
}

func (p *Provider) DisplayName() string {
	if p.Name() == model.SourceClaude {
		return "Claude Code"
	}
	return "Claude Code (" + string(p.Name()) + ")"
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
	s, err := FindSession(p.Dir, id)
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
		projs[i].Counts = map[model.Source]int{p.Name(): projs[i].ClaudeCount}
	}
	return projs, nil
}

func (p *Provider) CreateOrAppendSession(workspace, sessionID, title string, turns []model.Turn, cursor string) (string, string, string, error) {
	leaf, path, err := CreateOrAppendSession(p.Dir, workspace, sessionID, title, turns, cursor)
	if err != nil {
		return "", "", "", err
	}
	if sessionID == "" {
		if s, rerr := ReadSession(path); rerr == nil {
			sessionID = s.ID
		}
	}
	return sessionID, leaf, path, nil
}

func (p *Provider) MoveSession(sessionID, targetWorkspace string) (string, string, error) {
	return MoveSession(p.Dir, sessionID, targetWorkspace)
}

func (p *Provider) SessionPath(workspace, sessionID string) string {
	return SessionPath(p.Dir, workspace, sessionID)
}

func (p *Provider) GlobalSkillsDir() string {
	return filepath.Join(p.Dir, "skills")
}

func (p *Provider) ProjectSkillsDir(workspace string) string {
	return filepath.Join(workspace, ".claude", "skills")
}

func (p *Provider) ProjectMemoryDir(workspace string) string {
	return MemoryDir(p.Dir, workspace)
}

func (p *Provider) ProjectRuleFile(workspace string) string {
	return filepath.Join(workspace, "CLAUDE.md")
}

func (p *Provider) GlobalRuleFile() string {
	return filepath.Join(p.Dir, "CLAUDE.md")
}

func (p *Provider) WatchDirs() []string {
	return []string{
		filepath.Join(p.Dir, "projects"),
		filepath.Join(p.Dir, "skills"),
	}
}
