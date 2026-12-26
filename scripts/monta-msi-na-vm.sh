#!/usr/bin/env bash
# Monta o MSI do Agent em um Windows da rede, por ssh, sem passar pelo GitHub.
#
# Uso:
#   scripts/monta-msi-na-vm.sh usuario@windows [rust|neutralino]     (rust é o padrão)
#   VERSION=0.1.40 scripts/monta-msi-na-vm.sh usuario@windows rust
#   PRONTO=1 ...     usa o dist/msi-stage que já existe, sem rodar o make
#
# O MSI sai em dist/. Só monta: não instala, não assina e não publica. Usa o mesmo
# packaging/windows/build.ps1 do release, em uma pasta temporária que apaga no fim.
#
# No Windows, uma vez só, na conta do ssh (as versões do release.yml):
#   - .NET SDK 8:  dotnet-install.ps1 da Microsoft, com -Channel 8.0 -InstallDir $HOME\.dotnet
#   - WiX 5.0.2:   dotnet tool install --global wix --version 5.0.2
set -euo pipefail

WIX=5.0.2
cd "$(dirname "$0")/.."
maquina=${1:-}
ui=${2:-rust}
versao=${VERSION:-$(tr -d ' \n' < VERSION)}
[ -n "$maquina" ] || { sed -n '2,/^set /{/^set /d;s/^# \{0,1\}//;p}' "$0"; exit 1; }
[[ $versao =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "!! versão inválida: $versao" >&2; exit 1; }
case $ui in
  rust) sufixo= ;;
  neutralino) sufixo=-neutralino ;;
  *) echo "!! janela desconhecida: $ui (use rust ou neutralino)" >&2; exit 1 ;;
esac

[ -n "${PRONTO:-}" ] || make msi-stage UI="$ui" VERSION="$versao"
estagio=dist/msi-stage$sufixo
msi=BuscaLogoAgent-$versao-amd64$sufixo.msi
[ -d "$estagio" ] || { echo "!! falta $estagio" >&2; exit 1; }

pasta=buscalogo-msi-$$
# No fim, com erro ou sem, não fica nada nosso lá.
limpa() { ssh -n "$maquina" "powershell -NoProfile -Command \"Remove-Item -Recurse -Force -ErrorAction SilentlyContinue \$HOME\\$pasta\"" || true; }
trap limpa EXIT

echo ">> Enviando para $maquina"
tar -cf - packaging/windows/build.ps1 packaging/windows/BuscaLogo.wxs "$estagio" |
  ssh "$maquina" "cmd /c \"mkdir %USERPROFILE%\\$pasta && tar -xf - -C %USERPROFILE%\\$pasta\""

cat <<P | ssh "$maquina" "cmd /c \"more > %USERPROFILE%\\$pasta\\monta.ps1\""
\$ErrorActionPreference = 'Stop'
\$ProgressPreference = 'SilentlyContinue'
\$env:DOTNET_ROOT = "\$HOME\\.dotnet"
\$env:DOTNET_CLI_TELEMETRY_OPTOUT = '1'
\$env:PATH = "\$HOME\\.dotnet;\$HOME\\.dotnet\\tools;\$env:PATH"
try {
  \$tem = (wix --version) -replace '\\+.*', ''
  if (\$tem -ne '$WIX') { throw "WiX \${tem}: o release usa o $WIX" }
  & "\$HOME\\$pasta\\packaging\\windows\\build.ps1" -Version $versao -Ui $ui
} catch { [Console]::Error.WriteLine("!! \$_"); exit 1 }
P
ssh -n "$maquina" "powershell -NoProfile -ExecutionPolicy Bypass -File $pasta\\monta.ps1"

mkdir -p dist
scp -q "$maquina:$pasta/dist/$msi" "dist/$msi"
echo ">> Pronto: dist/$msi"
sha256sum "dist/$msi"
