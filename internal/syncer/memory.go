package syncer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
)

// SyncMemories synchronizes project auto-memory directories (e.g. MEMORY.md + topic files)
// and instruction/rule files (CLAUDE.md <-> AGENTS.md and global rules) across configured
// provider pairs using per-project rules in either copy (default) or symlink mode.
func SyncMemories(cfg config.Config, reg *provider.Registry, st *state.Store, opts Options) (int, []string) {
	var synced int
	var errs []string

	// 1. Global rule files using effective global rules.
	gPairs, err := reg.ResolveRules(globalRules(cfg, opts))
	if err != nil {
		return 0, []string{err.Error()}
	}
	gMode := assetModeForWorkspace(cfg, opts, "")
	forUnorderedPairs(gPairs, func(p1, p2 provider.Provider, a2b, b2a bool) {
		n, e := syncRulePair(cfg, st, "global-rule", p1.Name(), p2.Name(), p1.GlobalRuleFile(), p2.GlobalRuleFile(), a2b, b2a, gMode, opts)
		synced += n
		errs = append(errs, e...)
	})

	// 2. Per-project auto-memories & project rule files using each workspace's resolved rules.
	projects, _ := reg.DiscoverAllProjects()
	wsSet := make(map[string]struct{})
	for _, p := range projects {
		wsSet[filepath.Clean(p.Path)] = struct{}{}
	}
	for _, p := range cfg.Projects {
		wsSet[filepath.Clean(p.Path)] = struct{}{}
	}
	if opts.ProjectFilter != "" {
		wsSet[filepath.Clean(opts.ProjectFilter)] = struct{}{}
	}

	for ws := range wsSet {
		rules, enabled := rulesForWorkspace(cfg, opts, ws)
		if !enabled {
			continue
		}
		if pr := cfg.ProjectRuleFor(ws); pr != nil && pr.SyncMemories != nil && !*pr.SyncMemories {
			continue
		}
		pairs, err := reg.ResolveRules(rules)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		mode := assetModeForWorkspace(cfg, opts, ws)
		forUnorderedPairs(pairs, func(p1, p2 provider.Provider, a2b, b2a bool) {
			mem1 := p1.ProjectMemoryDir(ws)
			mem2 := p2.ProjectMemoryDir(ws)
			if dirExists(mem1) || dirExists(mem2) {
				if mode == model.AssetModeSymlink {
					n, e := syncMemoryDirSymlink("memory:"+ws, p1.Name(), p2.Name(), mem1, mem2, a2b, b2a, opts)
					synced += n
					errs = append(errs, e...)
				} else {
					n, e := syncDirectoryTreeCopy(cfg, st, "memory", ws, p1.Name(), p2.Name(), mem1, mem2, a2b, b2a, opts, shouldSkipMemoryPath)
					synced += n
					errs = append(errs, e...)
				}
			}

			r1 := p1.ProjectRuleFile(ws)
			r2 := p2.ProjectRuleFile(ws)
			if fileExists(r1) || fileExists(r2) {
				n, e := syncRulePair(cfg, st, "project-rule:"+ws, p1.Name(), p2.Name(), r1, r2, a2b, b2a, mode, opts)
				synced += n
				errs = append(errs, e...)
			}
		})
	}

	// Write a small global helper rule for agy so it knows where synced project memories live.
	if synced > 0 && !opts.DryRun && cfg.AgyConfigDir != "" {
		_ = ensureAgyMemoryRule(cfg.AgyConfigDir)
	}

	return synced, errs
}

func forUnorderedPairs(pairs [][2]provider.Provider, fn func(p1, p2 provider.Provider, a2b, b2a bool)) {
	allowDir := make(map[string]bool, len(pairs))
	for _, pair := range pairs {
		allowDir[string(pair[0].Name())+"->"+string(pair[1].Name())] = true
	}
	visited := make(map[string]bool)
	for _, pair := range pairs {
		p1, p2 := pair[0], pair[1]
		if string(p1.Name()) > string(p2.Name()) {
			p1, p2 = p2, p1
		}
		key := string(p1.Name()) + "|" + string(p2.Name())
		if visited[key] {
			continue
		}
		visited[key] = true
		fn(p1, p2, allowDir[string(p1.Name())+"->"+string(p2.Name())], allowDir[string(p2.Name())+"->"+string(p1.Name())])
	}
}

func syncMemoryDirSymlink(scope string, p1, p2 model.Source, dir1, dir2 string, a2b, b2a bool, opts Options) (int, []string) {
	var synced int
	var errs []string

	linkFiles := func(srcName, dstName model.Source, srcDir, dstDir string) {
		entries, err := os.ReadDir(srcDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() || shouldSkipMemoryPath(e.Name()) {
				continue
			}
			src := filepath.Join(srcDir, e.Name())
			dst := filepath.Join(dstDir, e.Name())
			created, err := symlinkFileIfMissing(src, dst, opts.DryRun)
			if err != nil {
				errs = append(errs, err.Error())
				continue
			}
			if created {
				opts.logf("[memory symlink %s %s->%s] %s -> %s", scope, srcName, dstName, dst, src)
				synced++
			}
		}
	}

	if a2b {
		linkFiles(p1, p2, dir1, dir2)
	}
	if b2a {
		linkFiles(p2, p1, dir2, dir1)
	}
	return synced, errs
}

func syncRulePair(cfg config.Config, st *state.Store, scope string, p1, p2 model.Source, f1, f2 string, a2b, b2a bool, mode model.AssetMode, opts Options) (int, []string) {
	if f1 == "" || f2 == "" || f1 == f2 {
		return 0, nil
	}
	// Never overwrite a file that intentionally uses an @AGENTS.md include pointer.
	if isAtIncludePointer(f1) || isAtIncludePointer(f2) {
		return 0, nil
	}

	if mode == model.AssetModeSymlink {
		if a2b && fileExists(f1) && !fileExists(f2) {
			ok, err := symlinkFileIfMissing(f1, f2, opts.DryRun)
			if err != nil {
				return 0, []string{err.Error()}
			}
			if ok {
				opts.logf("[rule symlink %s %s->%s] %s -> %s", scope, p1, p2, f2, f1)
				return 1, nil
			}
		}
		if b2a && fileExists(f2) && !fileExists(f1) {
			ok, err := symlinkFileIfMissing(f2, f1, opts.DryRun)
			if err != nil {
				return 0, []string{err.Error()}
			}
			if ok {
				opts.logf("[rule symlink %s %s->%s] %s -> %s", scope, p2, p1, f1, f2)
				return 1, nil
			}
		}
		return 0, nil
	}

	m1, ok1 := readFileMeta(f1)
	m2, ok2 := readFileMeta(f2)
	if !ok1 && !ok2 {
		return 0, nil
	}
	changed, err := syncSingleFileCopy(cfg, st, "rule", scope, filepath.Base(f1)+"<->"+filepath.Base(f2), p1, p2, filepath.Dir(f1), filepath.Dir(f2), f1, f2, ok1, ok2, m1, m2, a2b, b2a, opts)
	if err != nil {
		return 0, []string{err.Error()}
	}
	if changed {
		return 1, nil
	}
	return 0, nil
}

func shouldSkipMemoryPath(rel string) bool {
	base := filepath.Base(rel)
	return strings.HasPrefix(base, ".") || strings.Contains(base, ".sync-conflict-")
}

func ensureAgyMemoryRule(agyConfigDir string) error {
	rulesDir := filepath.Join(agyConfigDir, "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		return err
	}
	rulePath := filepath.Join(rulesDir, "agentsync-memory.md")
	content := fmt.Sprintf(`# Shared Project Memories (agentsync)

Project memories synced by agentsync live under %s/<encoded-project-path>/MEMORY.md
(alongside topic markdown files in the same folder). When the user asks you to remember
a durable project fact, preference, or correction, update that project's memory folder
using concise Markdown files and a one-line pointer in MEMORY.md.
`, filepath.Join(agyConfigDir, "memory"))
	return os.WriteFile(rulePath, []byte(content), 0o644)
}
