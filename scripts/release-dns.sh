#!/usr/bin/env bash
# Publica uma versão do BuscaLogo DNS e a oferece a quem já tem o programa instalado.
#   ./scripts/release-dns.sh            → só confere e assina, sem publicar
#   ./scripts/release-dns.sh --publicar → cria o release e depois atualiza o canal
# Antes: ajuste VERSION (o mesmo do Agent e do Registry), rode "make dns-windows deb-dns" e teste os dois pacotes.
# A partir do canal, todos os computadores instalam esta versão sozinhos em algumas horas.
set -euo pipefail
cd "$(dirname "$0")/.."
REPO=buscalogo/buscalogo-lauche
KEY="${DNS_UPDATE_KEY:-$HOME/.buscalogo-chaves/dns-atualizacao.key}"
V="$(tr -d ' \n' < VERSION)"
TAG="dns-v$V"
WIN="dist/BuscaLogoDNS-$V-setup.exe"
DEB="dist/buscalogo-dns_${V}_amd64.deb"
NOTES="packaging/dns/NOTAS.md"
OUT=dist/dns-canal
for f in "$WIN" "$DEB" "$NOTES" "$KEY"; do [[ -s "$f" ]] || { echo "falta $f" >&2; exit 1; }; done

mkdir -p "$OUT"
(cd dist && sha256sum "$(basename "$WIN")" "$(basename "$DEB")") > "$OUT/SHA256SUMS.txt"
go run ./cmd/dns-assinar assinar -key "$KEY" -version "$V" \
  -base "https://github.com/$REPO/releases/download/$TAG" -windows "$WIN" -linux "$DEB" -out "$OUT/atualizacao.json"
go run ./cmd/dns-assinar conferir -in "$OUT/atualizacao.json"
[[ "${1:-}" == "--publicar" ]] || { echo ">> nada publicado (use --publicar)"; exit 0; }

[[ -z "$(git status --porcelain)" ]] || { echo "há mudanças sem commit" >&2; exit 1; }
git fetch -q origin
git branch -r --contains HEAD | grep -q . || { echo "envie o commit atual (git push) antes" >&2; exit 1; }

# --latest=false: o Agent procura a atualização dele no release "latest".
sed "s/@VER@/$V/g" "$NOTES" > "$OUT/notas.md"
gh release create "$TAG" "$WIN" "$DEB" "$OUT/SHA256SUMS.txt" -R "$REPO" --target "$(git rev-parse HEAD)" \
  --prerelease --latest=false --title "BuscaLogo DNS $V (pré-lançamento)" --notes-file "$OUT/notas.md"
# O canal só muda depois que os pacotes baixam de verdade.
for f in "$WIN" "$DEB"; do curl -fsSL -o /dev/null "https://github.com/$REPO/releases/download/$TAG/$(basename "$f")"; done
gh release view dns-canal -R "$REPO" >/dev/null 2>&1 || gh release create dns-canal -R "$REPO" --prerelease --latest=false \
  --target "$(git rev-parse HEAD)" --title "BuscaLogo DNS: canal de atualização" \
  --notes "Arquivo lido pelos programas instalados para se atualizarem. Para baixar o BuscaLogo DNS, use https://buscalogo.com/baixar."
gh release upload dns-canal "$OUT/atualizacao.json" -R "$REPO" --clobber
echo ">> $V publicada e oferecida aos computadores instalados"
