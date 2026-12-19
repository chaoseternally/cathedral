{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
}:
let
  version = "0.4.0";

  sources = {
    x86_64-linux = {
      target = "x86_64-unknown-linux-gnu";
      hash = "sha256-v2KgZpzZlW6/ebPlhFj9t+gO8iEH0q7jDVZuXFNwN6Y=";
    };
    aarch64-linux = {
      target = "aarch64-unknown-linux-gnu";
      hash = "sha256-YORiy4zOnMmfNgCJh3xjUG3zz4jtxyyHWXf8wv7WaWM=";
    };
    aarch64-darwin = {
      target = "aarch64-apple-darwin";
      hash = "sha256-hPZ2eb2wvNSXwkHUDyU9YOf6l3piXzceBymq7IDykCs=";
    };
    x86_64-darwin = {
      target = "x86_64-apple-darwin";
      hash = "sha256-pdTLcSmPhMVjAlx3gRLZIqcdZqBO8SeCbo6oBmNRMzQ=";
    };
  };

  source =
    sources.${stdenv.hostPlatform.system}
      or (throw "Unsupported system for flick: ${stdenv.hostPlatform.system}");
in
stdenv.mkDerivation {
  pname = "flick";
  inherit version;

  src = fetchurl {
    url = "https://github.com/bondiano/flick-lang/releases/download/v${version}/flick-${source.target}.tar.gz";
    inherit (source) hash;
  };

  sourceRoot = ".";

  nativeBuildInputs = lib.optionals stdenv.hostPlatform.isLinux [
    autoPatchelfHook
  ];

  buildInputs = lib.optionals stdenv.hostPlatform.isLinux [
    stdenv.cc.cc.lib
  ];

  dontConfigure = true;
  dontBuild = true;
  dontStrip = true;

  installPhase = ''
    runHook preInstall

    install -Dm755 flick "$out/bin/flick"
    if [ -f flick-vm ]; then
      install -Dm755 flick-vm "$out/bin/flick-vm"
    fi
    if [ -d seed ]; then
      mkdir -p "$out/share/flick"
      cp -R seed "$out/share/flick/seed"
    fi

    runHook postInstall
  '';

  doInstallCheck = true;

  installCheckPhase = ''
    runHook preInstallCheck

    "$out/bin/flick" --version | grep -Fq "flick ${version}"
    if [ -x "$out/bin/flick-vm" ]; then
      "$out/bin/flick-vm" --version | grep -Fq "flick-vm ${version}"
    fi

    runHook postInstallCheck
  '';

  meta = {
    description = "Flick programming language compiler and runtime";
    homepage = "https://flick-lang.dev";
    platforms = builtins.attrNames sources;
    mainProgram = "flick";
  };
}
