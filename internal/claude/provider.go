package claude

import (
	"path/filepath"

	"github.com/mirza-src/agentsync/internal/model"
)

// Provider implements provider.Provider for Claude Code.
type Provider struct {
	Dir string
}

func NewProvider(claudeDir string) *Provider {
	return &Provider{Dir: claudeDir}
}

func (p *Provider) Name() model.Source { return model.SourceClaude }
func (p *Provider) DisplayName() string { return "Claude Code" }
func (p *Provider) RootDir() string     { return p.Dir }

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	return ListSessions(p.Dir, workspaceFilter)
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	return FindSession(p.Dir, id)
}

func (p *Provider) FindSession(idOrPrefix string) (*model.Session, error) {
	return FindSession(p.Dir, idOrPrefix)
}

func (p *Provider) DiscoverProjects() ([]model.ProjectInfo, error) {
	projs, err := DiscoverProjects(p.Dir)
	if err != nil {
		return nil, err
	}
	for i := range projs {
		if projs[i].Counts == nil {
			projs[i].Counts = map[model.Source]int{}
		}
		projs[i].Counts[model.SourceClaude] = projs[i].ClaudeCount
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
