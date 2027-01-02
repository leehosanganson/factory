# The dashboard's built files. Caddy serves them on a server, and package.nix
# embeds them.
{
  lib,
  stdenvNoCC,
  fetchPnpmDeps,
  nodejs_24,
  pnpm,
  pnpmBuildHook,
  pnpmConfigHook,
}:

stdenvNoCC.mkDerivation (finalAttrs: {
  pname = "factory-dashboard";
  version = "0";

  src = lib.fileset.toSource {
    root = ../frontend;
    fileset = lib.fileset.unions [
      ../frontend/package.json
      ../frontend/pnpm-lock.yaml
      ../frontend/pnpm-workspace.yaml
      ../frontend/index.html
      ../frontend/tsconfig.json
      ../frontend/vite.config.ts
      ../frontend/dev-server.mjs
      ../frontend/public
      ../frontend/src
    ];
  };

  nativeBuildInputs = [
    nodejs_24
    pnpm
    pnpmBuildHook
    pnpmConfigHook
  ];

  pnpmDeps = fetchPnpmDeps {
    inherit (finalAttrs) pname;
    # Only these files, so that a change to a screen downloads nothing again.
    src = lib.fileset.toSource {
      root = ../frontend;
      fileset = lib.fileset.unions [
        ../frontend/package.json
        ../frontend/pnpm-lock.yaml
        ../frontend/pnpm-workspace.yaml
      ];
    };
    fetcherVersion = 5;
    # Update when frontend/pnpm-lock.yaml changes: set it to lib.fakeHash, run
    # `nix build .#factory`, and copy the hash from the error.
    hash = "sha256-XHT2CrGOkOinTB4Mv2X7ehGKZ+HA0g5p4X/oMdabE7k=";
  };

  # The build writes straight to $out.
  env.FACTORY_ASSET_OUT_DIR = placeholder "out";
  dontInstall = true;

  meta.license = lib.licenses.mit;
})
