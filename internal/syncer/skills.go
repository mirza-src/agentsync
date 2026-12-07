package syncer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
)

// SyncSkills synchronizes global and project-level skills across configured provider pairs
// using either copy mode (default, 3-way hash/mtime) or symlink mode.
func SyncSkills(cfg config.Config, reg *provider.Registry, st *state.Store, opts Options) (int, []string) {
	var synced int
	var errs []string

	// 1. Global skills using effective global rules (or CLI --direction override).
	gPairs, err := reg.ResolveRules(globalRules(cfg, opts))
	if err != nil {
		return 0, []string{err.Error()}
	}
	gMode := assetModeForWorkspace(cfg, opts, "")
	n, e := runSkillPairs(cfg, st, "global", gPairs, gMode, opts, func(p provider.Provider) string {
		return p.GlobalSkillsDir()
	})
	synced += n
	errs = append(errs, e...)

	// 2. Project skills using each workspace's resolved rules.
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
		if pr := cfg.ProjectRuleFor(ws); pr != nil && pr.SyncSkills != nil && !*pr.SyncSkills {
			continue
		}
		pairs, err := reg.ResolveRules(rules)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		mode := assetModeForWorkspace(cfg, opts, ws)
		n, e := runSkillPairs(cfg, st, "project:"+ws, pairs, mode, opts, func(p provider.Provider) string {
			return p.ProjectSkillsDir(ws)
		})
		synced += n
		errs = append(errs, e...)
	}

	return synced, errs
}

func runSkillPairs(cfg config.Config, st *state.Store, scope string, pairs [][2]provider.Provider, mode model.AssetMode, opts Options, dirFn func(provider.Provider) string) (int, []string) {
	allowDir := make(map[string]bool, len(pairs))
	for _, pair := range pairs {
		allowDir[string(pair[0].Name())+"->"+string(pair[1].Name())] = true
	}
	var synced int
	var errs []string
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

		d1, d2 := dirFn(p1), dirFn(p2)
		if !dirExists(d1) && !dirExists(d2) {
			continue
		}
		a2b := allowDir[string(p1.Name())+"->"+string(p2.Name())]
		b2a := allowDir[string(p2.Name())+"->"+string(p1.Name())]
		n, e := syncSkillsDirs(cfg, st, scope, p1, p2, d1, d2, a2b, b2a, mode, opts)
		synced += n
		errs = append(errs, e...)
	}
	return synced, errs
}

func syncSkillsDirs(cfg config.Config, st *state.Store, scope string, p1, p2 provider.Provider, dir1, dir2 string, a2b, b2a bool, mode model.AssetMode, opts Options) (int, []string) {
	if mode == model.AssetModeSymlink {
		return syncSkillsSymlink(scope, p1, p2, dir1, dir2, a2b, b2a, opts)
	}
	return syncDirectoryTreeCopy(cfg, st, "skill", scope, p1.Name(), p2.Name(), dir1, dir2, a2b, b2a, opts, shouldSkipSkillPath)
}

func syncSkillsSymlink(scope string, p1, p2 provider.Provider, dir1, dir2 string, a2b, b2a bool, opts Options) (int, []string) {
	var synced int
	var errs []string

	linkOneWay := func(srcName, dstName model.Source, srcDir, dstDir string) {
		entries, err := os.ReadDir(srcDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			srcEntry := filepath.Join(srcDir, name)
			// Ensure it resolves to a directory (including symlinked Nix store skill dirs).
			fi, err := os.Stat(srcEntry)
			if err != nil || !fi.IsDir() {
				continue
			}
			dstEntry := filepath.Join(dstDir, name)
			if _, lerr := os.Lstat(dstEntry); lerr == nil {
				continue // Already present on destination.
			}
			opts.logf("[skill symlink %s %s->%s] %s -> %s", scope, srcName, dstName, dstEntry, srcEntry)
			if opts.DryRun {
				synced++
				continue
			}
			if err := os.MkdirAll(dstDir, 0o755); err != nil {
				errs = append(errs, err.Error())
				continue
			}
			// Resolve symlink target if srcEntry itself is a symlink so we avoid chains.
			target := srcEntry
			if resolved, rerr := filepath.EvalSymlinks(srcEntry); rerr == nil {
				target = resolved
			}
			if err := os.Symlink(target, dstEntry); err != nil {
				errs = append(errs, err.Error())
				continue
			}
			synced++
		}
	}

	if a2b {
		linkOneWay(p1.Name(), p2.Name(), dir1, dir2)
	}
	if b2a {
		linkOneWay(p2.Name(), p1.Name(), dir2, dir1)
	}
	return synced, errs
}

func shouldSkipSkillPath(rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, p := range parts {
		if p == ".trash" || p == ".git" || p == ".DS_Store" || strings.Contains(p, ".sync-conflict-") {
			return true
		}
	}
	return false
}

// syncDirectoryTreeCopy performs 3-way hash+mtime synchronization of all regular files
// (dereferencing symlinks such as Nix store links into writable copies) between dir1 and dir2.
func syncDirectoryTreeCopy(
	cfg config.Config,
	st *state.Store,
	kind, scope string,
	p1, p2 model.Source,
	dir1, dir2 string,
	a2b, b2a bool,
	opts Options,
	skip func(rel string) bool,
) (int, []string) {
	files1 := listFilesFollowingDirSymlinks(dir1, skip)
	files2 := listFilesFollowingDirSymlinks(dir2, skip)

	allRel := make(map[string]struct{}, len(files1)+len(files2))
	for k := range files1 {
		allRel[k] = struct{}{}
	}
	for k := range files2 {
		allRel[k] = struct{}{}
	}

	var synced int
	var errs []string

	for rel := range allRel {
		f1, ok1 := files1[rel]
		f2, ok2 := files2[rel]
		changed, err := syncSingleFileCopy(cfg, st, kind, scope, rel, p1, p2, dir1, dir2, filepath.Join(dir1, rel), filepath.Join(dir2, rel), ok1, ok2, f1, f2, a2b, b2a, opts)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if changed {
			synced++
		}
	}
	return synced, errs
}

type fileMeta struct {
	hash  string
	mtime int64
}

func syncSingleFileCopy(
	cfg config.Config,
	st *state.Store,
	kind, scope, rel string,
	p1, p2 model.Source,
	root1, root2 string,
	path1, path2 string,
	ok1, ok2 bool,
	m1, m2 fileMeta,
	a2b, b2a bool,
	opts Options,
) (bool, error) {
	var rec *state.FileSyncRecord
	if st != nil {
		rec, _ = st.GetFileSync(kind, scope, rel, p1, p2)
	}

	copyFile := func(src, dst, dstRoot string, srcName, dstName model.Source) (bool, error) {
		if cfg.PreserveSymlinks && isSymlinkInRoot(dstRoot, dst) {
			opts.logf("[%s skip symlink %s %s->%s] %s (protected by preserveSymlinks)", kind, scope, srcName, dstName, dst)
			return false, nil
		}
		opts.logf("[%s copy %s %s->%s] %s", kind, scope, srcName, dstName, rel)
		if opts.DryRun {
			return true, nil
		}
		if cfg.BackupBeforeWrite && st != nil {
			_, _ = st.BackupFile(dst)
		}
		if err := atomicCopyWritable(src, dst); err != nil {
			return false, err
		}
		return true, nil
	}

	saveState := func(h1, h2 string, t1, t2 int64) {
		if opts.DryRun || st == nil {
			return
		}
		_ = st.UpsertFileSync(state.FileSyncRecord{
			Kind:          kind,
			Scope:         scope,
			RelPath:       rel,
			LeftProvider:  p1,
			RightProvider: p2,
			LeftHash:      h1,
			RightHash:     h2,
			LeftMtime:     t1,
			RightMtime:    t2,
			SyncedAt:      time.Now().Unix(),
		})
	}

	switch {
	case ok1 && !ok2:
		if !a2b {
			return false, nil
		}
		wrote, err := copyFile(path1, path2, root2, p1, p2)
		if err != nil || !wrote {
			return false, err
		}
		saveState(m1.hash, m1.hash, m1.mtime, m1.mtime)
		return true, nil

	case !ok1 && ok2:
		if !b2a {
			return false, nil
		}
		wrote, err := copyFile(path2, path1, root1, p2, p1)
		if err != nil || !wrote {
			return false, err
		}
		saveState(m2.hash, m2.hash, m2.mtime, m2.mtime)
		return true, nil

	case ok1 && ok2:
		if m1.hash == m2.hash {
			if rec == nil || rec.LeftHash != m1.hash || rec.RightHash != m2.hash {
				saveState(m1.hash, m2.hash, m1.mtime, m2.mtime)
			}
			return false, nil
		}
		// Hashes differ: decide winner using 3-way baseline first, then mtime.
		leftChanged := rec == nil || m1.hash != rec.LeftHash
		rightChanged := rec == nil || m2.hash != rec.RightHash

		if leftChanged && !rightChanged && a2b {
			wrote, err := copyFile(path1, path2, root2, p1, p2)
			if err != nil || !wrote {
				return false, err
			}
			saveState(m1.hash, m1.hash, m1.mtime, m1.mtime)
			return true, nil
		}
		if rightChanged && !leftChanged && b2a {
			wrote, err := copyFile(path2, path1, root1, p2, p1)
			if err != nil || !wrote {
				return false, err
			}
			saveState(m2.hash, m2.hash, m2.mtime, m2.mtime)
			return true, nil
		}
		// Both changed or first-time divergence: newer mtime wins if allowed.
		if m1.mtime >= m2.mtime && a2b {
			wrote, err := copyFile(path1, path2, root2, p1, p2)
			if err != nil || !wrote {
				return false, err
			}
			saveState(m1.hash, m1.hash, m1.mtime, m1.mtime)
			return true, nil
		}
		if b2a {
			wrote, err := copyFile(path2, path1, root1, p2, p1)
			if err != nil || !wrote {
				return false, err
			}
			saveState(m2.hash, m2.hash, m2.mtime, m2.mtime)
			return true, nil
		}
		if a2b {
			wrote, err := copyFile(path1, path2, root2, p1, p2)
			if err != nil || !wrote {
				return false, err
			}
			saveState(m1.hash, m1.hash, m1.mtime, m1.mtime)
			return true, nil
		}
	}
	return false, nil
}

// isSymlinkInRoot reports whether target itself or any path component beneath root
// (e.g. ~/.claude/skills/nix-managed-skill -> /nix/store/...) is a symlink.
func isSymlinkInRoot(root, target string) bool {
	if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return false
	}
	cur := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if fi, err := os.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func listFilesFollowingDirSymlinks(root string, skip func(string) bool) map[string]fileMeta {
	out := make(map[string]fileMeta)
	if !dirExists(root) {
		return out
	}

	var walk func(dir, relPrefix string, depth int)
	walk = func(dir, relPrefix string, depth int) {
		if depth > 12 {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			rel := name
			if relPrefix != "" {
				rel = filepath.Join(relPrefix, name)
			}
			if skip != nil && skip(rel) {
				continue
			}
			full := filepath.Join(dir, name)
			fi, err := os.Stat(full) // follows symlinks (including Nix store dirs/files)
			if err != nil {
				continue
			}
			if fi.IsDir() {
				walk(full, rel, depth+1)
				continue
			}
			if fi.Mode().IsRegular() {
				if h, err := hashFile(full); err == nil {
					out[rel] = fileMeta{hash: h, mtime: fi.ModTime().Unix()}
				}
			}
		}
	}

	walk(root, "", 0)
	return out
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func atomicCopyWritable(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// If dst is currently a symlink, remove it first so we don't write through the symlink.
	if lfi, err := os.Lstat(dst); err == nil && lfi.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(dst)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	fi, err := in.Stat()
	if err != nil {
		return err
	}
	mode := fi.Mode().Perm() | 0o200 // ensure owner-writable even when copying from /nix/store
	if mode == 0o200 {
		mode = 0o644
	}

	tmp := dst + ".agentsync.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chtimes(dst, time.Now(), fi.ModTime())
	return nil
}

func dirExists(p string) bool {
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func readFileMeta(p string) (fileMeta, bool) {
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return fileMeta{}, false
	}
	h, err := hashFile(p)
	if err != nil {
		return fileMeta{}, false
	}
	return fileMeta{hash: h, mtime: fi.ModTime().Unix()}, true
}

func isAtIncludePointer(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	trimmed := strings.TrimSpace(string(data))
	return strings.HasPrefix(trimmed, "@") && !strings.Contains(trimmed, "\n") && len(trimmed) < 120
}

func symlinkFileIfMissing(src, dst string, dryRun bool) (bool, error) {
	if !fileExists(src) {
		return false, nil
	}
	if _, err := os.Lstat(dst); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if dryRun {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	target := src
	if resolved, err := filepath.EvalSymlinks(src); err == nil {
		target = resolved
	}
	return true, os.Symlink(target, dst)
}
