#!/usr/bin/env bash
# Gera o instalador do BuscaLogo DNS para Windows amd64 (cliente leve), a partir do Linux.
#   make dns-windows   → dist/BuscaLogoDNS-<versão>-setup.exe
# Requer: go, makensis (pacote nsis), x86_64-w64-mingw32-windres (binutils-mingw-w64) e ImageMagick.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
VERSION="${VERSION:-$(tr -d ' \n' < VERSION)}"
LDFLAGS="${LDFLAGS:-}"
YGG_VERSION="${YGG_VERSION:-0.5.14}"
MAKENSIS="${MAKENSIS:-makensis}"
PACK=packaging/dns-windows
OUT=dist/buscalogo-dns-windows
SETUP="dist/BuscaLogoDNS-${VERSION}-setup.exe"
SYSO=cmd/dns/rsrc_windows_amd64.syso

for t in go "$MAKENSIS" x86_64-w64-mingw32-windres convert; do
  command -v "$t" >/dev/null || { echo ">> ERRO: falta $t" >&2; exit 1; }
done

rm -rf "$OUT"
mkdir -p "$OUT/stage"
trap 'rm -f "$SYSO"' EXIT

# Ícone, manifesto e versão dentro do .exe.
convert assets/icons/logo.png -gravity center -background none \
  -define icon:auto-resize=256,64,48,32,16 "$OUT/app.ico"
cp "$PACK/app.manifest" "$PACK/installer.nsi" "$OUT/"
sed -e "s/@VERC@/${VERSION//./,}/g" -e "s/@VER@/${VERSION}/g" "$PACK/buscalogo-dns.rc.in" > "$OUT/buscalogo-dns.rc"
(cd "$OUT" && x86_64-w64-mingw32-windres -c 65001 -O coff buscalogo-dns.rc rsrc.syso)
mv "$OUT/rsrc.syso" "$SYSO"

echo ">> buscalogo-dns.exe ${VERSION}"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags registry,dnslite -trimpath \
  -ldflags "-s -w -H=windowsgui ${LDFLAGS}" -o "$OUT/stage/buscalogo-dns.exe" ./cmd/dns

# Yggdrasil próprio, sem símbolos de depuração.
CACHE="dist/cache/yggdrasil-${YGG_VERSION}-windows-amd64.exe"
if [[ ! -s "$CACHE" ]]; then
  echo ">> yggdrasil.exe ${YGG_VERSION}"
  mkdir -p dist/cache
  TMP="$(mktemp -d)"
  (
    cd "$TMP"
    go mod init yggbuild >/dev/null 2>&1
    go get "github.com/yggdrasil-network/yggdrasil-go/cmd/yggdrasil@v${YGG_VERSION}" >/dev/null
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X github.com/yggdrasil-network/yggdrasil-go/src/version.buildVersion=${YGG_VERSION}" \
      -o "$ROOT/$CACHE" github.com/yggdrasil-network/yggdrasil-go/cmd/yggdrasil
  )
  rm -rf "$TMP"
fi
cp "$CACHE" "$OUT/stage/yggdrasil.exe"

[[ -s assets/windows/wintun.dll ]] || ./scripts/fetch-windows-assets.sh
cp assets/windows/wintun.dll "$OUT/stage/"

"$MAKENSIS" -V2 -INPUTCHARSET UTF8 -DVERSION="$VERSION" -DOUTFILE="$ROOT/$SETUP" "$OUT/installer.nsi"
echo ">> conteúdo:"; du -h "$OUT"/stage/*
echo ">> $(du -h "$SETUP")"
