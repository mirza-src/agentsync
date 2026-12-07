package mover

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
)

type Request struct {
	SessionID string
	TargetDir string
	Source    string // "auto", "both"/"all", or a specific provider name (e.g. "claude", "agy")
	DryRun    bool
}

type MovedItem struct {
	Provider     model.Source
	SessionID    string
	OldWorkspace string
	NewPath      string
}

type Result struct {
	TargetDir string
	Moved     []MovedItem
}

// Move relocates a session (and any linked counterparts across registered providers when
// Source is "auto"/"both"/"all") to TargetDir.
func Move(cfg config.Config, reg *provider.Registry, st *state.Store, req Request) (*Result, error) {
	if strings.TrimSpace(req.SessionID) == "" {
		return nil, fmt.Errorf("session ID is required")
	}
	if strings.TrimSpace(req.TargetDir) == "" {
		return nil, fmt.Errorf("target directory is required")
	}

	absTarget, err := filepath.Abs(req.TargetDir)
	if err != nil {
		return nil, err
	}
	absTarget = filepath.Clean(absTarget)

	srcMode := strings.ToLower(strings.TrimSpace(req.Source))
	if srcMode == "" {
		srcMode = "auto"
	}

	// Map of provider -> resolved full session ID to move.
	targets := make(map[model.Source]string)

	switch srcMode {
	case "auto", "both", "all":
		for _, p := range reg.All() {
			if s, err := p.FindSession(req.SessionID); err == nil && s != nil {
				targets[p.Name()] = s.ID
			}
		}
		// Expand transitively through linked counterparts in state.db.
		if st != nil {
			expanded := true
			for expanded {
				expanded = false
				for prov, sid := range targets {
					links, err := st.FindLinksForSession(prov, sid)
					if err != nil {
						continue
					}
					for _, l := range links {
						otherProv, otherID := l.Other(prov)
						if otherProv == "" || otherID == "" {
							continue
						}
						if _, already := targets[otherProv]; already {
							continue
						}
						if p, ok := reg.Get(otherProv); ok {
							if s, err := p.FindSession(otherID); err == nil && s != nil {
								targets[otherProv] = s.ID
								expanded = true
							}
						}
					}
				}
			}
		}
		if len(targets) == 0 {
			return nil, fmt.Errorf("session %q not found in any registered provider (%s)", req.SessionID, strings.Join(reg.NameStrings(), ", "))
		}
	default:
		p, err := reg.MustGet(model.Source(srcMode))
		if err != nil {
			return nil, err
		}
		s, err := p.FindSession(req.SessionID)
		if err != nil {
			return nil, fmt.Errorf("find %s session %q: %w", p.Name(), req.SessionID, err)
		}
		targets[p.Name()] = s.ID
	}

	res := &Result{TargetDir: absTarget}

	for _, p := range reg.All() {
		sid, ok := targets[p.Name()]
		if !ok {
			continue
		}
		if req.DryRun {
			s, _ := p.ReadSession(sid)
			oldWS := ""
			if s != nil {
				oldWS = s.Workspace
			}
			res.Moved = append(res.Moved, MovedItem{
				Provider:     p.Name(),
				SessionID:    sid,
				OldWorkspace: oldWS,
				NewPath:      p.SessionPath(absTarget, sid),
			})
			continue
		}

		if cfg.BackupBeforeWrite && st != nil {
			if s, err := p.ReadSession(sid); err == nil && s != nil && s.FilePath != "" {
				_, _ = st.BackupFile(s.FilePath)
			}
		}
		oldWS, newPath, err := p.MoveSession(sid, absTarget)
		if err != nil {
			return res, fmt.Errorf("move %s session %s: %w", p.Name(), sid, err)
		}
		if st != nil {
			_ = st.UpdateLinkWorkspace(p.Name(), sid, absTarget)
		}
		res.Moved = append(res.Moved, MovedItem{
			Provider:     p.Name(),
			SessionID:    sid,
			OldWorkspace: oldWS,
			NewPath:      newPath,
		})
	}

	return res, nil
}
