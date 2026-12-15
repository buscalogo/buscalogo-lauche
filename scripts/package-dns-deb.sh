#!/usr/bin/env bash
# Empacota buscalogo-dns_VERSION_amd64.deb: app desktop (Neutralino) + serviço systemd.
# Requer dist/buscalogo-dns/ pronto (make desktop-dns-build).
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PKG_DIR="$ROOT/packaging/dns"
APP_DIR="$ROOT/dist/buscalogo-dns"
VERSION="${VERSION:-$(tr -d ' \n' < "$ROOT/VERSION" 2>/dev/null || echo 0.0.0)}"
STAGE="$ROOT/dist/deb-dns-amd64"
OUT_DEB="$ROOT/dist/buscalogo-dns_${VERSION}_amd64.deb"

for f in buscalogo-dns buscalogo-dnsd resources.neu launch.sh trayIcon.png; do
  [[ -f "$APP_DIR/$f" ]] || { echo "falta $APP_DIR/$f — rode: make desktop-dns-build" >&2; exit 1; }
done

echo "→ staging $STAGE"
rm -rf "$STAGE"
mkdir -p "$STAGE/DEBIAN" "$STAGE/opt/buscalogo-dns" "$STAGE/lib/systemd/system" \
  "$STAGE/usr/share/applications" "$STAGE/etc/xdg/autostart"

cp -f "$APP_DIR"/{buscalogo-dns,buscalogo-dnsd,resources.neu,launch.sh,trayIcon.png} "$STAGE/opt/buscalogo-dns/"
cp -f "$ROOT/assets/icons/logo.png" "$STAGE/opt/buscalogo-dns/buscalogo-dns.png"
chmod 755 "$STAGE/opt/buscalogo-dns"/{buscalogo-dns,buscalogo-dnsd,launch.sh}
cp -f "$PKG_DIR/buscalogo-dns.service" "$STAGE/lib/systemd/system/"
cp -f "$PKG_DIR/buscalogo-dns.desktop" "$STAGE/usr/share/applications/"
cp -f "$PKG_DIR/buscalogo-dns-autostart.desktop" "$STAGE/etc/xdg/autostart/buscalogo-dns.desktop"

sed -e "s/^Version: .*/Version: ${VERSION}/" "$PKG_DIR/control" > "$STAGE/DEBIAN/control"
echo "Installed-Size: $(du -sk "$STAGE" | awk '{print $1}')" >> "$STAGE/DEBIAN/control"
for s in postinst prerm postrm; do
  cp -f "$PKG_DIR/$s" "$STAGE/DEBIAN/$s"
  chmod 755 "$STAGE/DEBIAN/$s"
done

(cd "$ROOT/dist" && fakeroot dpkg-deb -Zgzip --build "$(basename "$STAGE")" "$(basename "$OUT_DEB")" >/dev/null)
rm -rf "$STAGE"
echo "→ $OUT_DEB"
dpkg-deb -I "$OUT_DEB" | sed -n '1,14p'
ls -lh "$OUT_DEB"
