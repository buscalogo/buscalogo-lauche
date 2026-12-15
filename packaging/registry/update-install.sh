#!/bin/bash
# Usado pelo auto-update quando o registry foi instalado via .deb.
# Uso: update-install.sh /caminho/pacote.deb
set -euo pipefail
DEB="${1:-}"
if [[ -z "$DEB" || ! -f "$DEB" ]]; then
  echo "uso: update-install.sh /caminho/pacote.deb" >&2
  exit 1
fi
# O pacote para o serviço, e o systemd encerra tudo que nasceu dele, inclusive este roteiro.
# Por isso a instalação segue em uma unidade separada.
if [[ -z "${BUSCALOGO_SEPARADO:-}" ]] && grep -q "buscalogo-registry\.service" /proc/self/cgroup 2>/dev/null && command -v systemd-run >/dev/null 2>&1; then
  exec systemd-run --collect --unit="buscalogo-registry-atualizar-$$" --setenv=BUSCALOGO_SEPARADO=1 /bin/bash "$(readlink -f "$0")" "$DEB"
fi
dpkg -i "$DEB"
if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload || true
  systemctl restart buscalogo-registry.service || true
fi
