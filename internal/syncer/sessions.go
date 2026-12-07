package syncer

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/hooks"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
)

type Options struct {
	Direction     string // optional CLI override rule, e.g. "* -> agy", "both", "claude <-> agy"
	AssetMode     model.AssetMode
	SessionEngine model.SessionEngine
	ProjectFilter string // optional single project override
	DryRun        bool
	Log           func(format string, args ...any)
}

func (o *Options) logf(format string, args ...any) {
	if o != nil && o.Log != nil {
		o.Log(format, args...)
	}
}

func rulesForWorkspace(cfg config.Config, opts Options, workspace string) ([]string, bool) {
	if workspace == "" {
		return nil, false
	}
	if opts.ProjectFilter != "" {
		if filepath.Clean(workspace) != filepath.Clean(opts.ProjectFilter) {
			return nil, false
		}
		if opts.Direction != "" {
			return []string{opts.Direction}, true
		}
		rules, enabled := cfg.RulesForProject(workspace)
		if !enabled {
			return cfg.DefaultRules, true
		}
		return rules, true
	}
	rules, enabled := cfg.RulesForProject(workspace)
	if !enabled {
		return nil, false
	}
	if opts.Direction != "" {
		return []string{opts.Direction}, true
	}
	return rules, true
}

func globalRules(cfg config.Config, opts Options) []string {
	if opts.Direction != "" {
		return []string{opts.Direction}
	}
	return cfg.EffectiveGlobalRules()
}

func engineForWorkspace(cfg config.Config, opts Options, workspace string) model.SessionEngine {
	if opts.SessionEngine != "" {
		return opts.SessionEngine
	}
	return cfg.SessionEngineForProject(workspace)
}

func assetModeForWorkspace(cfg config.Config, opts Options, workspace string) model.AssetMode {
	if opts.AssetMode != "" {
		return opts.AssetMode
	}
	if workspace != "" {
		return cfg.AssetModeForProject(workspace)
	}
	return cfg.AssetMode
}

// SyncSessions runs session synchronization across all registered providers,
// evaluating per-project multi-agent rules for each session's workspace.
func SyncSessions(cfg config.Config, reg *provider.Registry, st *state.Store, opts Options) (model.SyncStats, error) {
	var stats model.SyncStats

	// Validate explicit CLI rule override upfront so invalid syntax errors immediately.
	if opts.Direction != "" {
		if _, err := reg.ResolveRules([]string{opts.Direction}); err != nil {
			return stats, err
		}
	}

	for _, src := range reg.All() {
		sessions, err := src.ListSessions("")
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("list %s sessions: %v", src.Name(), err))
			continue
		}

		for _, s := range sessions {
			rules, enabled := rulesForWorkspace(cfg, opts, s.Workspace)
			if !enabled {
				stats.SessionsSkipped++
				continue
			}
			if pr := cfg.ProjectRuleFor(s.Workspace); pr != nil && pr.SyncSessions != nil && !*pr.SyncSessions {
				stats.SessionsSkipped++
				continue
			}

			pairs, err := reg.ResolveRules(rules)
			if err != nil {
				stats.Errors = append(stats.Errors, fmt.Sprintf("resolve rules for %s: %v", s.Workspace, err))
				continue
			}
			engine := engineForWorkspace(cfg, opts, s.Workspace)

			for _, pair := range pairs {
				if pair[0].Name() != src.Name() {
					continue
				}
				syncOneSession(cfg, st, src, pair[1], s, engine, opts, &stats)
			}
		}
	}
	return stats, nil
}

func syncOneSession(cfg config.Config, st *state.Store, src, dst provider.Provider, s model.Session, engine model.SessionEngine, opts Options, stats *model.SyncStats) {
	link, err := st.GetPairLink(src.Name(), s.ID, dst.Name())
	if err != nil {
		stats.Errors = append(stats.Errors, fmt.Sprintf("lookup %s %s: %v", src.Name(), s.ID, err))
		return
	}

	useHooks := engine == model.EngineHooks && dst.Name() == model.SourceAgy
	if link == nil {
		if useHooks {
			opts.logf("[%s->%s hooks] stage handoff %s (%s)", src.Name(), dst.Name(), shortID(s.ID), s.Title)
			if !opts.DryRun {
				if _, err := hooks.WriteWorkspaceHandoff(cfg.StateDir, s.Workspace, s); err != nil {
					stats.Errors = append(stats.Errors, fmt.Sprintf("handoff %s: %v", s.ID, err))
					return
				}
				_ = st.UpsertLink(state.SessionLink{
					LeftProvider:     src.Name(),
					LeftID:           s.ID,
					RightProvider:    dst.Name(),
					RightID:          "hook-" + uuid.NewString(),
					Workspace:        s.Workspace,
					Title:            s.Title,
					LeftTurnsSynced:  len(s.Turns),
					RightTurnsSynced: len(s.Turns),
					LeftCursor:       s.LastUUID,
					Engine:           string(model.EngineHooks),
					UpdatedAt:        time.Now().Unix(),
				})
			}
			stats.RecordCreated(dst.Name())
			return
		}

		opts.logf("[%s->%s native] create %s (%d turns) in %s", src.Name(), dst.Name(), s.Title, len(s.Turns), s.Workspace)
		if !opts.DryRun {
			dstID, dstCursor, _, err := dst.CreateOrAppendSession(s.Workspace, "", s.Title, s.Turns, "")
			if err != nil {
				stats.Errors = append(stats.Errors, fmt.Sprintf("create %s from %s %s: %v", dst.Name(), src.Name(), s.ID, err))
				return
			}
			dstTurns := len(s.Turns)
			if created, rerr := dst.ReadSession(dstID); rerr == nil && created != nil {
				dstTurns = len(created.Turns)
			}
			_ = st.UpsertLink(state.SessionLink{
				LeftProvider:     src.Name(),
				LeftID:           s.ID,
				RightProvider:    dst.Name(),
				RightID:          dstID,
				Workspace:        s.Workspace,
				Title:            s.Title,
				LeftTurnsSynced:  len(s.Turns),
				RightTurnsSynced: dstTurns,
				LeftCursor:       s.LastUUID,
				RightCursor:      dstCursor,
				Engine:           string(model.EngineNative),
				UpdatedAt:        time.Now().Unix(),
			})
		}
		stats.RecordCreated(dst.Name())
		return
	}

	syncedSrcTurns := link.TurnsSyncedFor(src.Name())
	if len(s.Turns) <= syncedSrcTurns {
		return
	}
	delta := s.Turns[syncedSrcTurns:]
	dstID := link.IDFor(dst.Name())

	if useHooks || (link.Engine == string(model.EngineHooks) && dst.Name() == model.SourceAgy) {
		opts.logf("[%s->%s hooks] update handoff %s (+%d turns)", src.Name(), dst.Name(), shortID(s.ID), len(delta))
		if !opts.DryRun {
			_, _ = hooks.WriteWorkspaceHandoff(cfg.StateDir, s.Workspace, s)
			link.SetTurnsSyncedFor(src.Name(), len(s.Turns))
			link.SetCursorFor(src.Name(), s.LastUUID)
			_ = st.UpsertLink(*link)
		}
		stats.RecordUpdated(dst.Name())
		return
	}

	opts.logf("[%s->%s native] append +%d turns to %s %s (%s)", src.Name(), dst.Name(), len(delta), dst.Name(), shortID(dstID), s.Title)
	if !opts.DryRun {
		if cfg.BackupBeforeWrite {
			_, _ = st.BackupFile(dst.SessionPath(s.Workspace, dstID))
		}
		_, newCursor, _, err := dst.CreateOrAppendSession(s.Workspace, dstID, s.Title, delta, link.CursorFor(dst.Name()))
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("append %s %s: %v", dst.Name(), dstID, err))
			return
		}
		dstTurns := link.TurnsSyncedFor(dst.Name()) + len(delta)
		if updated, rerr := dst.ReadSession(dstID); rerr == nil && updated != nil {
			dstTurns = len(updated.Turns)
		}
		link.SetTurnsSyncedFor(src.Name(), len(s.Turns))
		link.SetTurnsSyncedFor(dst.Name(), dstTurns)
		link.SetCursorFor(src.Name(), s.LastUUID)
		if newCursor != "" {
			link.SetCursorFor(dst.Name(), newCursor)
		}
		_ = st.UpsertLink(*link)
	}
	stats.RecordUpdated(dst.Name())
}

// SyncSingleSession propagates a single session from srcName according to its workspace's
// effective multi-agent rules (used by lifecycle Stop hooks).
func SyncSingleSession(cfg config.Config, reg *provider.Registry, st *state.Store, srcName model.Source, sessionID string) error {
	if !cfg.SyncSessions || sessionID == "" {
		return nil
	}
	src, err := reg.MustGet(srcName)
	if err != nil {
		return err
	}
	s, err := src.ReadSession(sessionID)
	if err != nil || s == nil || len(s.Turns) == 0 {
		return err
	}
	rules, enabled := cfg.RulesForProject(s.Workspace)
	if !enabled {
		return nil
	}
	if pr := cfg.ProjectRuleFor(s.Workspace); pr != nil && pr.SyncSessions != nil && !*pr.SyncSessions {
		return nil
	}
	pairs, err := reg.ResolveRules(rules)
	if err != nil {
		return err
	}
	engine := cfg.SessionEngineForProject(s.Workspace)
	var stats model.SyncStats
	for _, pair := range pairs {
		if pair[0].Name() != srcName {
			continue
		}
		syncOneSession(cfg, st, src, pair[1], *s, engine, Options{}, &stats)
	}
	return nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
