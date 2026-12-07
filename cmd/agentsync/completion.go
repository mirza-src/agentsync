package main

import (
	"fmt"
	"strings"
)

func cmdCompletion(agents []string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: agentsync completion <bash|zsh|fish>")
	}
	agentWords := strings.Join(append([]string{"all"}, agents...), " ")
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "bash":
		fmt.Print(bashCompletion(agentWords))
		return nil
	case "zsh":
		fmt.Print(zshCompletion(agentWords))
		return nil
	case "fish":
		fmt.Print(fishCompletion(agents))
		return nil
	default:
		return fmt.Errorf("unsupported shell %q (use bash, zsh, or fish)", args[0])
	}
}

func bashCompletion(agentWords string) string {
	return fmt.Sprintf(`# bash completion for agentsync
_agentsync_completions() {
    local cur prev cmd
    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    local cmds="sync daemon serve projects pick move mv list ls status hooks config completion version help"

    cmd=""
    local i
    for ((i=1; i<COMP_CWORD; i++)); do
        case "${COMP_WORDS[i]}" in
            --config|-c) ((i++)) ;;
            -*) ;;
            *) cmd="${COMP_WORDS[i]}"; break ;;
        esac
    done

    if [[ -z "$cmd" ]]; then
        COMPREPLY=( $(compgen -W "$cmds --config" -- "$cur") )
        return 0
    fi

    case "$prev" in
        --mode)
            COMPREPLY=( $(compgen -W "copy symlink" -- "$cur") )
            return 0 ;;
        --engine)
            COMPREPLY=( $(compgen -W "native hooks" -- "$cur") )
            return 0 ;;
        --tools)
            COMPREPLY=( $(compgen -W "native none" -- "$cur") )
            return 0 ;;
        --from)
            COMPREPLY=( $(compgen -W "%s" -- "$cur") )
            return 0 ;;
        --to)
            if [[ "$cmd" == "move" || "$cmd" == "mv" ]]; then
                COMPREPLY=( $(compgen -d -- "$cur") )
            else
                COMPREPLY=( $(compgen -W "%s" -- "$cur") )
            fi
            return 0 ;;
        --source)
            COMPREPLY=( $(compgen -W "auto %s" -- "$cur") )
            return 0 ;;
        --project|--config|-c)
            COMPREPLY=( $(compgen -d -- "$cur") )
            return 0 ;;
    esac

    case "$cmd" in
        sync)
            COMPREPLY=( $(compgen -W "--rule --from --to --bi --bidirectional --sessions --session --skills --skill --memories --memory --mode --engine --tools --project --overwrite-symlinks --force --reapply --dry-run --verbose" -- "$cur") ) ;;
        daemon|serve)
            COMPREPLY=( $(compgen -W "--rule --from --to --bi --bidirectional --sessions --session --skills --skill --memories --memory --mode --engine --tools --interval --once" -- "$cur") ) ;;
        projects|pick)
            if [[ "$prev" == "add" || "$prev" == "remove" || "$prev" == "rm" || "$prev" == "rule" ]]; then
                COMPREPLY=( $(compgen -d -- "$cur") )
            else
                COMPREPLY=( $(compgen -W "list ls default rule all add remove rm" -- "$cur") )
            fi ;;
        move|mv)
            COMPREPLY=( $(compgen -W "--to --source --dry-run" -- "$cur") ) ;;
        list|ls)
            COMPREPLY=( $(compgen -W "--source --project --limit" -- "$cur") ) ;;
        hooks)
            COMPREPLY=( $(compgen -W "install uninstall remove status" -- "$cur") ) ;;
        config)
            COMPREPLY=( $(compgen -W "init" -- "$cur") ) ;;
        completion)
            COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") ) ;;
    esac
}

complete -F _agentsync_completions agentsync
`, agentWords, agentWords, agentWords)
}

func zshCompletion(agentWords string) string {
	return fmt.Sprintf(`#compdef agentsync

_agentsync() {
    local -a commands
    commands=(
        'sync:Run a one-shot sync (sessions, skills, memories)'
        'daemon:Run background watcher + periodic sync daemon'
        'serve:Alias for daemon'
        'projects:Configure projects and sync rules via hierarchical TUI picker'
        'pick:Alias for projects'
        'move:Move a session (or linked pair) to another directory'
        'mv:Alias for move'
        'list:List discovered sessions across registered agents'
        'ls:Alias for list'
        'status:Show sync config, counts, hooks, and daemon status'
        'hooks:Install, uninstall, or check Antigravity lifecycle hooks'
        'config:Show or initialize config file'
        'completion:Generate shell completion script (bash, zsh, fish)'
        'version:Print version'
        'help:Show help'
    )

    local -a agents
    agents=(%s)

    _arguments -C \
        '(-c --config)'{-c,--config}'[Config file path]:file:_files' \
        '1:command:->cmd' \
        '*::arg:->args'

    case "$state" in
        cmd)
            _describe -t commands 'agentsync command' commands
            ;;
        args)
            case "${words[1]}" in
                sync)
                    _arguments \
                        '*--rule[Sync rule expression (repeatable)]:rule:("* <-> *" "* -> agy" "claude <-> agy" "all" "none")' \
                        '--from[Source agent(s) (comma-separated or all)]:agent:($agents)' \
                        '--to[Destination agent(s) (comma-separated or all)]:agent:($agents)' \
                        '--bi[Make --from/--to bidirectional]' \
                        '--bidirectional[Make --from/--to bidirectional]' \
                        '(--session)--sessions[Include sessions (combinable with --skills/--memories)]' \
                        '(--sessions)--session[Alias for --sessions]' \
                        '(--skill)--skills[Include skills (combinable with --sessions/--memories)]' \
                        '(--skills)--skill[Alias for --skills]' \
                        '(--memory)--memories[Include memories (combinable with --sessions/--skills)]' \
                        '(--memories)--memory[Alias for --memories]' \
                        '--mode[Skills/memories sync mode]:mode:(copy symlink)' \
                        '--engine[Session sync engine]:engine:(native hooks)' \
                        '--tools[Tool call sync mode]:tools:(native none)' \
                        '--project[Limit sync to a single project directory]:dir:_directories' \
                        '--overwrite-symlinks[Allow copy mode to replace destination symlinks]' \
                        '--force[Recompute and replace synthesized target sessions]' \
                        '--reapply[Alias for --force]' \
                        '--dry-run[Preview actions without writing changes]' \
                        '--verbose[Print every synced item]'
                    ;;
                daemon|serve)
                    _arguments \
                        '*--rule[Sync rule override (repeatable)]:rule:("* <-> *" "* -> agy" "claude <-> agy" "all" "none")' \
                        '--from[Source agent(s)]:agent:($agents)' \
                        '--to[Destination agent(s)]:agent:($agents)' \
                        '--bi[Make --from/--to bidirectional]' \
                        '--bidirectional[Make --from/--to bidirectional]' \
                        '(--session)--sessions[Include sessions]' \
                        '(--sessions)--session[Alias for --sessions]' \
                        '(--skill)--skills[Include skills]' \
                        '(--skills)--skill[Alias for --skills]' \
                        '(--memory)--memories[Include memories]' \
                        '(--memories)--memory[Alias for --memories]' \
                        '--mode[Skills/memories sync mode]:mode:(copy symlink)' \
                        '--engine[Session sync engine]:engine:(native hooks)' \
                        '--tools[Tool call sync mode]:tools:(native none)' \
                        '--interval[Periodic reconcile interval]:duration:(10s 30s 60s 5m)' \
                        '--once[Run a single cycle and exit]'
                    ;;
                projects|pick)
                    _arguments -C \
                        '1:subcommand:(list ls default rule all add remove rm)' \
                        '*::rest:->proj_rest'
                    if [[ "$state" == "proj_rest" ]]; then
                        case "${words[1]}" in
                            add|remove|rm|rule) _directories ;;
                        esac
                    fi
                    ;;
                move|mv)
                    _arguments \
                        '--to[Target project directory]:dir:_directories' \
                        '--source[Source agent]:source:(auto $agents)' \
                        '--dry-run[Preview move without modifying files]' \
                        '1:session-id:'
                    ;;
                list|ls)
                    _arguments \
                        '--source[Filter by agent]:source:($agents)' \
                        '--project[Filter by workspace directory]:dir:_directories' \
                        '--limit[Max sessions to show]:number:'
                    ;;
                hooks)
                    _arguments '1:action:(install uninstall remove status)'
                    ;;
                config)
                    _arguments '1:action:(init)'
                    ;;
                completion)
                    _arguments '1:shell:(bash zsh fish)'
                    ;;
            esac
            ;;
    esac
}

_agentsync "$@"
`, agentWords)
}

func fishCompletion(agents []string) string {
	agentList := strings.Join(append([]string{"all"}, agents...), " ")
	return fmt.Sprintf(`# fish completion for agentsync
complete -c agentsync -f

# Subcommands
complete -c agentsync -n "__fish_use_subcommand" -a sync -d "Run a one-shot sync"
complete -c agentsync -n "__fish_use_subcommand" -a daemon -d "Run background watcher + periodic sync daemon"
complete -c agentsync -n "__fish_use_subcommand" -a serve -d "Alias for daemon"
complete -c agentsync -n "__fish_use_subcommand" -a projects -d "Configure synced projects and rules via TUI"
complete -c agentsync -n "__fish_use_subcommand" -a pick -d "Alias for projects"
complete -c agentsync -n "__fish_use_subcommand" -a move -d "Move a session to another directory"
complete -c agentsync -n "__fish_use_subcommand" -a mv -d "Alias for move"
complete -c agentsync -n "__fish_use_subcommand" -a list -d "List sessions across agents"
complete -c agentsync -n "__fish_use_subcommand" -a ls -d "Alias for list"
complete -c agentsync -n "__fish_use_subcommand" -a status -d "Show config, counts, hooks, and daemon status"
complete -c agentsync -n "__fish_use_subcommand" -a hooks -d "Manage Antigravity lifecycle hooks"
complete -c agentsync -n "__fish_use_subcommand" -a config -d "Show or initialize config"
complete -c agentsync -n "__fish_use_subcommand" -a completion -d "Generate shell completion script"
complete -c agentsync -n "__fish_use_subcommand" -a version -d "Print version"

# sync flags
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l rule -r -d "Sync rule expression (repeatable)"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l from -r -a "%s" -d "Source agent(s)"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l to -r -a "%s" -d "Destination agent(s)"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l bi -d "Make --from/--to bidirectional"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l bidirectional -d "Make --from/--to bidirectional"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l sessions -d "Include sessions"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l session -d "Include sessions"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l skills -d "Include skills"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l skill -d "Include skills"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l memories -d "Include memories"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l memory -d "Include memories"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l mode -r -a "copy symlink" -d "Skills/memories sync mode"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l engine -r -a "native hooks" -d "Session sync engine"
complete -c agentsync -n "__fish_seen_subcommand_from sync daemon serve" -l tools -r -a "native none" -d "Tool call sync mode"
complete -c agentsync -n "__fish_seen_subcommand_from sync" -l project -r -a "(__fish_complete_directories)" -d "Single project directory"
complete -c agentsync -n "__fish_seen_subcommand_from sync" -l overwrite-symlinks -d "Allow copy mode to replace symlinks"
complete -c agentsync -n "__fish_seen_subcommand_from sync" -l force -d "Recompute and replace synthesized target sessions"
complete -c agentsync -n "__fish_seen_subcommand_from sync" -l reapply -d "Alias for --force"
complete -c agentsync -n "__fish_seen_subcommand_from sync" -l dry-run -d "Preview actions"
complete -c agentsync -n "__fish_seen_subcommand_from sync" -l verbose -d "Print every synced item"
complete -c agentsync -n "__fish_seen_subcommand_from daemon serve" -l interval -r -d "Reconcile interval"
complete -c agentsync -n "__fish_seen_subcommand_from daemon serve" -l once -d "Run once and exit"

# projects subcommands
complete -c agentsync -n "__fish_seen_subcommand_from projects pick" -a "list ls default rule all add remove rm"

# move flags
complete -c agentsync -n "__fish_seen_subcommand_from move mv" -l to -r -a "(__fish_complete_directories)" -d "Target directory"
complete -c agentsync -n "__fish_seen_subcommand_from move mv" -l source -r -a "auto %s" -d "Source agent"
complete -c agentsync -n "__fish_seen_subcommand_from move mv" -l dry-run -d "Preview move"

# list flags
complete -c agentsync -n "__fish_seen_subcommand_from list ls" -l source -r -a "%s" -d "Filter by agent"
complete -c agentsync -n "__fish_seen_subcommand_from list ls" -l project -r -a "(__fish_complete_directories)" -d "Filter by workspace"
complete -c agentsync -n "__fish_seen_subcommand_from list ls" -l limit -r -d "Max sessions"

# hooks / config / completion
complete -c agentsync -n "__fish_seen_subcommand_from hooks" -a "install uninstall remove status"
complete -c agentsync -n "__fish_seen_subcommand_from config" -a "init"
complete -c agentsync -n "__fish_seen_subcommand_from completion" -a "bash zsh fish"
`, agentList, agentList, agentList, agentList)
}
