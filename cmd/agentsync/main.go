package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/daemon"
	"github.com/mirza-src/agentsync/internal/hooks"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/mover"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
	"github.com/mirza-src/agentsync/internal/syncer"
	"github.com/mirza-src/agentsync/internal/tui"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	var cfgPath string
	args := os.Args[1:]
	if len(args) >= 2 && (args[0] == "--config" || args[0] == "-c") {
		cfgPath = args[1]
		args = args[2:]
	} else if len(args) >= 1 && strings.HasPrefix(args[0], "--config=") {
		cfgPath = strings.TrimPrefix(args[0], "--config=")
		args = args[1:]
	}

	if len(args) == 0 {
		printUsage()
		os.Exit(0)
	}

	cmd := args[0]
	subArgs := args[1:]

	var err error
	switch cmd {
	case "sync":
		err = cmdSync(cfgPath, subArgs)
	case "daemon", "serve":
		err = cmdDaemon(cfgPath, subArgs)
	case "projects", "pick":
		err = cmdProjects(cfgPath, subArgs)
	case "move", "mv":
		err = cmdMove(cfgPath, subArgs)
	case "list", "ls":
		err = cmdList(cfgPath, subArgs)
	case "status":
		err = cmdStatus(cfgPath)
	case "hooks":
		err = cmdHooksManage(cfgPath, subArgs)
	case "hook":
		err = cmdHookHandle(cfgPath, subArgs)
	case "config":
		err = cmdConfig(cfgPath, subArgs)
	case "completion":
		cfg, _ := config.Load(cfgPath)
		reg := provider.DefaultRegistry(cfg)
		err = cmdCompletion(reg.NameStrings(), subArgs)
	case "version", "--version", "-v":
		fmt.Printf("agentsync %s\n", version)
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`agentsync — bidirectional sync for AI coding agent sessions, skills, and memories

Usage:
  agentsync [--config PATH] <command> [flags]

Commands:
  sync        Run a one-shot sync (sessions, skills, memories) with custom or configured rules
  daemon      Run background watcher + periodic sync daemon (alias: serve)
  projects    Configure synced projects and rules via hierarchical TUI picker (alias: pick)
  move        Move a session (or linked pair) to another project directory (alias: mv)
  list        List discovered sessions across registered agents (alias: ls)
  status      Show sync config, counts, hooks, and daemon status
  hooks       Install, uninstall, or check Antigravity lifecycle hooks
  config      Show or initialize config file
  completion  Generate shell completion script (bash, zsh, fish)
  version     Print version

Run 'agentsync <command> --help' for command-specific flags.
`)
}

func loadRuntime(cfgPath string) (config.Config, *provider.Registry, *state.Store, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return cfg, nil, nil, err
	}
	reg := provider.DefaultRegistry(cfg)
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		return cfg, nil, nil, err
	}
	return cfg, reg, st, nil
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ", ") }
func (s *stringSliceFlag) Set(v string) error {
	if t := strings.TrimSpace(v); t != "" {
		*s = append(*s, t)
	}
	return nil
}

func cmdSync(cfgPath string, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ExitOnError)
	var rulesFlag stringSliceFlag
	fs.Var(&rulesFlag, "rule", `Sync rule expression, repeatable (e.g. --rule "* -> agy" --rule "claude <-> agy")`)
	fromAgents := fs.String("from", "", "Source agent(s) (comma-separated or 'all', paired with --to)")
	toAgents := fs.String("to", "", "Destination agent(s) (comma-separated or 'all', paired with --from)")
	biShort := fs.Bool("bi", false, "Make --from/--to bidirectional (alias for --bidirectional)")
	biLong := fs.Bool("bidirectional", false, "Make --from/--to bidirectional")
	mode := fs.String("mode", "", "Skills/memories sync mode: copy (default) or symlink")
	engine := fs.String("engine", "", "Session engine: native (SQLite+protobuf) or hooks")
	tools := fs.String("tools", "", "Tool call sync mode: native (default) or none (prose-only)")
	incSessions := fs.Bool("sessions", false, "Include sessions (combinable with --skills and --memories; defaults to config when none set)")
	incSession := fs.Bool("session", false, "Alias for --sessions")
	incSkills := fs.Bool("skills", false, "Include skills (combinable with --sessions and --memories; defaults to config when none set)")
	incSkill := fs.Bool("skill", false, "Alias for --skills")
	incMemories := fs.Bool("memories", false, "Include memories (combinable with --sessions and --skills; defaults to config when none set)")
	incMemory := fs.Bool("memory", false, "Alias for --memories")
	project := fs.String("project", "", "Limit sync to a single project directory")
	overwriteSymlinks := fs.Bool("overwrite-symlinks", false, "Allow copy mode to replace destination symlinks")
	force := fs.Bool("force", false, "Recompute and replace synthesized target sessions even if already synced")
	reapply := fs.Bool("reapply", false, "Alias for --force")
	dryRun := fs.Bool("dry-run", false, "Preview actions without writing changes")
	verbose := fs.Bool("verbose", false, "Print every synced item")
	_ = fs.Parse(args)

	cfg, reg, st, err := loadRuntime(cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()
	if *overwriteSymlinks {
		cfg.PreserveSymlinks = false
	}

	rules := append([]string(nil), rulesFlag...)
	if built, err := provider.BuildRuleFromFlags(*fromAgents, *toAgents, *biShort || *biLong); err != nil {
		return err
	} else if built != "" {
		rules = append(rules, built)
	}

	assetMode := cfg.AssetMode
	if *mode != "" {
		assetMode, err = model.ParseAssetMode(*mode)
		if err != nil {
			return err
		}
	}
	sessEngine := cfg.SessionEngine
	if *engine != "" {
		sessEngine, err = model.ParseSessionEngine(*engine)
		if err != nil {
			return err
		}
	}
	toolMode := cfg.ToolMode
	if *tools != "" {
		toolMode, err = model.ParseToolMode(*tools)
		if err != nil {
			return err
		}
	}

	wantSessions := *incSessions || *incSession
	wantSkills := *incSkills || *incSkill
	wantMemories := *incMemories || *incMemory
	doSessions := cfg.SyncSessions
	doSkills := cfg.SyncSkills
	doMemories := cfg.SyncMemories
	if wantSessions || wantSkills || wantMemories {
		doSessions = wantSessions
		doSkills = wantSkills
		doMemories = wantMemories
	}

	var logFn func(string, ...any)
	if *verbose || *dryRun {
		logFn = func(format string, args ...any) {
			fmt.Printf(format+"\n", args...)
		}
	}

	opts := syncer.Options{
		Rules:         rules,
		AssetMode:     assetMode,
		SessionEngine: sessEngine,
		ToolMode:      toolMode,
		ProjectFilter: *project,
		Force:         *force || *reapply,
		DryRun:        *dryRun,
		Log:           logFn,
	}

	var stats model.SyncStats
	if doSessions {
		s, err := syncer.SyncSessions(cfg, reg, st, opts)
		if err != nil {
			return err
		}
		stats = s
	}
	if doSkills {
		n, errs := syncer.SyncSkills(cfg, reg, st, opts)
		stats.SkillsSynced = n
		stats.Errors = append(stats.Errors, errs...)
	}
	if doMemories {
		n, errs := syncer.SyncMemories(cfg, reg, st, opts)
		stats.MemoriesSynced = n
		stats.Errors = append(stats.Errors, errs...)
	}

	prefix := "Synced"
	if *dryRun {
		prefix = "Dry-run"
	}
	fmt.Printf("%s: sessions(%s) skills:%d memories:%d errors:%d\n",
		prefix,
		stats.FormatSessionCounts(reg.NameStrings()),
		stats.SkillsSynced, stats.MemoriesSynced, len(stats.Errors))
	for _, e := range stats.Errors {
		fmt.Fprintf(os.Stderr, "  warn: %s\n", e)
	}
	return nil
}

func cmdDaemon(cfgPath string, args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	var rulesFlag stringSliceFlag
	fs.Var(&rulesFlag, "rule", `Sync rule override, repeatable (e.g. --rule "* -> agy")`)
	fromAgents := fs.String("from", "", "Source agent(s) (comma-separated or 'all', paired with --to)")
	toAgents := fs.String("to", "", "Destination agent(s) (comma-separated or 'all', paired with --from)")
	biShort := fs.Bool("bi", false, "Make --from/--to bidirectional (alias for --bidirectional)")
	biLong := fs.Bool("bidirectional", false, "Make --from/--to bidirectional")
	mode := fs.String("mode", "", "Skills/memories sync mode: copy or symlink")
	engine := fs.String("engine", "", "Session engine: native or hooks")
	tools := fs.String("tools", "", "Tool call sync mode: native (default) or none (prose-only)")
	incSessions := fs.Bool("sessions", false, "Include sessions (combinable with --skills and --memories; defaults to config when none set)")
	incSession := fs.Bool("session", false, "Alias for --sessions")
	incSkills := fs.Bool("skills", false, "Include skills (combinable with --sessions and --memories; defaults to config when none set)")
	incSkill := fs.Bool("skill", false, "Alias for --skills")
	incMemories := fs.Bool("memories", false, "Include memories (combinable with --sessions and --skills; defaults to config when none set)")
	incMemory := fs.Bool("memory", false, "Alias for --memories")
	interval := fs.Duration("interval", 0, "Periodic reconcile interval (e.g. 30s)")
	once := fs.Bool("once", false, "Run a single cycle and exit")
	_ = fs.Parse(args)

	cfg, reg, st, err := loadRuntime(cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	rules := append([]string(nil), rulesFlag...)
	if built, err := provider.BuildRuleFromFlags(*fromAgents, *toAgents, *biShort || *biLong); err != nil {
		return err
	} else if built != "" {
		rules = append(rules, built)
	}
	if len(rules) > 0 {
		if _, err := reg.ResolveRules(rules); err != nil {
			return err
		}
	}

	assetMode := cfg.AssetMode
	if *mode != "" {
		assetMode, err = model.ParseAssetMode(*mode)
		if err != nil {
			return err
		}
	}
	sessEngine := cfg.SessionEngine
	if *engine != "" {
		sessEngine, err = model.ParseSessionEngine(*engine)
		if err != nil {
			return err
		}
	}
	toolMode := cfg.ToolMode
	if *tools != "" {
		toolMode, err = model.ParseToolMode(*tools)
		if err != nil {
			return err
		}
	}

	wantSessions := *incSessions || *incSession
	wantSkills := *incSkills || *incSkill
	wantMemories := *incMemories || *incMemory
	doSessions, doSkills, doMemories := true, true, true
	if wantSessions || wantSkills || wantMemories {
		doSessions = wantSessions
		doSkills = wantSkills
		doMemories = wantMemories
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return daemon.Run(ctx, cfg, reg, st, daemon.RunOptions{
		ConfigPath:    resolvedConfigPath(cfgPath),
		Rules:         rules,
		AssetMode:     assetMode,
		SessionEngine: sessEngine,
		ToolMode:      toolMode,
		Interval:      *interval,
		SyncSessions:  doSessions,
		SyncSkills:    doSkills,
		SyncMemories:  doMemories,
		Once:          *once,
	})
}

func cmdProjects(cfgPath string, args []string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	reg := provider.DefaultRegistry(cfg)

	if len(args) > 0 {
		switch args[0] {
		case "list", "ls":
			fmt.Printf("Default rules: %s\n", strings.Join(cfg.DefaultRules, ", "))
			if len(cfg.GlobalRules) > 0 {
				fmt.Printf("Global rules:  %s\n", strings.Join(cfg.GlobalRules, ", "))
			}
			if cfg.AllProjects {
				fmt.Printf("Scope:         ALL projects (%d override(s))\n", len(cfg.Projects))
			} else {
				fmt.Printf("Scope:         selected projects (%d)\n", len(cfg.Projects))
			}
			for _, p := range cfg.Projects {
				if len(p.Rules) > 0 {
					fmt.Printf("  %s  [%s]\n", p.Path, strings.Join(p.Rules, ", "))
				} else {
					fmt.Printf("  %s  [inherit: %s]\n", p.Path, strings.Join(cfg.DefaultRules, ", "))
				}
			}
			return nil
		case "all":
			cfg.AllProjects = true
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Println("Configured to sync all projects.")
			return nil
		case "default":
			if len(args) < 2 {
				return fmt.Errorf("usage: agentsync projects default <rule>...  (e.g. \"* -> agy\" or \"* <-> *\")")
			}
			rules := args[1:]
			if _, err := reg.ResolveRules(rules); err != nil {
				return err
			}
			cfg.DefaultRules = rules
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Printf("Saved default rules [%s] to %s\n", strings.Join(cfg.DefaultRules, ", "), resolvedConfigPath(cfgPath))
			return nil
		case "rule":
			if len(args) < 3 {
				return fmt.Errorf("usage: agentsync projects rule <dir> <rule>...  (e.g. \"claude <-> agy\", \"* -> agy\", \"none\")")
			}
			abs, err := filepath.Abs(args[1])
			if err != nil {
				return err
			}
			rules := args[2:]
			if _, err := reg.ResolveRules(rules); err != nil {
				return err
			}
			cfg.UpsertProjectRule(abs, rules)
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Printf("Saved rule %s -> [%s] to %s\n", abs, strings.Join(rules, ", "), resolvedConfigPath(cfgPath))
			return nil
		case "add":
			if len(args) < 2 {
				return fmt.Errorf("usage: agentsync projects add <dir>...")
			}
			cfg.AllProjects = false
			for _, a := range args[1:] {
				abs, err := filepath.Abs(a)
				if err != nil {
					return err
				}
				cfg.UpsertProjectRule(abs, nil)
			}
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Printf("Saved %d project(s) to %s\n", len(cfg.Projects), resolvedConfigPath(cfgPath))
			return nil
		case "remove", "rm":
			if len(args) < 2 {
				return fmt.Errorf("usage: agentsync projects remove <dir>...")
			}
			for _, a := range args[1:] {
				abs, _ := filepath.Abs(a)
				cfg.RemoveProject(abs)
			}
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Printf("Saved %d project(s) to %s\n", len(cfg.Projects), resolvedConfigPath(cfgPath))
			return nil
		case "-h", "--help", "help":
			fmt.Print(`Usage:
  agentsync projects                      Open interactive hierarchical directory & rule picker
  agentsync projects list                 Show default rules and per-project overrides
  agentsync projects default <rule>...    Set default sync rules (e.g. "* -> agy", "* <-> *")
  agentsync projects rule <dir> <rule>... Set per-directory sync rule (matches subdirs too)
  agentsync projects all                  Switch to syncing all projects
  agentsync projects add <dir>...         Restrict sync to specific project directories
  agentsync projects remove <dir>...      Remove a directory entry/override
`)
			return nil
		}
	}

	discovered, err := reg.DiscoverAllProjects()
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	var agents []model.Source
	for _, p := range reg.All() {
		agents = append(agents, p.Name())
	}
	resolvePairs := func(rules []string) [][2]model.Source {
		pairs, err := reg.ResolveRules(rules)
		if err != nil {
			return nil
		}
		out := make([][2]model.Source, 0, len(pairs))
		for _, pair := range pairs {
			out = append(out, [2]model.Source{pair[0].Name(), pair[1].Name()})
		}
		return out
	}
	res, err := tui.PickProjects(home, discovered, cfg.AllProjects, cfg.DefaultRules, cfg.Projects, agents, resolvePairs)
	if err != nil {
		return err
	}
	if !res.Saved {
		fmt.Println("Canceled; config unchanged.")
		return nil
	}
	cfg.AllProjects = res.AllProjects
	cfg.DefaultRules = res.DefaultRules
	cfg.Projects = res.Projects
	if err := config.Save(cfgPath, cfg); err != nil {
		return err
	}
	if cfg.AllProjects {
		fmt.Printf("Saved config (%s): ALL projects, default [%s], %d override(s).\n",
			resolvedConfigPath(cfgPath), strings.Join(cfg.DefaultRules, ", "), len(cfg.Projects))
	} else {
		fmt.Printf("Saved config (%s): %d selected project(s), default [%s].\n",
			resolvedConfigPath(cfgPath), len(cfg.Projects), strings.Join(cfg.DefaultRules, ", "))
	}
	for _, p := range cfg.Projects {
		if len(p.Rules) > 0 {
			fmt.Printf("  %s  [%s]\n", p.Path, strings.Join(p.Rules, ", "))
		} else {
			fmt.Printf("  %s\n", p.Path)
		}
	}
	return nil
}

func cmdMove(cfgPath string, args []string) error {
	fs := flag.NewFlagSet("move", flag.ExitOnError)
	targetDir := fs.String("to", "", "Target project directory")
	source := fs.String("source", "auto", "Source agent: auto, both, claude, agy (or any registered agent)")
	dryRun := fs.Bool("dry-run", false, "Preview move without modifying files")
	_ = fs.Parse(reorderFlags(args, map[string]bool{"--to": true, "-to": true, "--source": true, "-source": true}))

	cfg, reg, st, err := loadRuntime(cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	sessionID := ""
	if fs.NArg() > 0 {
		sessionID = fs.Arg(0)
	}
	if *targetDir == "" && fs.NArg() > 1 {
		*targetDir = fs.Arg(1)
	}

	// Interactive session picker if no session ID provided.
	if sessionID == "" {
		allSessions := collectAllSessions(reg, *source, "")
		if len(allSessions) == 0 {
			return fmt.Errorf("no sessions found to move")
		}
		picked, err := tui.PickSession("Select a session to move", allSessions)
		if err != nil {
			return err
		}
		if !picked.Selected {
			fmt.Println("Canceled.")
			return nil
		}
		sessionID = picked.Session.ID
		if *source == "auto" {
			*source = "auto" // keep auto so linked counterparts move together
		}
	}

	// Interactive hierarchical directory picker if no --to provided.
	if *targetDir == "" {
		discovered, _ := reg.DiscoverAllProjects()
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		picked, err := tui.PickDirectory("Select destination project directory", home, discovered, cwd)
		if err != nil {
			return err
		}
		if !picked.Selected {
			fmt.Println("Canceled.")
			return nil
		}
		*targetDir = picked.Path
	}

	res, err := mover.Move(cfg, reg, st, mover.Request{
		SessionID: sessionID,
		TargetDir: *targetDir,
		Source:    *source,
		DryRun:    *dryRun,
	})
	if err != nil {
		return err
	}

	prefix := "Moved"
	if *dryRun {
		prefix = "Dry-run move"
	}
	for _, m := range res.Moved {
		fmt.Printf("%s [%s] %s: %s -> %s\n", prefix, m.Provider, m.SessionID, m.OldWorkspace, res.TargetDir)
	}
	return nil
}

func cmdList(cfgPath string, args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	source := fs.String("source", "all", "Filter by agent: all, claude, agy (or registered agent)")
	project := fs.String("project", "", "Filter by workspace directory")
	limit := fs.Int("limit", 40, "Max sessions to show (0 for unlimited)")
	_ = fs.Parse(args)

	_, reg, st, err := loadRuntime(cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	sessions := collectAllSessions(reg, *source, *project)
	links, _ := st.ListLinks()
	linked := make(map[string]string)
	for _, l := range links {
		linked[string(l.LeftProvider)+":"+l.LeftID] = string(l.RightProvider) + ":" + short(l.RightID)
		linked[string(l.RightProvider)+":"+l.RightID] = string(l.LeftProvider) + ":" + short(l.LeftID)
	}

	home, _ := os.UserHomeDir()
	shown := 0
	for _, s := range sessions {
		if *limit > 0 && shown >= *limit {
			break
		}
		linkTag := "-"
		if other, ok := linked[string(s.Source)+":"+s.ID]; ok {
			linkTag = "↔ " + other
		}
		ws := s.Workspace
		if strings.HasPrefix(ws, home+"/") {
			ws = "~" + ws[len(home):]
		} else if ws == home {
			ws = "~"
		}
		title := s.Title
		if len(title) > 42 {
			title = title[:39] + "..."
		}
		fmt.Printf("%-6s  %-8s  %3dt  %-15s  %-28s  %s\n",
			s.Source, short(s.ID), len(s.Turns), linkTag, ws, title)
		shown++
	}
	fmt.Printf("\nShowing %d of %d session(s) (providers: %s)\n", shown, len(sessions), strings.Join(reg.NameStrings(), ", "))
	return nil
}

func cmdStatus(cfgPath string) error {
	cfg, reg, st, err := loadRuntime(cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	links, _ := st.ListLinks()
	dstat := daemon.ReadStatus(cfg.StateDir)

	fmt.Printf("Config:            %s\n", resolvedConfigPath(cfgPath))
	fmt.Printf("Providers:         %s\n", strings.Join(reg.NameStrings(), ", "))
	fmt.Printf("Default rules:     %s\n", strings.Join(cfg.DefaultRules, ", "))
	if len(cfg.GlobalRules) > 0 {
		fmt.Printf("Global rules:      %s\n", strings.Join(cfg.GlobalRules, ", "))
	}
	fmt.Printf("Engine:            %s\n", cfg.SessionEngine)
	fmt.Printf("Tool mode:         %s\n", cfg.ToolMode)
	fmt.Printf("Asset mode:        %s (skills=%v, memories=%v, preserveSymlinks=%v)\n", cfg.AssetMode, cfg.SyncSkills, cfg.SyncMemories, cfg.PreserveSymlinks)
	if cfg.AllProjects {
		fmt.Printf("Projects:          ALL (%d rule override(s))\n", len(cfg.Projects))
	} else {
		fmt.Printf("Projects:          %d selected\n", len(cfg.Projects))
	}
	for _, p := range cfg.Projects {
		if len(p.Rules) > 0 {
			fmt.Printf("                   - %s [%s]\n", p.Path, strings.Join(p.Rules, ", "))
		} else {
			fmt.Printf("                   - %s\n", p.Path)
		}
	}
	for _, p := range reg.All() {
		sessions, _ := p.ListSessions("")
		fmt.Printf("%-18s %d session(s) (%s)\n", p.DisplayName()+":", len(sessions), p.RootDir())
	}
	fmt.Printf("Linked pairs:      %d\n", len(links))
	fmt.Printf("Agy hooks:         installed=%v (%s)\n", hooks.IsInstalled(cfg), hooks.HooksFilePath(cfg))
	if dstat.Running {
		fmt.Printf("Daemon:            running (pid %d, last sync %s)\n", dstat.PID, dstat.LastSyncAt.Format(time.RFC3339))
	} else {
		fmt.Printf("Daemon:            stopped\n")
	}
	return nil
}

func cmdHooksManage(cfgPath string, args []string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		fmt.Printf("hooks installed=%v (%s)\n", hooks.IsInstalled(cfg), hooks.HooksFilePath(cfg))
		return nil
	}
	switch args[0] {
	case "install":
		path, err := hooks.Install(cfg, "")
		if err != nil {
			return err
		}
		fmt.Printf("Installed agentsync hooks in %s\n", path)
		return nil
	case "uninstall", "remove":
		path, err := hooks.Uninstall(cfg)
		if err != nil {
			return err
		}
		fmt.Printf("Removed agentsync hooks from %s\n", path)
		return nil
	case "status":
		fmt.Printf("hooks installed=%v (%s)\n", hooks.IsInstalled(cfg), hooks.HooksFilePath(cfg))
		return nil
	default:
		return fmt.Errorf("usage: agentsync hooks <install|uninstall|status>")
	}
}

func cmdHookHandle(cfgPath string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: agentsync hook <session-start|pre-invocation|stop>")
	}
	cfg, reg, st, err := loadRuntime(cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	in, err := hooks.ReadInput(os.Stdin)
	if err != nil {
		return err
	}

	switch args[0] {
	case "session-start":
		out := hooks.HandleSessionStart(cfg, reg, st, in)
		return json.NewEncoder(os.Stdout).Encode(out)
	case "pre-invocation":
		out := hooks.HandlePreInvocation(cfg, reg, st, in)
		return json.NewEncoder(os.Stdout).Encode(out)
	case "stop":
		_ = syncer.SyncSingleSession(cfg, reg, st, model.SourceAgy, in.ConversationID)
		_, _ = os.Stdout.WriteString("{}\n")
		return nil
	default:
		return fmt.Errorf("unknown hook event %q", args[0])
	}
}

func cmdConfig(cfgPath string, args []string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "init" {
		if err := config.Save(cfgPath, cfg); err != nil {
			return err
		}
		fmt.Printf("Wrote default config to %s\n", resolvedConfigPath(cfgPath))
		return nil
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func collectAllSessions(reg *provider.Registry, sourceFilter, projectFilter string) []model.Session {
	src := strings.ToLower(strings.TrimSpace(sourceFilter))
	var out []model.Session
	for _, p := range reg.All() {
		if src != "" && src != "all" && src != "auto" && src != "both" && string(p.Name()) != src {
			continue
		}
		s, err := p.ListSessions(projectFilter)
		if err != nil {
			continue
		}
		out = append(out, s...)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

func resolvedConfigPath(cfgPath string) string {
	if cfgPath != "" {
		return cfgPath
	}
	return config.DefaultPath()
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// reorderFlags moves flags before positional args so stdlib flag.FlagSet accepts
// invocations like `agentsync move <id> --to <dir>`.
func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && valueFlags[a] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}
