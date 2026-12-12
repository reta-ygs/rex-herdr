{
  description = "Rex and herdr-core (hc) integration CLI and Lua module";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";
  };

  outputs =
    {
      self,
      nixpkgs,
    }:
    let
      supportedSystems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems =
        f:
        nixpkgs.lib.genAttrs supportedSystems (
          system:
          f {
            inherit system;
            pkgs = nixpkgs.legacyPackages.${system};
          }
        );
    in
    {
      packages = forAllSystems (
        { pkgs, ... }:
        let
          rex-herdr = pkgs.buildGoModule {
            pname = "rex-herdr";
            version = "0.1.0";
            src = self;
            vendorHash = null;
            subPackages = [ "cmd/hc-rex" ];
            nativeCheckInputs = [ pkgs.git ];
            checkPhase = ''
              runHook preCheck
              go test -v ./...
              runHook postCheck
            '';
            ldflags = [
              "-s"
              "-w"
              "-X main.version=0.1.0"
            ];
            postInstall = ''
              ln -s hc-rex "$out/bin/hc-rex-attach"
              ln -s hc-rex "$out/bin/hc-rex-watch"
              ln -s hc-rex "$out/bin/hc-rex-sync"
              install -Dm644 lua/rex_herdr.lua "$out/share/rex/rex_herdr.lua"
            '';
            meta = with pkgs.lib; {
              description = "Rex and herdr-core (hc) integration CLI and Lua module";
              homepage = "https://github.com/reta-ygs/rex-herdr";
              license = licenses.mit;
              platforms = platforms.unix;
              mainProgram = "hc-rex";
            };
          };
        in
        {
          default = rex-herdr;
          inherit rex-herdr;
        }
      );

      checks = forAllSystems (
        { pkgs, system }:
        {
          default = self.packages.${system}.default;
          formatting =
            pkgs.runCommand "check-formatting"
              {
                nativeBuildInputs = [
                  pkgs.go
                  pkgs.nixfmt
                ];
              }
              ''
                nixfmt --check ${self}/flake.nix
                unformatted=$(gofmt -l ${self})
                if [ -n "$unformatted" ]; then
                  printf 'Unformatted Go files:\n%s\n' "$unformatted" >&2
                  exit 1
                fi
                touch "$out"
              '';
        }
      );

      devShells = forAllSystems (
        { pkgs, ... }:
        {
          default = pkgs.mkShell {
            packages = [
              pkgs.go
              pkgs.git
              pkgs.nixfmt
            ];
          };
        }
      );

      formatter = forAllSystems ({ pkgs, ... }: pkgs.nixfmt);
    };
}
