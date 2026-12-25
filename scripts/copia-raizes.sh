#!/bin/sh
# Copia as raízes públicas da malha para dentro de um pacote, um certificado por arquivo:
# rootCA.pem, rootCA-2.pem, rootCA-3.pem… (a mesma ordem usada pelo programa em Go).
# Chaves (*-key.pem) nunca entram.
# Uso: copia-raizes.sh ORIGEM DESTINO
set -eu
origem=$1
destino=$2

# Ordem: rootCA.pem (a original) e depois pelo número.
fontes=$(
	for f in "$origem"/rootCA.pem "$origem"/rootCA-*.pem; do
		[ -f "$f" ] || continue
		nome=${f##*/}
		case "$nome" in
		*-key.pem) continue ;;
		rootCA.pem) echo "0 $nome" ;;
		*)
			num=${nome#rootCA-}
			num=${num%.pem}
			case "$num" in '' | *[!0-9]*) continue ;; esac
			echo "$num $nome"
			;;
		esac
	done | sort -n | cut -d' ' -f2
)

if [ -z "$fontes" ]; then
	echo "ERRO: nenhuma raiz em $origem — o pacote sairia sem CA embutida" >&2
	exit 1
fi

for nome in $fontes; do
	if grep -q 'PRIVATE KEY' "$origem/$nome"; then
		echo "ERRO: $origem/$nome contém chave privada — não vai para o pacote" >&2
		exit 1
	fi
done

mkdir -p "$destino"
# Absoluto, porque o awk abaixo roda dentro da origem (o Makefile passa caminhos relativos).
destino=$(CDPATH= cd -- "$destino" && pwd)
rm -f "$destino"/rootCA.pem "$destino"/rootCA-*.pem
# Separa os blocos de certificado e descarta os repetidos.
(cd "$origem" && awk -v destino="$destino" '
	{ sub(/\r$/, "") }
	/^-----BEGIN CERTIFICATE-----$/ { bloco = ""; dentro = 1 }
	dentro { bloco = bloco $0 "\n" }
	/^-----END CERTIFICATE-----$/ && dentro {
		dentro = 0
		if (bloco in visto) next
		visto[bloco] = 1
		n++
		saida = destino "/rootCA" (n > 1 ? "-" n : "") ".pem"
		printf "%s", bloco > saida
		close(saida)
	}
' $fontes)

if [ ! -s "$destino/rootCA.pem" ]; then
	echo "ERRO: nenhum certificado nas raízes de $origem" >&2
	exit 1
fi

for f in "$destino"/rootCA.pem "$destino"/rootCA-*.pem; do
	if [ -f "$f" ]; then chmod 644 "$f"; fi
done
