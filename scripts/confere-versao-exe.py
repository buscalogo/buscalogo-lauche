#!/usr/bin/env python3
"""Falha se um .exe sair sem versão, ou com versão menor que a do pacote.

O MSI não troca um programa por outro de versão menor, ou sem ela, e ainda
apaga o antigo: quem atualizasse ficaria sem a janela.

Uso: confere-versao-exe.py PROGRAMA.exe VERSÃO
"""

import re
import struct
import sys

# VS_FIXEDFILEINFO: assinatura, versão da estrutura e FILEVERSION em duas metades.
FIXED = b"\xbd\x04\xef\xfe\x00\x00\x01\x00"


def lida(programa):
    with open(programa, "rb") as arquivo:
        dados = arquivo.read()
    inicio = dados.find("VS_VERSION_INFO".encode("utf-16-le"))
    fixa = dados.find(FIXED, inicio) if inicio >= 0 else -1
    if fixa < 0 or fixa - inicio > 64:
        return None
    alta, baixa = struct.unpack_from("<II", dados, fixa + len(FIXED))
    return (alta >> 16, alta & 0xFFFF, baixa >> 16, baixa & 0xFFFF)


def pedida(texto):
    numeros = re.match(r"\d+(?:\.\d+){0,3}", texto.strip())
    if not numeros:
        sys.exit(f"!! versão do pacote ilegível: {texto!r}")
    partes = [int(n) for n in numeros.group().split(".")]
    return tuple(partes + [0] * (4 - len(partes)))


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    programa, minima = sys.argv[1], pedida(sys.argv[2])
    versao = lida(programa)
    mostra = lambda v: ".".join(map(str, v))
    if versao is None:
        sys.exit(f"!! {programa} saiu sem versão: a atualização pelo MSI apagaria a janela.")
    if versao < minima:
        sys.exit(
            f"!! {programa} tem a versão {mostra(versao)}, menor que {mostra(minima)}: "
            "a atualização pelo MSI apagaria a janela."
        )
    print(f">> Versão da janela conferida: {mostra(versao)}")


main()
