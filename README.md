# agentsync

Bidirectional CLI and background daemon for synchronizing sessions, skills, and memories across AI coding agents (**Claude Code**, **Antigravity (`agy`)**, and **OpenCode**), built around a pluggable `provider.Provider` interface so additional agents can be integrated cleanly.

## Features

- **Flexible multi-agent rules:** `* <-> *` (`all`), `* -> agy`, `claude <-> agy`, `claude+codex -> agy`, `none`, composable via repeatable `--rule` or `--from`/`--to`/`--bi`.
- **Native session synthesis + hook fallback:**
  - `--engine native` (default): writes directly to Antigravity's SQLite/protobuf conversation store (`conversations/<id>.db`, `conversation_summaries.db`, FTS index, `annotations/`, `history.jsonl`) and Claude Code's JSONL store (`~/.claude/projects/<encoded>/<id>.jsonl`) with zero token cost and automatic backups.
  - `--engine hooks`: fallback engine using `~/.gemini/config/hooks.json` (`SessionStart`, `PreInvocation`, `Stop`) for delta injection and shared project memory recall.
- **Background daemon:** watches all registered provider directories with `fsnotify` (debounced) plus periodic reconciliation; syncs all projects bidirectionally by default or restricts to selected projects.
- **Hierarchical TUI picker:** browse your filesystem hierarchy with expand/collapse, live `/` filtering, discovered agent session badges, and multi-select checkboxes (`agentsync projects`).
- **Session relocation (`agentsync move`):** move any Claude, `agy`, or linked session pair to another project directory (rewriting Claude's encoded folder + JSONL `cwd` + `history.jsonl`, and `agy`'s `conversation_summaries.db` + `raw_summary` + FTS + `trajectory_metadata_blob` + `history.jsonl`).
- **Skills & memories sync:** 3-way hash/mtime copy sync by default (dereferencing read-only Nix store symlinks cleanly) with a `--mode symlink` option.
- **Self-contained pure-Go binary:** `CGO_ENABLED=0`, zero runtime shell dependencies.

## Usage

```bash
# Show current config, discovered sessions, hooks, and daemon state
agentsync status

# List sessions across agents
agentsync list

# Interactive hierarchical directory picker to choose synced projects (or ALL)
agentsync projects

# One-shot sync (uses config rules by default, or override per run)
agentsync sync --dry-run
agentsync sync
agentsync sync --rule "* -> agy"
agentsync sync --rule "claude <-> agy" --rule "opencode -> agy"
agentsync sync --from claude --to agy --skills --memories --mode symlink
agentsync sync --from claude --to agy --bi --sessions --engine hooks

# Move a session (interactive session + directory picker when args omitted)
agentsync move
agentsync move <session-id> --to ~/src/personal/my-project

# Run the background daemon (hot-reloads config.json without restart)
agentsync daemon
agentsync daemon --interval 30s

# Shell completions (installed automatically by flake.nix)
agentsync completion bash
agentsync completion zsh
agentsync completion fish

# Install/uninstall Antigravity lifecycle hooks (for --via-hooks and shared MEMORY.md)
agentsync hooks install
agentsync hooks status
```

## Configuration & Multi-Agent Rules

Stored at `~/.config/agentsync/config.json` (run `agentsync config init` or `agentsync projects` to create).

Sync topology uses arrow rules that scale to any number of registered agents:

- `* <-> *` (`all`) — every registered agent syncs bidirectionally with every other agent
- `* -> agy` — all other agents sync one-way into `agy`
- `* -> ~claude` (or `* -> !claude`) — negation: every agent syncs to every agent *except* `claude` (Claude exports out, all other agents sync bidirectionally, nothing writes back into Claude)
- `claude <-> agy` — bidirectional between Claude Code and `agy`
- `none` — disable sync for a directory (e.g. exclude a subdirectory under a synced parent)

Per-project rules match by **longest directory prefix** (so a rule on `~/src/giantswarm` automatically applies to every repo underneath it). You can also declare multiple named instances of any provider type (e.g. separate work and personal `CLAUDE_CONFIG_DIR` folders) via `providers`:

```json
{
  "defaultRules": ["* -> ~claude"],
  "allProjects": true,
  "projects": [
    {
      "path": "/home/mirza/src/giantswarm",
      "rules": ["* <-> *"]
    }
  ],
  "syncSessions": true,
  "syncSkills": true,
  "syncMemories": true,
  "assetMode": "copy",
  "sessionEngine": "native",
  "intervalSeconds": 30,
  "backupBeforeWrite": true,
  "preserveSymlinks": true
}
```

Example with two separate Claude config directories (`providers` is optional—omitting it registers `claude`, `agy`, and `opencode` with default paths):

```json
"providers": [
  { "name": "claude-work",     "type": "claude",   "dir": "~/.claude-work" },
  { "name": "claude-personal", "type": "claude",   "dir": "~/.claude-personal" },
  { "name": "agy",             "type": "agy",      "dir": "~/.gemini/antigravity-cli", "configDir": "~/.gemini/config" },
  { "name": "opencode",        "type": "opencode", "dir": "~/.local/share/opencode",   "configDir": "~/.config/opencode" }
]
```

You can also manage rules via CLI or interactively (`r` / `R` in `agentsync projects`):

```bash
agentsync projects default "* -> agy"
agentsync projects rule ~/src/giantswarm "claude <-> agy"
agentsync projects rule ~/src/giantswarm/secret "none"
```

## Adding Another Agent Provider

Implement `provider.Provider` in `internal/<agent>/provider.go` (session listing/read/write/move, skill/memory/rule paths, and `WatchDirs`) and register it in `internal/provider/default.go`. The sync engine, mover, daemon watcher, and TUI pickers automatically support any registered provider.

## Nix / devenv

```bash
# Build package
nix build

# Enter dev shell (flake or devenv)
nix develop
devenv shell
```

Home Manager module (`homeManagerModules.default`):

```nix
programs.agentsync = {
  enable = true;
  daemon.enable = true;
  hooks.enable = true;   # declaratively manages ~/.gemini/config/hooks.json
  manageConfig = false;  # keep ~/.config/agentsync/config.json writable for TUI picker
};
```
