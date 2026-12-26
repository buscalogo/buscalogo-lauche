#!/usr/bin/env bash
# A janela em Rust abre no Ubuntu 22.04 e no Debian 12?
#
# Uso: scripts/confere-janela-linux.sh PROGRAMA
#
# Um programa compilado em um sistema mais novo pode exigir uma glibc que o
# computador da pessoa não tem: o pacote instala, e a janela não abre.
set -euo pipefail

MAXIMA=2.35 # a do Ubuntu 22.04; a mesma do Depends em dist/control
programa=${1:?uso: $0 PROGRAMA}
[ -x "$programa" ] || { echo "!! falta $programa" >&2; exit 1; }
usa=$(objdump -T "$programa" | grep -o 'GLIBC_[0-9.]*' | sed 's/GLIBC_//' | sort -V | tail -1)
[ -n "$usa" ] || { echo "!! não achei a versão da glibc em $programa" >&2; exit 1; }
if [ "$(printf '%s\n' "$usa" "$MAXIMA" | sort -V | tail -1)" != "$MAXIMA" ]; then
  echo "!! a janela exige glibc $usa, e o pacote promete a $MAXIMA: compile no Ubuntu 22.04" >&2
  exit 1
fi
echo ">> Janela: glibc $usa (o limite é $MAXIMA)"
