# Staging + MSI build notes (Windows)

## Linux / CI: gerar staging

```bash
make msi-stage
# → dist/msi-stage/{buscalogo-agentd.exe,buscalogo-agent.exe,trayIcon.png,wintun.dll}
# Com a janela antiga: make msi-stage UI=neutralino, e depois build.ps1 -Ui neutralino
```

## Windows: gerar MSI

Requisitos: [WiX Toolset v4/v5](https://wixtoolset.org/) (`winget install WiXToolset.WiX`).

```powershell
# Com staging já copiado (ex.: de make msi-stage)
.\packaging\windows\build.ps1
# → dist\BuscaLogoAgent-<VERSION>-amd64.msi
```

## GitHub Actions (recomendado)

No push de tag `v*` (ex.: `git tag v0.1.14 && git push origin v0.1.14`), o workflow [Release](../../.github/workflows/release.yml):

1. gera o `.deb` (Linux)
2. gera o `.msi` no runner `windows-latest` (WiX), com a janela já compilada no Linux
3. publica ambos no GitHub Release

Teste manual sem tag: Actions → **Release** → **Run workflow** (só sobe artifacts; release só em tags).

## Montar em um Windows da rede, sem o GitHub

`scripts/monta-msi-na-vm.sh usuario@windows [rust|neutralino]` prepara os arquivos no Linux,
monta por ssh com o mesmo `build.ps1` e traz o `.msi` para `dist/`. O começo do script diz o
que instalar no Windows, uma vez só.

Cada MSI publicado precisa de um número de versão novo. Com o mesmo número, o Windows não
trata como atualização: ficam dois "BuscaLogo Agent" instalados, com os atalhos dos dois.

## O que o MSI faz

| Item | Valor |
|------|-------|
| Install dir | `C:\Program Files\BuscaLogo\` |
| Dados | `%ProgramData%\BuscaLogo` (`BUSCALOGO_HOME` no serviço) |
| Serviço | `BuscaLogoAgent` → `buscalogo-agentd.exe --service` |
| Atalho | BuscaLogo Agent |
| Atalho bandeja | Só com `-Ui neutralino`: BuscaLogo Agent (bandeja) → `--tray-ui`. A janela em Rust já tem o ícone |

Desinstalação remove Program Files e o serviço; **preserva** ProgramData (upgrade-friendly).

## Checklist de teste

1. Instalar MSI como Administrador.
2. `sc query BuscaLogoAgent` → RUNNING.
3. http://127.0.0.1:9970 responde.
4. Abrir o atalho → janela; “Fechar” não para o serviço.
5. Ícone perto do relógio: “Sair” fecha a janela, e o serviço continua.
6. Wintun/Ygg sobe (evento TUN); portas 80/443/4401 no Firewall (`BuscaLogo Ygg`).
7. Desinstalar → serviço some; dados em ProgramData permanecem.
