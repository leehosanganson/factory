{
  description = "Factory: the factory CLI and service modules for servers and standalone HTTP Workers";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    # Used only by the darwin module evaluation check; consumers can make it
    # follow their own nix-darwin input.
    nix-darwin = {
      url = "github:nix-darwin/nix-darwin";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    {
      self,
      nixpkgs,
      nix-darwin,
    }:
    let
      inherit (nixpkgs) lib;
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
        # nixos-unstable dropped x86_64-darwin in 26.11; see docs/reference/nix-worker.md.
      ];
      forAllSystems = f: lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      version = self.shortRev or self.dirtyShortRev or "dev";
      # go.mod requires Go 1.26.12; nixpkgs' default go may be newer or older.
      factoryFor =
        pkgs:
        pkgs.callPackage ./nix/package.nix {
          buildGoModule = pkgs.buildGoModule.override { go = pkgs.go_1_26; };
          inherit version;
        };
    in
    {
      packages = forAllSystems (pkgs: rec {
        factory = factoryFor pkgs;
        dashboard = factory.passthru.dashboard;
        graphify = pkgs.writeShellApplication {
          name = "graphify";
          runtimeInputs = [ pkgs.ripgrep ];
          runtimeEnv = {
            GRAPHIFY_BACKEND = "none";
            GRAPHIFY_QUERY_LOG_DISABLE = "1";
            GRAPHIFY_OUT = "bin/code-map";
          };
          text = ''exec ${lib.getExe pkgs.graphify} "$@"'';
        };
        default = factory;
      });

      # Go has the version of CI: another one formats some files differently.
      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            self.packages.${pkgs.stdenv.hostPlatform.system}.graphify
            pkgs.go_1_26
            pkgs.gopls
            pkgs.jq
            pkgs.nodejs_24
            pkgs.pnpm
            pkgs.ripgrep
          ];
        };
      });

      overlays.default = final: _prev: { factory = factoryFor final; };

      nixosModules = rec {
        factory-server = import ./nix/server.nix { inherit self; };
        factory-worker = import ./nix/nixos-module.nix { inherit self; };
        default = factory-worker;
      };

      darwinModules = rec {
        factory-worker = import ./nix/darwin-module.nix { inherit self; };
        default = factory-worker;
      };

      checks = lib.genAttrs [ "x86_64-linux" "aarch64-linux" ] (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          factory = self.packages.${system}.factory;
          factory-worker = import ./nix/tests/nixos-worker.nix { inherit self pkgs; };
          worker-go-checks = import ./nix/tests/worker-go-checks.nix { inherit self pkgs; };
          factory-server = import ./nix/tests/nixos-server.nix { inherit self pkgs; };
          factory-remote-worker = import ./nix/tests/nixos-remote-worker.nix { inherit self pkgs; };
          module-eval = import ./nix/tests/module-eval.nix { inherit self pkgs nix-darwin; };
        }
      );

      formatter = forAllSystems (pkgs: pkgs.nixfmt-tree);
    };
}
