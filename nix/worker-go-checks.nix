{ pkgs }:

pkgs.lib.optionals pkgs.stdenv.hostPlatform.isLinux [
  pkgs.go_1_26
  pkgs.coreutils
  pkgs.procps
]
