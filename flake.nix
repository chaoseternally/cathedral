{
  description = "Cathedral — lightweight AI agent harness (Flick/Go core + Vue 3 ADE)";

  inputs = {
    flick.url = "github:bondiano/flick-lang";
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

      # The pinned Flick is built from the `main` input, not the released
      # binary: release 0.3.0 lacks main-only std (e.g.
      # `Http.ServerResponse.websocket`) and panics against main std.
      # Upstream's package runs its full test suite in the build
      # (`doCheck`); Cathedral only needs the compiler, so skip it.
      # `debug` trades a faster build for a slower compiler.
      flickVariants =
        system:
        let
          release = flick.packages.${system}.flick.overrideAttrs (_: {
            doCheck = false;
          });
        in
        {
          inherit release;
          debug = release.overrideAttrs (_: {
            cargoBuildType = "debug";
          });
        };

      mkDevShell =
        pkgs: flickPkg:
        pkgs.mkShell {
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
    in
    {
      packages = forAllSystems (
        system:
        let
          variants = flickVariants system;
        in
        {
          flick = variants.release;
          flick-debug = variants.debug;
          default = variants.release;
        }
      );

      devShells = forAllSystems (
        system:
        let
          pkgs = pkgsFor system;
          variants = flickVariants system;
        in
        {
          default = mkDevShell pkgs variants.release;
          debug = mkDevShell pkgs variants.debug;
        }
      );

      formatter = forAllSystems (system: (pkgsFor system).nixfmt);
    };
}
