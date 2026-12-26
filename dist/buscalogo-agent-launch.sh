#!/bin/sh
# Abre a janela. Se ela não conseguir abrir (driver de vídeo, biblioteca que falta), o Agent, que
# é ela quem inicia, não pode ficar parado: sobe daqui, e a pessoa fica sabendo.
# Fica aqui, e não no programa, porque também vale quando ele é derrubado pelo driver ou nem começa.

# AppIndicator no Pop!_OS/GNOME Wayland precisa de X11 para exibir ícone no systray.
export GDK_BACKEND=x11
DIR=$(dirname "$(readlink -f "$0")")
PORTA=9970
PAINEL=http://127.0.0.1:$PORTA

atende() {
	cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | grep -q ":$(printf %04X $PORTA) [0-9A-F]*:0000 0A "
}

tem() { command -v "$1" >/dev/null 2>&1; }

painel() { xdg-open "$PAINEL" >/dev/null 2>&1; }

# Mostra a janela de aviso. Falso se o programa que a mostraria nem abriu.
mostra() {
	"$@"
	resposta=$?
	if [ $resposta -eq 0 ] && [ -n "$oferece" ]; then painel; fi
	[ $resposta -le 1 ]
}

# $1 = texto; $2 = "painel", se ele pode ser oferecido.
avisa() {
	echo "$1" >&2
	unset GDK_BACKEND
	titulo="BuscaLogo Agent"
	oferece=$2
	if tem zenity; then
		if [ -n "$oferece" ]; then
			mostra zenity --question --no-markup --title="$titulo" --text="$1" \
				--ok-label="Abrir o painel" --cancel-label="Fechar" && return
		else
			mostra zenity --warning --no-markup --title="$titulo" --text="$1" && return
		fi
	fi
	if tem kdialog; then
		if [ -n "$oferece" ]; then
			mostra kdialog --title "$titulo" --yes-label "Abrir o painel" --no-label "Fechar" --yesno "$1" && return
		else
			mostra kdialog --title "$titulo" --sorry "$1" && return
		fi
	fi
	if tem notify-send; then
		notify-send --urgency=critical --icon="$DIR/buscalogo-agent.png" "$titulo" "$1" && return
	fi
	if tem xmessage; then
		# Ele só acerta os acentos assim.
		LC_ALL=C xmessage -center "$(echo "$1" | iconv -f UTF-8 -t LATIN1)" && return
	fi
	if [ -n "$oferece" ]; then painel; fi
}

"$DIR/buscalogo-agent" "$@"
codigo=$?
case $codigo in
# Fechou normalmente, foi chamada do jeito errado, ou alguém a encerrou: terminal fechado, Ctrl+C,
# kill -9 ou kill.
0 | 2 | 129 | 130 | 137 | 143) exit $codigo ;;
esac

# Se já houver um Agent aberto, esta cópia se recusa a começar e sai: vale o que está lá.
cd "$DIR" && setsid ./buscalogo-agentd --no-tray </dev/null >/dev/null 2>&1 &
espera=60
while ! atende && [ $espera -gt 0 ]; do
	sleep 1
	espera=$((espera - 1))
done
if atende; then
	avisa "A janela do BuscaLogo Agent não abriu. O motivo mais comum é o driver de vídeo.

O Agent está funcionando sem ela, e os sites .bl e .lo continuam abrindo.
Para mexer nele ou procurar uma atualização, use o painel no navegador:
$PAINEL" painel
else
	avisa "O BuscaLogo Agent não abriu, nem a janela nem
o programa que faz os sites .bl funcionarem.

Reinicie o computador. Se continuar, instale o BuscaLogo Agent de novo." ""
fi
exit $codigo
