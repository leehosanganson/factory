{ self, pkgs }:

let
  inherit (pkgs) lib;
  factory = self.packages.${pkgs.stdenv.hostPlatform.system}.factory;
  common = import ../common.nix { inherit lib pkgs; };
  packages = import ../worker-go-checks.nix { inherit pkgs; };
  workerPath =
    extraPackages:
    lib.makeBinPath (common.workerPath {
      inherit extraPackages;
      settings = {
        sandbox = null;
        host_sandbox.enabled = true;
      };
    });
  owner = pkgs.writeShellScriptBin "ps" "echo owner";
in
pkgs.runCommand "worker-go-checks" { } ''
  cp -r ${factory.src} source
  chmod -R u+w source
  cd source
  (
    export PATH=${workerPath [ ]}
    test -z "$(command -v go)"
    test -z "$(command -v ps)"
    export PATH=${workerPath ([ owner ] ++ packages)}
    test "$(ps)" = owner
    export PATH=${workerPath packages}
    export HOME=$TMPDIR CGO_ENABLED=0 GOPROXY=file://${factory.goModules} GOSUMDB=off GOFLAGS=-buildvcs=false
    command -v ps
    test "$(command -v ps)" = ${pkgs.procps}/bin/ps
    go test -count=1 -v ./internal/workflow -run '^TestRunner(BoundsProtocolCaptureAndPreservesFirstNonemptyLine|DrainsProcessOutputAfterSharedCaptureLimit)$'
  )
  touch "$out"
''
