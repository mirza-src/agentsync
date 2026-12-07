package agy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/mirza-src/agentsync/internal/claude"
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

type pairSig struct {
	db  fileSig
	wal fileSig
}

type agyCacheKey struct {
	db       fileSig
	wal      fileSig
	ann      fileSig
	sumTitle string
	sumWS    string
}

type cachedAgySession struct {
	key      agyCacheKey
	sess     model.Session
	hasTurns bool
}

// Provider implements provider.Provider for Antigravity CLI (agy).
type Provider struct {
	Dir       string // ~/.gemini/antigravity-cli
	ConfigDir string // ~/.gemini/config
	Alias     model.Source

	mu           sync.Mutex
	sumSig       pairSig
	summaries    map[string]summaryMeta
	sessionCache map[string]cachedAgySession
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

func (p *Provider) invalidateCache(convID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sumSig = pairSig{}
	p.summaries = nil
	if convID == "" {
		p.sessionCache = nil
	} else {
		delete(p.sessionCache, convID)
	}
}

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	convDir := filepath.Join(p.Dir, "conversations")
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.sessionCache == nil {
		p.sessionCache = make(map[string]cachedAgySession)
	}

	sumPath := SummariesDBPath(p.Dir)
	curSumSig := pairSig{
		db:  statSig(sumPath),
		wal: statSig(sumPath + "-wal"),
	}
	if curSumSig != p.sumSig || p.summaries == nil {
		p.summaries = loadSummariesMap(p.Dir)
		p.sumSig = curSumSig
	}

	cleanFilter := ""
	if workspaceFilter != "" {
		cleanFilter = filepath.Clean(workspaceFilter)
	}

	seen := make(map[string]struct{}, len(entries))
	var out []model.Session
	srcName := p.Name()

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") || strings.Contains(e.Name(), ".sync-conflict-") {
			continue
		}
		convID := strings.TrimSuffix(e.Name(), ".db")
		seen[convID] = struct{}{}

		dbPath := filepath.Join(convDir, e.Name())
		sum := p.summaries[convID]
		key := agyCacheKey{
			db:       statSig(dbPath),
			wal:      statSig(dbPath + "-wal"),
			ann:      statSig(filepath.Join(p.Dir, "annotations", convID+".pbtxt")),
			sumTitle: sum.title,
			sumWS:    sum.workspace,
		}

		entry, ok := p.sessionCache[convID]
		if !ok || entry.key != key {
			sess, rerr := readSessionWithSummary(p.Dir, convID, sum)
			if rerr != nil {
				continue
			}
			entry = cachedAgySession{
				key:      key,
				sess:     *sess,
				hasTurns: len(sess.Turns) > 0,
			}
			p.sessionCache[convID] = entry
		}
		if !entry.hasTurns {
			continue
		}
		s := entry.sess
		s.Source = srcName
		if cleanFilter != "" && filepath.Clean(s.Workspace) != cleanFilter {
			continue
		}
		out = append(out, s)
	}

	for id := range p.sessionCache {
		if _, ok := seen[id]; !ok {
			delete(p.sessionCache, id)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	s, err := ReadSession(p.Dir, id)
	if s != nil {
		s.Source = p.Name()
	}
	return s, err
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
		return nil, fmt.Errorf("ambiguous agy conversation prefix %q (%d matches)", idOrPrefix, len(matches))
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
		proj.AgyCount++
		if s.UpdatedAt.After(proj.LastModified) {
			proj.LastModified = s.UpdatedAt
		}
	}
	out := make([]model.ProjectInfo, 0, len(byPath))
	for _, proj := range byPath {
		proj.Counts = map[model.Source]int{p.Name(): proj.AgyCount}
		out = append(out, *proj)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func (p *Provider) CreateOrAppendSession(workspace, sessionID, title string, turns []model.Turn, _ string) (string, string, string, error) {
	convID, dbPath, err := CreateOrAppendSession(p.Dir, workspace, sessionID, title, turns)
	if err == nil {
		p.invalidateCache(convID)
	}
	return convID, "", dbPath, err
}

func (p *Provider) ReplaceSession(workspace, sessionID, title string, turns []model.Turn) (string, string, string, error) {
	convID, dbPath, err := ReplaceSession(p.Dir, workspace, sessionID, title, turns)
	if err == nil {
		p.invalidateCache(convID)
	}
	return convID, "", dbPath, err
}

func (p *Provider) IsSynthesizedSession(_, sessionID string) bool {
	return IsSynthesizedSession(p.Dir, sessionID)
}

func (p *Provider) MoveSession(sessionID, targetWorkspace string) (string, string, error) {
	oldWS, err := MoveSession(p.Dir, sessionID, targetWorkspace)
	if err == nil {
		p.invalidateCache(sessionID)
	}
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
