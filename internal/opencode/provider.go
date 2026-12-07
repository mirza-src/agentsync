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
	Alias     model.Source
}

func NewProvider(dataDir, configDir string) *Provider {
	return &Provider{
		DataDir:   dataDir,
		ConfigDir: configDir,
		Alias:     model.SourceOpenCode,
	}
}

func NewNamedProvider(name model.Source, dataDir, configDir string) *Provider {
	if name == "" {
		name = model.SourceOpenCode
	}
	return &Provider{DataDir: dataDir, ConfigDir: configDir, Alias: name}
}

func (p *Provider) Name() model.Source {
	if p.Alias != "" {
		return p.Alias
	}
	return model.SourceOpenCode
}

func (p *Provider) DisplayName() string {
	if p.Name() == model.SourceOpenCode {
		return "OpenCode"
	}
	return "OpenCode (" + string(p.Name()) + ")"
}

func (p *Provider) RootDir() string { return p.DataDir }

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	sessions, err := ListSessions(p.DataDir, workspaceFilter)
	for i := range sessions {
		sessions[i].Source = p.Name()
	}
	return sessions, err
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	s, err := ReadSession(p.DataDir, id)
	if s != nil {
		s.Source = p.Name()
	}
	return s, err
}

func (p *Provider) FindSession(idOrPrefix string) (*model.Session, error) {
	s, err := FindSession(p.DataDir, idOrPrefix)
	if s != nil {
		s.Source = p.Name()
	}
	return s, err
}

func (p *Provider) DiscoverProjects() ([]model.ProjectInfo, error) {
	projs, err := DiscoverProjects(p.DataDir)
	if err != nil {
		return nil, err
	}
	for i := range projs {
		cnt := projs[i].Counts[model.SourceOpenCode]
		projs[i].Counts = map[model.Source]int{p.Name(): cnt}
	}
	return projs, nil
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
