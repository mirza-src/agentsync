# Home Manager module for agentsync.
#
#   programs.agentsync.enable        CLI package
#   programs.agentsync.manageConfig  manage ~/.config/agentsync/config.json via Nix (default false so TUI picker can edit it)
#   programs.agentsync.hooks.enable  declaratively manage ~/.gemini/config/hooks.json (default true)
#   programs.agentsync.daemon.enable background sync daemon (systemd on Linux, launchd on macOS)
self:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib)
    mkEnableOption
    mkIf
    mkOption
    types
    ;
  cfg = config.programs.agentsync;
  json = pkgs.formats.json { };
  exe = lib.getExe cfg.package;
in
{
  options.programs.agentsync = {
    enable = mkEnableOption "agentsync, bidirectional sync between Claude Code and Antigravity";

    package = mkOption {
      type = types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      description = "The agentsync package.";
    };

    manageConfig = mkOption {
      type = types.bool;
      default = false;
      description = ''
        Whether Home Manager should manage ~/.config/agentsync/config.json as a
        read-only Nix symlink. Defaults to false so `agentsync projects` can edit
        the config file interactively.
      '';
    };

    settings = mkOption {
      inherit (json) type;
      default = { };
      example = {
        defaultRules = [ "* -> agy" ];
        allProjects = true;
        projects = [
          {
            path = "/home/me/src/work";
            rules = [ "claude <-> agy" ];
          }
        ];
        syncSessions = true;
        syncSkills = true;
        syncMemories = true;
        assetMode = "copy";
        sessionEngine = "native";
        toolMode = "native";
        preserveSymlinks = true;
        intervalSeconds = 30;
      };
      description = ''
        agentsync's config.json (used when manageConfig = true; see
        internal/config/config.go for every field and its default).
      '';
    };

    hooks = {
      enable = mkOption {
        type = types.bool;
        default = true;
        description = "Declaratively manage ~/.gemini/config/hooks.json with agentsync lifecycle hooks.";
      };
      extraHooks = mkOption {
        inherit (json) type;
        default = { };
        description = "Additional named hook groups merged into ~/.gemini/config/hooks.json.";
      };
    };

    daemon = {
      enable = mkEnableOption "the agentsync background sync daemon";
      extraPath = mkOption {
        type = types.listOf types.str;
        default = [
          "${config.home.profileDirectory}/bin"
          "/run/current-system/sw/bin"
          "/run/wrappers/bin"
        ];
        description = "Extra PATH entries for the daemon service.";
      };
    };
  };

  config = mkIf cfg.enable (
    lib.mkMerge [
      {
        home.packages = [ cfg.package ];
      }

      (mkIf cfg.manageConfig {
        xdg.configFile."agentsync/config.json".source = json.generate "agentsync-config.json" cfg.settings;
      })

      (mkIf cfg.hooks.enable {
        home.file.".gemini/config/hooks.json".source = json.generate "agy-hooks.json" (
          cfg.hooks.extraHooks
          // {
            agentsync = {
              enabled = true;
              SessionStart = [
                {
                  type = "command";
                  command = "${exe} hook session-start";
                  timeout = 15;
                }
              ];
              PreInvocation = [
                {
                  type = "command";
                  command = "${exe} hook pre-invocation";
                  timeout = 15;
                }
              ];
              Stop = [
                {
                  type = "command";
                  command = "${exe} hook stop";
                  timeout = 20;
                }
              ];
            };
          }
        );
      })

      (mkIf (cfg.daemon.enable && pkgs.stdenv.hostPlatform.isLinux) {
        systemd.user.services.agentsync = {
          Unit = {
            Description = "agentsync bidirectional agent session sync daemon";
            After = [ "graphical-session.target" ];
          };
          Service = {
            ExecStart = "${exe} daemon";
            Restart = "on-failure";
            RestartSec = 15;
            Nice = 10;
            Environment = [
              "PATH=${lib.concatStringsSep ":" cfg.daemon.extraPath}"
            ];
          };
          Install.WantedBy = [ "graphical-session.target" ];
        };
      })

      (mkIf (cfg.daemon.enable && pkgs.stdenv.hostPlatform.isDarwin) {
        launchd.agents.agentsync = {
          enable = true;
          config = {
            ProgramArguments = [
              exe
              "daemon"
            ];
            RunAtLoad = true;
            KeepAlive = true;
            ProcessType = "Background";
            LowPriorityIO = true;
            Nice = 10;
            EnvironmentVariables.PATH = lib.concatStringsSep ":" cfg.daemon.extraPath;
            StandardOutPath = "${config.home.homeDirectory}/Library/Logs/agentsync.log";
            StandardErrorPath = "${config.home.homeDirectory}/Library/Logs/agentsync.log";
          };
        };
      })
    ]
  );
}
