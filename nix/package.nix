# The factory CLI, built like the release images: pure Go (CGO_ENABLED=0),
# trimmed paths, and the version stamped into main.version. The dashboard
# assets are committed under internal/web/assets and embedded by go:embed,
# so no frontend build runs here.
{
  lib,
  buildGoModule,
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
  vendorHash = "sha256-GJ57ao09dzOr+SjrZR/seVbsWILhhyLZKk5wkiBGW1c=";

  subPackages = [ "cmd/factory" ];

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
