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
	Direction     string // "both" or "<src>-to-<dst>"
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

func effectiveDirection(cfg config.Config, opts Options) string {
	if opts.Direction != "" {
		return opts.Direction
	}
	return string(cfg.Direction)
}

func effectiveEngine(cfg config.Config, opts Options) model.SessionEngine {
	if opts.SessionEngine != "" {
		return opts.SessionEngine
	}
	return cfg.SessionEngine
}

func effectiveAssetMode(cfg config.Config, opts Options) model.AssetMode {
	if opts.AssetMode != "" {
		return opts.AssetMode
	}
	return cfg.AssetMode
}

func matchesScope(cfg config.Config, opts Options, workspace string) bool {
	if workspace == "" {
		return false
	}
	if opts.ProjectFilter != "" {
		return filepath.Clean(workspace) == filepath.Clean(opts.ProjectFilter)
	}
	return cfg.MatchesProject(workspace)
}

// SyncSessions runs session synchronization across all configured provider pairs
// according to Direction ("both" or "<src>-to-<dst>") and SessionEngine ("native" or "hooks").
func SyncSessions(cfg config.Config, reg *provider.Registry, st *state.Store, opts Options) (model.SyncStats, error) {
	var stats model.SyncStats
	pairs, err := reg.ResolveSyncPairs(effectiveDirection(cfg, opts))
	if err != nil {
		return stats, err
	}
	engine := effectiveEngine(cfg, opts)

	for _, pair := range pairs {
		src, dst := pair[0], pair[1]
		if err := syncPairDirection(cfg, st, src, dst, engine, opts, &stats); err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("%s->%s: %v", src.Name(), dst.Name(), err))
		}
	}
	return stats, nil
}

func syncPairDirection(cfg config.Config, st *state.Store, src, dst provider.Provider, engine model.SessionEngine, opts Options, stats *model.SyncStats) error {
	sessions, err := src.ListSessions("")
	if err != nil {
		return fmt.Errorf("list %s sessions: %w", src.Name(), err)
	}

	for _, s := range sessions {
		if !matchesScope(cfg, opts, s.Workspace) {
			stats.SessionsSkipped++
			continue
		}

		link, err := st.GetPairLink(src.Name(), s.ID, dst.Name())
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("lookup %s %s: %v", src.Name(), s.ID, err))
			continue
		}

		useHooks := engine == model.EngineHooks && dst.Name() == model.SourceAgy
		if link == nil {
			if useHooks {
				opts.logf("[%s->%s hooks] stage handoff %s (%s)", src.Name(), dst.Name(), shortID(s.ID), s.Title)
				if !opts.DryRun {
					if _, err := hooks.WriteWorkspaceHandoff(cfg.StateDir, s.Workspace, s); err != nil {
						stats.Errors = append(stats.Errors, fmt.Sprintf("handoff %s: %v", s.ID, err))
						continue
					}
					l := state.SessionLink{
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
					}
					_ = st.UpsertLink(l)
				}
				stats.RecordCreated(dst.Name())
				continue
			}

			opts.logf("[%s->%s native] create %s (%d turns) in %s", src.Name(), dst.Name(), s.Title, len(s.Turns), s.Workspace)
			if !opts.DryRun {
				dstID, dstCursor, _, err := dst.CreateOrAppendSession(s.Workspace, "", s.Title, s.Turns, "")
				if err != nil {
					stats.Errors = append(stats.Errors, fmt.Sprintf("create %s from %s %s: %v", dst.Name(), src.Name(), s.ID, err))
					continue
				}
				dstTurns := len(s.Turns)
				if created, rerr := dst.ReadSession(dstID); rerr == nil && created != nil {
					dstTurns = len(created.Turns)
				}
				l := state.SessionLink{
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
				}
				_ = st.UpsertLink(l)
			}
			stats.RecordCreated(dst.Name())
			continue
		}

		// Existing link: check if source gained new turns.
		syncedSrcTurns := link.TurnsSyncedFor(src.Name())
		if len(s.Turns) <= syncedSrcTurns {
			continue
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
			continue
		}

		opts.logf("[%s->%s native] append +%d turns to %s %s (%s)", src.Name(), dst.Name(), len(delta), dst.Name(), shortID(dstID), s.Title)
		if !opts.DryRun {
			if cfg.BackupBeforeWrite {
				_, _ = st.BackupFile(dst.SessionPath(s.Workspace, dstID))
			}
			_, newCursor, _, err := dst.CreateOrAppendSession(s.Workspace, dstID, s.Title, delta, link.CursorFor(dst.Name()))
			if err != nil {
				stats.Errors = append(stats.Errors, fmt.Sprintf("append %s %s: %v", dst.Name(), dstID, err))
				continue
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
	return nil
}

// SyncSingleSession propagates a single session from srcProvider to all eligible destination
// providers in reg (used by lifecycle Stop hooks for instant turn-by-turn sync).
func SyncSingleSession(cfg config.Config, reg *provider.Registry, st *state.Store, srcName model.Source, sessionID string) error {
	if !cfg.SyncSessions || sessionID == "" {
		return nil
	}
	pairs, err := reg.ResolveSyncPairs(string(cfg.Direction))
	if err != nil {
		return err
	}
	src, err := reg.MustGet(srcName)
	if err != nil {
		return err
	}
	s, err := src.ReadSession(sessionID)
	if err != nil || s == nil || len(s.Turns) == 0 {
		return err
	}
	if !cfg.MatchesProject(s.Workspace) {
		return nil
	}

	for _, pair := range pairs {
		if pair[0].Name() != srcName {
			continue
		}
		dst := pair[1]
		link, err := st.GetPairLink(src.Name(), s.ID, dst.Name())
		if err != nil {
			return err
		}
		if link == nil {
			dstID, dstCursor, _, err := dst.CreateOrAppendSession(s.Workspace, "", s.Title, s.Turns, "")
			if err != nil {
				return err
			}
			dstTurns := len(s.Turns)
			if created, rerr := dst.ReadSession(dstID); rerr == nil && created != nil {
				dstTurns = len(created.Turns)
			}
			if err := st.UpsertLink(state.SessionLink{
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
				Engine:           string(cfg.SessionEngine),
				UpdatedAt:        time.Now().Unix(),
			}); err != nil {
				return err
			}
			continue
		}
		synced := link.TurnsSyncedFor(src.Name())
		if len(s.Turns) <= synced {
			continue
		}
		delta := s.Turns[synced:]
		dstID := link.IDFor(dst.Name())
		if cfg.BackupBeforeWrite {
			_, _ = st.BackupFile(dst.SessionPath(s.Workspace, dstID))
		}
		_, newCursor, _, err := dst.CreateOrAppendSession(s.Workspace, dstID, s.Title, delta, link.CursorFor(dst.Name()))
		if err != nil {
			return err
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
		if err := st.UpsertLink(*link); err != nil {
			return err
		}
	}
	return nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
