{ pkgs, ... }:
{
  languages.go.enable = true;

  packages = with pkgs; [
    gopls
    sqlite
  ];

  scripts.build.exec = "CGO_ENABLED=0 go build -o agentsync ./cmd/agentsync";
  scripts.test.exec = "go test ./...";
}
