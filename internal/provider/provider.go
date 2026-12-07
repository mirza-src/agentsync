package provider

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mirza-src/agentsync/internal/model"
)

// Provider abstracts an AI coding agent harness so additional agents
// (e.g. OpenCode, Codex, Cursor) can be integrated without changing
// the sync engine, mover, daemon, or TUI.
type Provider interface {
	Name() model.Source
	DisplayName() string
	RootDir() string

	// Session operations.
	ListSessions(workspaceFilter string) ([]model.Session, error)
	ReadSession(id string) (*model.Session, error)
	FindSession(idOrPrefix string) (*model.Session, error)
	DiscoverProjects() ([]model.ProjectInfo, error)
	CreateOrAppendSession(workspace, sessionID, title string, turns []model.Turn, cursor string) (newID string, newCursor string, filePath string, err error)
	ReplaceSession(workspace, sessionID, title string, turns []model.Turn) (newID string, newCursor string, filePath string, err error)
	IsSynthesizedSession(workspace, sessionID string) bool
	MoveSession(sessionID, targetWorkspace string) (oldWorkspace string, newPath string, err error)
	SessionPath(workspace, sessionID string) string

	// Asset paths for skills, memories, and project/global rule files.
	GlobalSkillsDir() string
	ProjectSkillsDir(workspace string) string
	ProjectMemoryDir(workspace string) string
	ProjectRuleFile(workspace string) string
	GlobalRuleFile() string

	// WatchDirs returns directories the daemon should monitor for changes.
	WatchDirs() []string
}

// Registry holds all configured agent providers.
type Registry struct {
	order     []model.Source
	providers map[model.Source]Provider
}

func NewRegistry(ps ...Provider) *Registry {
	r := &Registry{providers: make(map[model.Source]Provider)}
	for _, p := range ps {
		r.Register(p)
	}
	return r
}

func (r *Registry) Register(p Provider) {
	if p == nil {
		return
	}
	name := p.Name()
	if _, exists := r.providers[name]; !exists {
		r.order = append(r.order, name)
	}
	r.providers[name] = p
}

func (r *Registry) Get(name model.Source) (Provider, bool) {
	p, ok := r.providers[name]
	return p, ok
}

func (r *Registry) MustGet(name model.Source) (Provider, error) {
	p, ok := r.providers[name]
	if !ok {
		return nil, fmt.Errorf("unknown agent provider %q (registered: %s)", name, strings.Join(r.NameStrings(), ", "))
	}
	return p, nil
}

func (r *Registry) All() []Provider {
	out := make([]Provider, 0, len(r.order))
	for _, n := range r.order {
		out = append(out, r.providers[n])
	}
	return out
}

func (r *Registry) NameStrings() []string {
	out := make([]string, 0, len(r.order))
	for _, n := range r.order {
		out = append(out, string(n))
	}
	return out
}

// DiscoverAllProjects merges project discovery across every registered provider.
func (r *Registry) DiscoverAllProjects() ([]model.ProjectInfo, error) {
	byPath := make(map[string]*model.ProjectInfo)
	for _, p := range r.All() {
		projs, err := p.DiscoverProjects()
		if err != nil {
			continue
		}
		for _, pr := range projs {
			cur, ok := byPath[pr.Path]
			if !ok {
				cp := pr
				cp.Counts = make(map[model.Source]int)
				for k, v := range pr.Counts {
					cp.Counts[k] = v
				}
				byPath[pr.Path] = &cp
				continue
			}
			cur.ClaudeCount += pr.ClaudeCount
			cur.AgyCount += pr.AgyCount
			if cur.Counts == nil {
				cur.Counts = make(map[model.Source]int)
			}
			for k, v := range pr.Counts {
				cur.Counts[k] += v
			}
			cur.HasMemory = cur.HasMemory || pr.HasMemory
			cur.HasSkills = cur.HasSkills || pr.HasSkills
			if pr.LastModified.After(cur.LastModified) {
				cur.LastModified = pr.LastModified
			}
		}
	}
	out := make([]model.ProjectInfo, 0, len(byPath))
	for _, p := range byPath {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

// ResolveSyncPairs resolves a rule string into ordered (source, destination) provider pairs.
func (r *Registry) ResolveSyncPairs(rule string) ([][2]Provider, error) {
	if strings.TrimSpace(rule) == "" {
		return r.ResolveRules([]string{"* <-> *"})
	}
	return r.ResolveRules([]string{rule})
}
