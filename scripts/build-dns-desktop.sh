#!/usr/bin/env bash
# Monta o app desktop do BuscaLogo DNS: o MESMO shell Neutralino do Agent completo
# (desktop/buscalogo-desktop), com outro applicationId/título e o daemon buscalogo-dnsd.
# Saída: dist/buscalogo-dns/  (buscalogo-dns, buscalogo-dnsd, resources.neu, launch.sh)
# Requer: neu (npm i -g @neutralinojs/neu) e o binário ./buscalogo-dns (make build-dns).
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SRC="$ROOT/desktop/buscalogo-desktop"
VERSION="${VERSION:-$(tr -d ' \n' < "$ROOT/VERSION" 2>/dev/null || echo 0.0.0)}"
DAEMON="${DAEMON:-$ROOT/buscalogo-dns}"
ARCH="${ARCH:-x64}"
STAGE="$ROOT/dist/.buscalogo-dns-desktop-build"
OUT="$ROOT/dist/buscalogo-dns"

command -v neu >/dev/null || { echo ">> Erro: neu CLI não encontrado (npm i -g @neutralinojs/neu)" >&2; exit 1; }
[[ -x "$DAEMON" ]] || { echo ">> Erro: daemon ausente em $DAEMON (rode: make build-dns)" >&2; exit 1; }
[[ -f "$SRC/resources/js/neutralino.js" && -f "$SRC/bin/neutralino-linux_$ARCH" ]] || {
  echo ">> Erro: Neutralino ausente em $SRC (rode: make desktop-neutralino)" >&2; exit 1; }

echo "→ staging $STAGE"
rm -rf "$STAGE" "$OUT"
mkdir -p "$STAGE" "$OUT"
cp -R "$SRC/resources" "$SRC/bin" "$STAGE/"

# Mesmo config do Agent, trocando só identidade, título e tamanho da janela (painel menor).
python3 - "$SRC/neutralino.config.json" "$STAGE/neutralino.config.json" "$VERSION" <<'PY'
import json, sys
src, dst, version = sys.argv[1:4]
cfg = json.load(open(src))
cfg["applicationId"] = "com.buscalogo.dns.desktop"
cfg["version"] = version
win = cfg["modes"]["window"]
win.update({"title": "BuscaLogo DNS", "width": 960, "height": 680, "minWidth": 720, "minHeight": 520})
# Nasce escondida: o main.js mostra a janela, exceto no início automático (--autostart).
win["hidden"] = True
cfg["cli"]["binaryName"] = "buscalogo-dns"
json.dump(cfg, open(dst, "w"), indent=2, ensure_ascii=False)
PY

echo "→ neu build"
(cd "$STAGE" && neu build --release >/dev/null)

cp -f "$STAGE/dist/buscalogo-dns/buscalogo-dns-linux_$ARCH" "$OUT/buscalogo-dns"
cp -f "$STAGE/dist/buscalogo-dns/resources.neu" "$OUT/"
cp -f "$DAEMON" "$OUT/buscalogo-dnsd"
cp -f "$SRC/resources/icons/systrayIcon.png" "$OUT/trayIcon.png"
cat > "$OUT/launch.sh" <<'SH'
#!/bin/sh
# AppIndicator no GNOME/Wayland precisa de X11 para exibir o ícone na bandeja.
export GDK_BACKEND=x11
cd "$(dirname "$(readlink -f "$0")")" && exec ./buscalogo-dns "$@"
SH
chmod 755 "$OUT/buscalogo-dns" "$OUT/buscalogo-dnsd" "$OUT/launch.sh"
rm -rf "$STAGE"
echo "→ $OUT"
ls -lh "$OUT"
