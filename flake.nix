{
  description = "Cathedral — lightweight AI agent harness (Flick/Go core + Vue 3 ADE)";

  inputs = {
    flick.url = "git+file:///home/chaos/gits/flick-lang";
    nixpkgs.follows = "flick/nixpkgs";
  };

  outputs =
    {
      self,
      nixpkgs,
      flick,
    }:
    let
      lib = nixpkgs.lib;
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
      ];
      forAllSystems = lib.genAttrs systems;
      pkgsFor = system: import nixpkgs { inherit system; };
    in
    {
      devShells = forAllSystems (
        system:
        let
          pkgs = pkgsFor system;
          flickPkg = flick.packages.${system}.flick;
        in
        {
          default = pkgs.mkShell {
            name = "cathedral-dev";

            packages =
              with pkgs;
              [
                flickPkg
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

            env = {
              FLICK_STD_PATH = "${flick}/packages/std";
              FLICK_BACKENDS_PATH = "${flick}/backends";
            };

            shellHook = ''
              echo "cathedral dev shell:"
              echo "  flick: $(flick --version 2>/dev/null || echo 'available')"
              echo "  go:    $(go version)"
              echo "  node:  $(node --version), pnpm $(pnpm --version)"
              echo "  FLICK_STD_PATH=$FLICK_STD_PATH"
            '';
          };
        }
      );

      formatter = forAllSystems (system: (pkgsFor system).nixfmt);
    };
}
