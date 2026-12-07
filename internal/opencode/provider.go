package opencode

import (
	"path/filepath"

	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/model"
)

// Provider implements provider.Provider for OpenCode.
type Provider struct {
	DataDir   string // ~/.local/share/opencode
	ConfigDir string // ~/.config/opencode
}

func NewProvider(dataDir, configDir string) *Provider {
	return &Provider{
		DataDir:   dataDir,
		ConfigDir: configDir,
	}
}

func (p *Provider) Name() model.Source  { return model.SourceOpenCode }
func (p *Provider) DisplayName() string { return "OpenCode" }
func (p *Provider) RootDir() string     { return p.DataDir }

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	return ListSessions(p.DataDir, workspaceFilter)
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	return ReadSession(p.DataDir, id)
}

func (p *Provider) FindSession(idOrPrefix string) (*model.Session, error) {
	return FindSession(p.DataDir, idOrPrefix)
}

func (p *Provider) DiscoverProjects() ([]model.ProjectInfo, error) {
	return DiscoverProjects(p.DataDir)
}

func (p *Provider) CreateOrAppendSession(workspace, sessionID, title string, turns []model.Turn, _ string) (string, string, string, error) {
	id, dbPath, err := CreateOrAppendSession(p.DataDir, workspace, sessionID, title, turns)
	return id, "", dbPath, err
}

func (p *Provider) MoveSession(sessionID, targetWorkspace string) (string, string, error) {
	return MoveSession(p.DataDir, sessionID, targetWorkspace)
}

func (p *Provider) SessionPath(_, _ string) string {
	return DBPath(p.DataDir)
}

func (p *Provider) GlobalSkillsDir() string {
	return filepath.Join(p.ConfigDir, "skills")
}

func (p *Provider) ProjectSkillsDir(workspace string) string {
	return filepath.Join(workspace, ".opencode", "skills")
}

func (p *Provider) ProjectMemoryDir(workspace string) string {
	return filepath.Join(p.DataDir, "memory", claude.EncodeProjectPath(workspace))
}

func (p *Provider) ProjectRuleFile(workspace string) string {
	return filepath.Join(workspace, "AGENTS.md")
}

func (p *Provider) GlobalRuleFile() string {
	return filepath.Join(p.ConfigDir, "AGENTS.md")
}

func (p *Provider) WatchDirs() []string {
	return []string{
		p.DataDir,
		filepath.Join(p.ConfigDir, "skills"),
		filepath.Join(p.DataDir, "memory"),
	}
}
