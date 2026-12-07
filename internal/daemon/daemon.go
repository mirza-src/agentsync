package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
	"github.com/mirza-src/agentsync/internal/syncer"
)

type Status struct {
	PID        int             `json:"pid"`
	Running    bool            `json:"running"`
	Direction  string          `json:"direction"`
	AssetMode  model.AssetMode `json:"assetMode"`
	Engine     string          `json:"engine"`
	StartedAt  time.Time       `json:"startedAt"`
	LastSyncAt time.Time       `json:"lastSyncAt"`
	LastStats  model.SyncStats `json:"lastStats"`
	LastError  string          `json:"lastError,omitempty"`
}

type RunOptions struct {
	Direction     string
	AssetMode     model.AssetMode
	SessionEngine model.SessionEngine
	Interval      time.Duration
	SyncSessions  bool
	SyncSkills    bool
	SyncMemories  bool
	Once          bool
	Log           func(format string, args ...any)
}

func PIDPath(stateDir string) string {
	return filepath.Join(stateDir, "daemon.pid")
}

func StatusPath(stateDir string) string {
	return filepath.Join(stateDir, "daemon.status.json")
}

func ReadStatus(stateDir string) Status {
	var st Status
	if data, err := os.ReadFile(StatusPath(stateDir)); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	if pidBytes, err := os.ReadFile(PIDPath(stateDir)); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes))); err == nil && pid > 0 {
			st.PID = pid
			st.Running = processAlive(pid)
		}
	} else {
		st.Running = false
	}
	return st
}

func processAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

// Run executes the agentsync background daemon: watches all registered provider
// directories with fsnotify (debounced) and runs periodic reconciliation.
func Run(ctx context.Context, cfg config.Config, reg *provider.Registry, st *state.Store, opts RunOptions) error {
	logf := opts.Log
	if logf == nil {
		logf = func(format string, args ...any) {
			fmt.Printf(time.Now().Format("15:04:05")+" "+format+"\n", args...)
		}
	}

	interval := opts.Interval
	if interval <= 0 {
		interval = time.Duration(cfg.IntervalSeconds) * time.Second
	}
	if interval < 2*time.Second {
		interval = 2 * time.Second
	}

	dir := opts.Direction
	dirLabel := dir
	if dirLabel == "" {
		dirLabel = strings.Join(cfg.DefaultRules, ", ")
	}
	mode := opts.AssetMode
	if mode == "" {
		mode = cfg.AssetMode
	}
	engine := opts.SessionEngine
	if engine == "" {
		engine = cfg.SessionEngine
	}

	status := Status{
		PID:       os.Getpid(),
		Running:   true,
		Direction: dirLabel,
		AssetMode: mode,
		Engine:    string(engine),
		StartedAt: time.Now().UTC(),
	}

	if !opts.Once {
		_ = os.MkdirAll(cfg.StateDir, 0o755)
		_ = os.WriteFile(PIDPath(cfg.StateDir), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
		defer func() {
			status.Running = false
			writeStatus(cfg.StateDir, status)
			_ = os.Remove(PIDPath(cfg.StateDir))
		}()
	}

	runCycle := func(reason string) {
		syncOpts := syncer.Options{
			Direction:     dir,
			AssetMode:     mode,
			SessionEngine: engine,
			Log:           logf,
		}
		var combined model.SyncStats
		var lastErr string

		if opts.SyncSessions {
			s, err := syncer.SyncSessions(cfg, reg, st, syncOpts)
			if err != nil {
				lastErr = err.Error()
				logf("session sync error (%s): %v", reason, err)
			} else {
				combined = s
			}
		}
		if opts.SyncSkills {
			n, errs := syncer.SyncSkills(cfg, reg, st, syncOpts)
			combined.SkillsSynced = n
			combined.Errors = append(combined.Errors, errs...)
		}
		if opts.SyncMemories {
			n, errs := syncer.SyncMemories(cfg, reg, st, syncOpts)
			combined.MemoriesSynced = n
			combined.Errors = append(combined.Errors, errs...)
		}

		status.LastSyncAt = time.Now().UTC()
		status.LastStats = combined
		status.LastError = lastErr
		writeStatus(cfg.StateDir, status)

		totalChanges := combined.SessionsCreatedAgy + combined.SessionsUpdatedAgy +
			combined.SessionsCreatedClaude + combined.SessionsUpdatedClaude +
			combined.SkillsSynced + combined.MemoriesSynced
		if totalChanges > 0 || reason == "startup" {
			logf("sync (%s): +agy=%d ~agy=%d +claude=%d ~claude=%d skills=%d memories=%d errs=%d",
				reason,
				combined.SessionsCreatedAgy, combined.SessionsUpdatedAgy,
				combined.SessionsCreatedClaude, combined.SessionsUpdatedClaude,
				combined.SkillsSynced, combined.MemoriesSynced, len(combined.Errors))
		}
	}

	logf("agentsync daemon starting (rules=%s mode=%s engine=%s interval=%s allProjects=%v)",
		dirLabel, mode, engine, interval, cfg.AllProjects)
	runCycle("startup")
	if opts.Once {
		return nil
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logf("fsnotify unavailable (%v); falling back to polling every %s", err, interval)
	} else {
		defer watcher.Close()
		addProviderWatches(watcher, reg, logf)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var debounce *time.Timer
	var debounceCh <-chan time.Time
	resetDebounce := func() {
		if debounce == nil {
			debounce = time.NewTimer(1500 * time.Millisecond)
			debounceCh = debounce.C
		} else {
			if !debounce.Stop() {
				select {
				case <-debounce.C:
				default:
				}
			}
			debounce.Reset(1500 * time.Millisecond)
		}
	}

	var watchEvents <-chan fsnotify.Event
	var watchErrors <-chan error
	if watcher != nil {
		watchEvents = watcher.Events
		watchErrors = watcher.Errors
	}

	for {
		select {
		case <-ctx.Done():
			logf("agentsync daemon stopping")
			return nil
		case ev, ok := <-watchEvents:
			if !ok {
				watchEvents = nil
				continue
			}
			// Ignore temporary files and WAL shm noise unless write/create.
			base := filepath.Base(ev.Name)
			if strings.HasSuffix(base, ".tmp") || strings.HasSuffix(base, ".agentsync.tmp") || strings.HasSuffix(base, "-shm") {
				continue
			}
			if ev.Has(fsnotify.Create) {
				if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() && watcher != nil {
					_ = watcher.Add(ev.Name)
				}
			}
			resetDebounce()
		case err, ok := <-watchErrors:
			if !ok {
				watchErrors = nil
				continue
			}
			logf("watcher error: %v", err)
		case <-debounceCh:
			debounceCh = nil
			debounce = nil
			runCycle("fs-change")
		case <-ticker.C:
			if watcher != nil {
				addProviderWatches(watcher, reg, nil)
			}
			runCycle("periodic")
		}
	}
}

func addProviderWatches(w *fsnotify.Watcher, reg *provider.Registry, logf func(string, ...any)) {
	for _, p := range reg.All() {
		for _, root := range p.WatchDirs() {
			if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
				continue
			}
			_ = w.Add(root)
			// Watch one level deep (e.g. ~/.claude/projects/<encoded-cwd>/ and memory/).
			entries, err := os.ReadDir(root)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				sub := filepath.Join(root, e.Name())
				_ = w.Add(sub)
				mem := filepath.Join(sub, "memory")
				if fi, err := os.Stat(mem); err == nil && fi.IsDir() {
					_ = w.Add(mem)
				}
			}
			if logf != nil {
				logf("watching %s (%s)", root, p.Name())
			}
		}
	}
}

func writeStatus(stateDir string, st Status) {
	_ = os.MkdirAll(stateDir, 0o755)
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	tmp := StatusPath(stateDir) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, StatusPath(stateDir))
	}
}
