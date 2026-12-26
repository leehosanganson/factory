# The dashboard's built files. Caddy serves them on a server, and package.nix
# embeds them. importNpmLock takes every package's hash from package-lock.json,
# so a dependency update needs no change here.
{
  lib,
  buildNpmPackage,
  importNpmLock,
  nodejs_24,
}:

buildNpmPackage {
  name = "factory-dashboard";

  src = lib.fileset.toSource {
    root = ../frontend;
    fileset = lib.fileset.unions [
      ../frontend/package.json
      ../frontend/package-lock.json
      ../frontend/index.html
      ../frontend/tsconfig.json
      ../frontend/vite.config.ts
      ../frontend/dev-server.mjs
      ../frontend/public
      ../frontend/src
    ];
  };

  nodejs = nodejs_24;
  npmDeps = importNpmLock { npmRoot = ../frontend; };
  npmConfigHook = importNpmLock.npmConfigHook;

  env.FACTORY_ASSET_OUT_DIR = placeholder "out";
  # The build writes straight to $out.
  dontNpmInstall = true;

  meta.license = lib.licenses.mit;
}
