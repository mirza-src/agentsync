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
}

func NewProvider(agyDir, agyConfigDir string) *Provider {
	return &Provider{
		Dir:       agyDir,
		ConfigDir: agyConfigDir,
	}
}

func (p *Provider) Name() model.Source  { return model.SourceAgy }
func (p *Provider) DisplayName() string { return "Antigravity (agy)" }
func (p *Provider) RootDir() string     { return p.Dir }

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	return ListSessions(p.Dir, workspaceFilter)
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	return ReadSession(p.Dir, id)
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
		projs[i].Counts[model.SourceAgy] = projs[i].AgyCount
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
