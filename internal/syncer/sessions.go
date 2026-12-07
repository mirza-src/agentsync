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
	Rules         []string // optional CLI override rules (repeatable --rule or --from/--to)
	AssetMode     model.AssetMode
	SessionEngine model.SessionEngine
	ToolMode      model.ToolMode
	ProjectFilter string // optional single project override
	Force         bool   // recompute and replace synthesized target sessions even if already synced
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
		if len(opts.Rules) > 0 {
			return opts.Rules, true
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
	if len(opts.Rules) > 0 {
		return opts.Rules, true
	}
	return rules, true
}

func globalRules(cfg config.Config, opts Options) []string {
	if len(opts.Rules) > 0 {
		return opts.Rules
	}
	return cfg.EffectiveGlobalRules()
}

func toolModeForWorkspace(cfg config.Config, opts Options, workspace string) model.ToolMode {
	if opts.ToolMode != "" {
		return opts.ToolMode
	}
	return cfg.ToolModeForProject(workspace)
}

func prepareTurnsForSync(turns []model.Turn, mode model.ToolMode) []model.Turn {
	out := make([]model.Turn, 0, len(turns))
	for _, t := range turns {
		if mode == model.ToolModeNone {
			t.ToolCalls = nil
			t.ToolSummaries = nil
			if t.RenderedText() == "" {
				continue
			}
			out = append(out, t)
			continue
		}
		if t.RenderedText() == "" && len(t.ToolCalls) == 0 {
			continue
		}
		out = append(out, t)
	}
	return out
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
	if len(opts.Rules) > 0 {
		if _, err := reg.ResolveRules(opts.Rules); err != nil {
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
		// Before creating a new session on dst, check if any peer already linked to (src, s.ID)
		// is already linked to dst (transitive N-agent mesh closure).
		if peerDstID, peerDstTurns, peerDstCursor, ok := findTransitiveTarget(st, src.Name(), s.ID, dst.Name()); ok {
			link = &state.SessionLink{
				LeftProvider:     src.Name(),
				LeftID:           s.ID,
				RightProvider:    dst.Name(),
				RightID:          peerDstID,
				Workspace:        s.Workspace,
				Title:            s.Title,
				LeftTurnsSynced:  len(s.Turns),
				RightTurnsSynced: peerDstTurns,
				LeftCursor:       s.LastUUID,
				RightCursor:      peerDstCursor,
				Engine:           string(engine),
				UpdatedAt:        time.Now().Unix(),
			}
			if !opts.DryRun {
				_ = st.UpsertLink(*link)
			}
		}
	}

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

		toolMode := toolModeForWorkspace(cfg, opts, s.Workspace)
		prepared := prepareTurnsForSync(s.Turns, toolMode)
		if len(prepared) == 0 {
			return
		}

		opts.logf("[%s->%s native] create %s (%d turns) in %s", src.Name(), dst.Name(), s.Title, len(prepared), s.Workspace)
		if !opts.DryRun {
			dstID, dstCursor, _, err := dst.CreateOrAppendSession(s.Workspace, "", s.Title, prepared, "")
			if err != nil {
				stats.Errors = append(stats.Errors, fmt.Sprintf("create %s from %s %s: %v", dst.Name(), src.Name(), s.ID, err))
				return
			}
			dstTurns := len(prepared)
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
			closeTransitiveLinks(st, src.Name(), s.ID, dst.Name(), dstID, dstTurns, dstCursor, s.Workspace, s.Title)
		}
		stats.RecordCreated(dst.Name())
		return
	}

	dstID := link.IDFor(dst.Name())
	if opts.Force && !useHooks && link.Engine != string(model.EngineHooks) {
		if !src.IsSynthesizedSession(s.Workspace, s.ID) && dst.IsSynthesizedSession(s.Workspace, dstID) {
			toolMode := toolModeForWorkspace(cfg, opts, s.Workspace)
			prepared := prepareTurnsForSync(s.Turns, toolMode)
			if len(prepared) == 0 {
				return
			}
			opts.logf("[%s->%s native] reapply %s (%d turns) to %s %s", src.Name(), dst.Name(), s.Title, len(prepared), dst.Name(), shortID(dstID))
			if !opts.DryRun {
				if cfg.BackupBeforeWrite {
					_, _ = st.BackupFile(dst.SessionPath(s.Workspace, dstID))
				}
				newID, newCursor, _, err := dst.ReplaceSession(s.Workspace, dstID, s.Title, prepared)
				if err != nil {
					stats.Errors = append(stats.Errors, fmt.Sprintf("reapply %s %s: %v", dst.Name(), dstID, err))
					return
				}
				if newID == "" {
					newID = dstID
				}
				dstTurns := len(prepared)
				if updated, rerr := dst.ReadSession(newID); rerr == nil && updated != nil {
					dstTurns = len(updated.Turns)
				}
				link.SetTurnsSyncedFor(src.Name(), len(s.Turns))
				link.SetTurnsSyncedFor(dst.Name(), dstTurns)
				link.SetCursorFor(src.Name(), s.LastUUID)
				if newCursor != "" {
					link.SetCursorFor(dst.Name(), newCursor)
				}
				_ = st.UpsertLink(*link)
				syncPeerCursors(st, src.Name(), s.ID, len(s.Turns), dst.Name(), newID, dstTurns, newCursor)
			}
			stats.RecordUpdated(dst.Name())
			return
		}
	}

	syncedSrcTurns := link.TurnsSyncedFor(src.Name())
	if len(s.Turns) <= syncedSrcTurns {
		return
	}
	delta := s.Turns[syncedSrcTurns:]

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

	toolMode := toolModeForWorkspace(cfg, opts, s.Workspace)
	prepared := prepareTurnsForSync(delta, toolMode)
	if len(prepared) == 0 {
		if !opts.DryRun {
			link.SetTurnsSyncedFor(src.Name(), len(s.Turns))
			link.SetCursorFor(src.Name(), s.LastUUID)
			_ = st.UpsertLink(*link)
		}
		return
	}

	opts.logf("[%s->%s native] append +%d turns to %s %s (%s)", src.Name(), dst.Name(), len(prepared), dst.Name(), shortID(dstID), s.Title)
	if !opts.DryRun {
		if cfg.BackupBeforeWrite {
			_, _ = st.BackupFile(dst.SessionPath(s.Workspace, dstID))
		}
		_, newCursor, _, err := dst.CreateOrAppendSession(s.Workspace, dstID, s.Title, prepared, link.CursorFor(dst.Name()))
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("append %s %s: %v", dst.Name(), dstID, err))
			return
		}
		dstTurns := link.TurnsSyncedFor(dst.Name()) + len(prepared)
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
		syncPeerCursors(st, src.Name(), s.ID, len(s.Turns), dst.Name(), dstID, dstTurns, newCursor)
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

// findTransitiveTarget checks whether any peer linked to (srcProv, srcID) already has a link to dstProv.
func findTransitiveTarget(st *state.Store, srcProv model.Source, srcID string, dstProv model.Source) (string, int, string, bool) {
	if st == nil {
		return "", 0, "", false
	}
	peers, err := st.FindLinksForSession(srcProv, srcID)
	if err != nil {
		return "", 0, "", false
	}
	for _, pl := range peers {
		otherProv, otherID := pl.Other(srcProv)
		if otherProv == "" || otherProv == dstProv {
			continue
		}
		if dl, err := st.GetPairLink(otherProv, otherID, dstProv); err == nil && dl != nil {
			return dl.IDFor(dstProv), dl.TurnsSyncedFor(dstProv), dl.CursorFor(dstProv), true
		}
	}
	return "", 0, "", false
}

// closeTransitiveLinks links (dstProv, dstID) with every other peer already linked to (srcProv, srcID)
// so 3+ agent full-mesh sync never creates duplicate sessions.
func closeTransitiveLinks(st *state.Store, srcProv model.Source, srcID string, dstProv model.Source, dstID string, dstTurns int, dstCursor, workspace, title string) {
	if st == nil {
		return
	}
	peers, err := st.FindLinksForSession(srcProv, srcID)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for _, pl := range peers {
		otherProv, otherID := pl.Other(srcProv)
		if otherProv == "" || otherProv == dstProv {
			continue
		}
		if existing, _ := st.GetPairLink(otherProv, otherID, dstProv); existing != nil {
			continue
		}
		_ = st.UpsertLink(state.SessionLink{
			LeftProvider:     otherProv,
			LeftID:           otherID,
			RightProvider:    dstProv,
			RightID:          dstID,
			Workspace:        workspace,
			Title:            title,
			LeftTurnsSynced:  pl.TurnsSyncedFor(otherProv),
			RightTurnsSynced: dstTurns,
			LeftCursor:       pl.CursorFor(otherProv),
			RightCursor:      dstCursor,
			Engine:           string(model.EngineNative),
			UpdatedAt:        now,
		})
	}
}

// syncPeerCursors prevents 3+ agent mesh echo: once src has propagated up to srcTurns
// to both dst and another peer, advance the (dst, peer) link cursors so peer won't
// re-append the same turns back to dst.
func syncPeerCursors(st *state.Store, srcProv model.Source, srcID string, srcTurns int, dstProv model.Source, dstID string, dstTurns int, dstCursor string) {
	if st == nil {
		return
	}
	srcLinks, err := st.FindLinksForSession(srcProv, srcID)
	if err != nil {
		return
	}
	for _, sl := range srcLinks {
		peerProv, _ := sl.Other(srcProv)
		if peerProv == "" || peerProv == dstProv {
			continue
		}
		if sl.TurnsSyncedFor(srcProv) < srcTurns {
			continue
		}
		peerTurns := sl.TurnsSyncedFor(peerProv)
		peerCursor := sl.CursorFor(peerProv)
		dl, err := st.GetPairLink(dstProv, dstID, peerProv)
		if err != nil || dl == nil {
			continue
		}
		changed := false
		if dl.TurnsSyncedFor(dstProv) < dstTurns {
			dl.SetTurnsSyncedFor(dstProv, dstTurns)
			if dstCursor != "" {
				dl.SetCursorFor(dstProv, dstCursor)
			}
			changed = true
		}
		if dl.TurnsSyncedFor(peerProv) < peerTurns {
			dl.SetTurnsSyncedFor(peerProv, peerTurns)
			if peerCursor != "" {
				dl.SetCursorFor(peerProv, peerCursor)
			}
			changed = true
		}
		if changed {
			dl.UpdatedAt = time.Now().Unix()
			_ = st.UpsertLink(*dl)
		}
	}
}
