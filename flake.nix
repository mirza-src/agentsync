{
  description = "agentsync: bidirectional sync for Claude Code and Antigravity sessions, skills, and memories";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (pkgs: rec {
        agentsync = pkgs.buildGoModule {
          pname = "agentsync";
          version = self.shortRev or self.dirtyShortRev or "dev";
          src = self;
          subPackages = [ "cmd/agentsync" ];
          vendorHash = "sha256-+J+2edwWrxu+dfs0+GkZW8QBgxPoWtEg2Vo3W4KQwm4=";
          env.CGO_ENABLED = 0;
          nativeBuildInputs = [ pkgs.installShellFiles ];
          ldflags = [
            "-s"
            "-w"
            "-X main.version=${self.shortRev or "dev"}"
          ];
          postInstall = nixpkgs.lib.optionalString (pkgs.stdenv.buildPlatform.canExecute pkgs.stdenv.hostPlatform) ''
            installShellCompletion --cmd agentsync \
              --bash <($out/bin/agentsync completion bash) \
              --zsh <($out/bin/agentsync completion zsh) \
              --fish <($out/bin/agentsync completion fish)
          '';
          meta.mainProgram = "agentsync";
        };
        default = agentsync;
      });

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            sqlite
          ];
        };
      });

      homeManagerModules.default = import ./nix/home-manager.nix self;
    };
}
