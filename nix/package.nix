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
      ../workers
    ];
  };

  # The hash covers what go.mod and go.sum name, not only the packages that the code
  # imports today. A new import alone would otherwise make it stale without a check.
  proxyVendor = true;

  # Update when go.mod or go.sum changes: set it to lib.fakeHash, run
  # `nix build .#factory`, and copy the hash from the error.
  vendorHash = "sha256-fhSONwEHZfKsorqJIyfb8rvvi3TkpRPnr9+SWA1R41s=";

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
