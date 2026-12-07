# Home Manager module for agentsync.
#
#   programs.agentsync.enable        CLI and config file
#   programs.agentsync.daemon.enable background sync daemon (systemd user service)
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

    settings = mkOption {
      inherit (json) type;
      default = { };
      example = {
        direction = "both";
        allProjects = true;
        projects = [ ];
        syncSessions = true;
        syncSkills = true;
        syncMemories = true;
        assetMode = "copy";
        sessionEngine = "native";
        intervalSeconds = 30;
      };
      description = ''
        agentsync's config.json (see internal/config/config.go for every
        field and its default).
      '';
    };

    daemon = {
      enable = mkEnableOption "the agentsync background sync daemon";
      host = mkOption {
        type = types.nullOr types.str;
        default = null;
        example = "legion";
        description = "Only start the daemon on this hostname.";
      };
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
        xdg.configFile."agentsync/config.json".source = json.generate "agentsync-config.json" cfg.settings;
      }

      (mkIf cfg.daemon.enable {
        systemd.user.services.agentsync = {
          Unit = {
            Description = "agentsync bidirectional agent session sync daemon";
            After = [ "graphical-session.target" ];
          }
          // lib.optionalAttrs (cfg.daemon.host != null) {
            ConditionHost = cfg.daemon.host;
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
    ]
  );
}
