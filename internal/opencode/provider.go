package opencode

import (
	"database/sql"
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

type openCodeRowKey struct {
	directory string
	title     string
	createdMs int64
	updatedMs int64
	msgCount  int
}

type cachedOpenCodeSession struct {
	key      openCodeRowKey
	sess     model.Session
	hasTurns bool
}

// Provider implements provider.Provider for OpenCode.
type Provider struct {
	DataDir   string // ~/.local/share/opencode
	ConfigDir string // ~/.config/opencode
	Alias     model.Source

	mu          sync.Mutex
	hasSnapshot bool
	dbSig       pairSig
	cachedList  []model.Session
	byID        map[string]cachedOpenCodeSession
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

func (p *Provider) invalidateCache(sessionID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hasSnapshot = false
	p.dbSig = pairSig{}
	p.cachedList = nil
	if sessionID == "" {
		p.byID = nil
	} else {
		delete(p.byID, sessionID)
	}
}

func (p *Provider) ListSessions(workspaceFilter string) ([]model.Session, error) {
	dbPath := DBPath(p.DataDir)
	curSig := pairSig{
		db:  statSig(dbPath),
		wal: statSig(dbPath + "-wal"),
	}
	if !curSig.db.exists {
		p.invalidateCache("")
		return nil, nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.hasSnapshot || p.dbSig != curSig {
		db, err := openSQLite(dbPath, true)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
		defer db.Close()

		var exists string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='session_v2'`).Scan(&exists); err != nil {
			p.hasSnapshot = true
			p.dbSig = curSig
			p.cachedList = nil
			p.byID = nil
			return nil, nil
		}

		rows, err := db.Query(`
			SELECT s.id, s.directory, s.title, s.time_created, s.time_updated,
			       (SELECT COUNT(*) FROM session_message m WHERE m.session_id = s.id AND m.type IN ('user', 'assistant'))
			FROM session_v2 s
			WHERE s.parent_id IS NULL AND s.time_archived IS NULL
			ORDER BY s.time_updated DESC
		`)
		if err != nil {
			return nil, err
		}

		type rowMeta struct {
			id  string
			key openCodeRowKey
		}
		var metas []rowMeta
		for rows.Next() {
			var id string
			var title sql.NullString
			var k openCodeRowKey
			if err := rows.Scan(&id, &k.directory, &title, &k.createdMs, &k.updatedMs, &k.msgCount); err != nil {
				continue
			}
			k.title = title.String
			metas = append(metas, rowMeta{id: id, key: k})
		}
		rows.Close()

		if p.byID == nil {
			p.byID = make(map[string]cachedOpenCodeSession, len(metas))
		}
		seen := make(map[string]struct{}, len(metas))
		list := make([]model.Session, 0, len(metas))

		for _, m := range metas {
			seen[m.id] = struct{}{}
			entry, ok := p.byID[m.id]
			if !ok || entry.key != m.key {
				s, rerr := readSessionFromDB(db, dbPath, m.id, m.key.directory, m.key.title, m.key.createdMs, m.key.updatedMs)
				if rerr != nil {
					continue
				}
				entry = cachedOpenCodeSession{
					key:      m.key,
					sess:     *s,
					hasTurns: len(s.Turns) > 0,
				}
				p.byID[m.id] = entry
			}
			if entry.hasTurns {
				list = append(list, entry.sess)
			}
		}

		for id := range p.byID {
			if _, ok := seen[id]; !ok {
				delete(p.byID, id)
			}
		}

		sort.Slice(list, func(i, j int) bool {
			return list[i].UpdatedAt.After(list[j].UpdatedAt)
		})
		p.cachedList = list
		p.dbSig = curSig
		p.hasSnapshot = true
	}

	cleanFilter := ""
	if workspaceFilter != "" {
		cleanFilter = filepath.Clean(workspaceFilter)
	}
	srcName := p.Name()
	out := make([]model.Session, 0, len(p.cachedList))
	for _, s := range p.cachedList {
		if cleanFilter != "" && filepath.Clean(s.Workspace) != cleanFilter {
			continue
		}
		s.Source = srcName
		out = append(out, s)
	}
	return out, nil
}

func (p *Provider) ReadSession(id string) (*model.Session, error) {
	s, err := ReadSession(p.DataDir, id)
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
		return nil, fmt.Errorf("ambiguous opencode session prefix %q (%d matches)", idOrPrefix, len(matches))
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
			proj = &model.ProjectInfo{
				Path:   ws,
				Counts: map[model.Source]int{},
			}
			byPath[ws] = proj
		}
		proj.Counts[p.Name()]++
		if s.UpdatedAt.After(proj.LastModified) {
			proj.LastModified = s.UpdatedAt
		}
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

func (p *Provider) CreateOrAppendSession(workspace, sessionID, title string, turns []model.Turn, _ string) (string, string, string, error) {
	id, dbPath, err := CreateOrAppendSession(p.DataDir, workspace, sessionID, title, turns)
	if err == nil {
		p.invalidateCache(id)
	}
	return id, "", dbPath, err
}

func (p *Provider) ReplaceSession(workspace, sessionID, title string, turns []model.Turn) (string, string, string, error) {
	id, dbPath, err := ReplaceSession(p.DataDir, workspace, sessionID, title, turns)
	if err == nil {
		p.invalidateCache(id)
	}
	return id, "", dbPath, err
}

func (p *Provider) IsSynthesizedSession(_, sessionID string) bool {
	return IsSynthesizedSession(p.DataDir, sessionID)
}

func (p *Provider) MoveSession(sessionID, targetWorkspace string) (string, string, error) {
	oldWS, dbPath, err := MoveSession(p.DataDir, sessionID, targetWorkspace)
	if err == nil {
		p.invalidateCache(sessionID)
	}
	return oldWS, dbPath, err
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
