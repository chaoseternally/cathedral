{
  description = "Cathedral — lightweight AI agent harness (Flick/Go core + Vue 3 ADE)";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs =
    {
      self,
      nixpkgs,
    }:
    let
      lib = nixpkgs.lib;
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
        "x86_64-darwin"
      ];
      forAllSystems = lib.genAttrs systems;
      pkgsFor = system: import nixpkgs { inherit system; };
      flickFor = system: (pkgsFor system).callPackage ./nix/flick.nix { };
    in
    {
      packages = forAllSystems (
        system:
        let
          flick = flickFor system;
        in
        {
          inherit flick;
          default = flick;
        }
      );

      devShells = forAllSystems (
        system:
        let
          pkgs = pkgsFor system;
          flick = flickFor system;
        in
        {
          default = pkgs.mkShell {
            name = "cathedral-dev";

            packages =
              with pkgs;
              [
                flick
                go
                nodejs_24
                pnpm
                sqlite
                just
                jq
                curl
                hurl
              ]
              ++ lib.optionals stdenv.hostPlatform.isLinux [
                bubblewrap
              ];

            shellHook = ''
              echo "cathedral dev shell:"
              echo "  flick: $(flick --version 2>/dev/null || echo 'available')"
              echo "  go:    $(go version)"
              echo "  node:  $(node --version), pnpm $(pnpm --version)"
            '';
          };
        }
      );

      formatter = forAllSystems (system: (pkgsFor system).nixfmt);
    };
}
