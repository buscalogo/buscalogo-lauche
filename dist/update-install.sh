#!/bin/bash
set -euo pipefail
DEB="$1"
if [ -z "${DEB:-}" ] || [ ! -f "$DEB" ]; then
  echo "uso: update-install.sh /caminho/pacote.deb" >&2
  exit 1
fi
# O dpkg não baixa o que falta. O apt baixa, e termina o que ele tiver deixado pela metade.
if ! dpkg -i "$DEB"; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -q || true
  apt-get install -y -q "$DEB"
fi
