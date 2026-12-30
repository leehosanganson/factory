# The factory CLI, built like the release images: pure Go (CGO_ENABLED=0),
# trimmed paths, and the version stamped into main.version. It embeds the
# dashboard that dashboard.nix builds.
{
  lib,
  buildGoModule,
  callPackage,
  dashboard ? callPackage ./dashboard.nix { },
  version ? "dev",
}:

buildGoModule {
  pname = "factory";
  inherit version;

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../go.sum
      ../compose.go
      ../docker-compose.yaml
      ../docker-compose.sandbox.yaml
      ../docker-compose.public.yaml
      ../cmd
      ../internal
    ];
  };

  # Update when go.mod or go.sum changes: set it to lib.fakeHash, run
  # `nix build .#factory`, and copy the hash from the error.
  vendorHash = "sha256-pr7tm7CeenE3v1/qnaiTTnxGIQZi3poyDbABkHZ7V3Q=";

  subPackages = [ "cmd/factory" ];

  preBuild = ''
    cp -r --no-preserve=mode ${dashboard}/. internal/web/assets/
  '';
  # The Go modules are the same without the dashboard.
  overrideModAttrs = _: { preBuild = ""; };
  passthru = { inherit dashboard; };
  # Stops the build when the dashboard is missing.
  tags = [ "dashboard" ];

  env.CGO_ENABLED = "0";
  flags = [ "-trimpath" ];
  ldflags = [
    "-s"
    "-w"
    "-X main.version=${version}"
  ];

  # The Go tests need git, Docker and writable home directories; CI runs them
  # with `make test`.
  doCheck = false;

  meta = {
    description = "Hand work to AI coding agents and get back results you can check";
    homepage = "https://github.com/leehosanganson/factory";
    license = lib.licenses.mit;
    mainProgram = "factory";
    platforms = lib.platforms.linux ++ lib.platforms.darwin;
  };
}
