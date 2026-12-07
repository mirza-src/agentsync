package claude

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/mirza-src/agentsync/internal/model"
)

type fileSig struct {
	exists bool
	size   int64
	mtime  int64
}

func statSig(path string) fileSig {
	info, err := os.Stat(path)
	if err != nil {
		return fileSig{}
	}
	return fileSig{exists: true, size: info.Size(), mtime: info.ModTime().UnixNano()}
}

type cachedSession struct {
	sig      fileSig
	sess     model.Session
	hasTurns bool
}

// Provider implements provider.Provider for Claude Code (supports multiple named instances).
type Provider struct {
	Dir   string
	Alias model.Source

	mu             sync.Mutex
	histSig        fileSig
	histWorkspaces map[string]string
	sessionCache   map[string]cachedSession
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

func (p *Provider) invalidateCache() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.histSig = fileSig{}
	p.histWorkspaces = nil
	p.sessionCache = nil
}

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	projectsDir := filepath.Join(p.Dir, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.sessionCache == nil {
		p.sessionCache = make(map[string]cachedSession)
	}

	hSig := statSig(filepath.Join(p.Dir, "history.jsonl"))
	if hSig != p.histSig || p.histWorkspaces == nil {
		p.histWorkspaces = loadHistoryProjectMap(p.Dir)
		p.histSig = hSig
	}

	cleanFilter := ""
	if workspaceFilter != "" {
		cleanFilter = filepath.Clean(workspaceFilter)
	}

	seen := make(map[string]struct{})
	var sessions []model.Session
	srcName := p.Name()

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirPath := filepath.Join(projectsDir, e.Name())
		files, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			// Skip syncthing conflict copies or agent sub-transcripts.
			if strings.Contains(f.Name(), ".sync-conflict-") || strings.HasPrefix(f.Name(), "agent-") {
				continue
			}
			full := filepath.Join(dirPath, f.Name())
			seen[full] = struct{}{}

			info, ierr := f.Info()
			if ierr != nil {
				continue
			}
			sig := fileSig{exists: true, size: info.Size(), mtime: info.ModTime().UnixNano()}

			entry, ok := p.sessionCache[full]
			if !ok || entry.sig != sig {
				sess, rerr := ReadSession(full)
				if rerr != nil {
					continue
				}
				entry = cachedSession{
					sig:      sig,
					sess:     *sess,
					hasTurns: len(sess.Turns) > 0,
				}
				p.sessionCache[full] = entry
			}
			if !entry.hasTurns {
				continue
			}
			s := entry.sess
			s.Source = srcName
			if s.Workspace == "" {
				if ws, wok := p.histWorkspaces[s.ID]; wok {
					s.Workspace = ws
				}
			}
			if cleanFilter != "" && filepath.Clean(s.Workspace) != cleanFilter {
				continue
			}
			sessions = append(sessions, s)
		}
	}

	for path := range p.sessionCache {
		if _, ok := seen[path]; !ok {
			delete(p.sessionCache, path)
		}
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
	})
	return sessions, nil
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	return p.FindSession(id)
}

func (p *Provider) FindSession(idOrPrefix string) (*model.Session, error) {
	sessions, err := p.ListSessions("")
	if err != nil {
		return nil, err
	}
	var matches []model.Session
	for _, s := range sessions {
		if s.ID == idOrPrefix {
			return &s, nil
		}
		if strings.HasPrefix(s.ID, idOrPrefix) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 1 {
		return &matches[0], nil
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("ambiguous Claude session prefix %q (%d matches)", idOrPrefix, len(matches))
	}
	return nil, os.ErrNotExist
}

func (p *Provider) DiscoverProjects() ([]model.ProjectInfo, error) {
	sessions, err := p.ListSessions("")
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]*model.ProjectInfo)
	for _, s := range sessions {
		if s.Workspace == "" {
			continue
		}
		ws := filepath.Clean(s.Workspace)
		proj, ok := byPath[ws]
		if !ok {
			proj = &model.ProjectInfo{Path: ws}
			byPath[ws] = proj
		}
		proj.ClaudeCount++
		if s.UpdatedAt.After(proj.LastModified) {
			proj.LastModified = s.UpdatedAt
		}
	}
	for ws, proj := range byPath {
		if _, err := os.Stat(filepath.Join(MemoryDir(p.Dir, ws), "MEMORY.md")); err == nil {
			proj.HasMemory = true
		}
		if _, err := os.Stat(filepath.Join(ws, ".claude", "skills")); err == nil {
			proj.HasSkills = true
		}
		proj.Counts = map[model.Source]int{p.Name(): proj.ClaudeCount}
	}
	out := make([]model.ProjectInfo, 0, len(byPath))
	for _, proj := range byPath {
		out = append(out, *proj)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func (p *Provider) CreateOrAppendSession(workspace, sessionID, title string, turns []model.Turn, cursor string) (string, string, string, error) {
	leaf, path, err := CreateOrAppendSession(p.Dir, workspace, sessionID, title, turns, cursor)
	if err != nil {
		return "", "", "", err
	}
	p.invalidateCache()
	if sessionID == "" {
		if s, rerr := ReadSession(path); rerr == nil {
			sessionID = s.ID
		}
	}
	return sessionID, leaf, path, nil
}

func (p *Provider) ReplaceSession(workspace, sessionID, title string, turns []model.Turn) (string, string, string, error) {
	leaf, path, err := ReplaceSession(p.Dir, workspace, sessionID, title, turns)
	if err != nil {
		return "", "", "", err
	}
	p.invalidateCache()
	if sessionID == "" {
		if s, rerr := ReadSession(path); rerr == nil {
			sessionID = s.ID
		}
	}
	return sessionID, leaf, path, nil
}

func (p *Provider) IsSynthesizedSession(workspace, sessionID string) bool {
	return IsSynthesizedSession(p.Dir, workspace, sessionID)
}

func (p *Provider) MoveSession(sessionID, targetWorkspace string) (string, string, error) {
	oldWS, newPath, err := MoveSession(p.Dir, sessionID, targetWorkspace)
	if err == nil {
		p.invalidateCache()
	}
	return oldWS, newPath, err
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
