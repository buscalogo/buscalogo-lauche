# BuscaLogo Agent (Launcher)

**Idiomas:** [English](README.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md)

Daemon local da rede de busca descentralizada [BuscaLogo](https://buscalogo.com). Um único binário em Go gerencia mesh, DNS de sites `.bl` / `.lo`, scraping, armazenamento, busca P2P, painel web e integração opcional com desktop/navegador.

## O que faz

| Componente | Função |
|------------|--------|
| **Yggdrasil** | Rede mesh overlay (peers + IPv6) |
| **CoreDNS** | Resolve domínios `.bl` / `.lo` localmente |
| **CouchDB** | Guarda scrapes, usuários e config |
| **Scraper** | Crawler nativo em Go; indexa páginas no CouchDB |
| **Busca P2P** | Consulta outros Agents via signaling |
| **Conta** | Cadastro/login local; scrapes assinados com ed25519 |
| **Painel web** | UI de controle em `http://127.0.0.1:9970` |
| **Desktop** | Janela nativa (Rust) + bandeja do sistema |
| **Extensão** | Chip de status no Chrome/Firefox + sugerir indexação |

## Requisitos

- **Linux** amd64 (alvo principal; `.deb` para Ubuntu 22.04+ / Debian 12+)
- **Go** 1.26+ (para compilar)
- Para desktop: [Rust](https://rustup.rs) (a versão está em `desktop/buscalogo-agent-rs/rust-toolchain.toml`) e ImageMagick. O `.deb` tem de ser gerado no Ubuntu 22.04 ou em um sistema com glibc mais antiga

## Início rápido

### Instalar com `.deb`

**Desktop** (janela nativa + bandeja; Ubuntu 22.04, Debian 12 ou mais novo):

```bash
sudo apt install ./buscalogo-agent_*_amd64.deb
buscalogo-agent
```

O `.deb` tenta instalar a **CA raiz BuscaLogo** no trust store (HTTPS `.bl`/`.lo`). Se falhar: aba **Sites → Instalar CA**. Leafs são assinados pelo Registry; a chave da CA não fica no Agent.

Painel: [http://127.0.0.1:9970](http://127.0.0.1:9970)

**Servidor / VPS** (headless + systemd, sem GTK):

```bash
sudo dpkg -i buscalogo-agent-server_*_amd64.deb
sudo systemctl status buscalogo-agent
```

O painel escuta em `0.0.0.0:9970` por padrão (`http://<ip-do-host>:9970`). Proteja a porta com firewall, ou restrinja a localhost:

```yaml
# /var/lib/buscalogo-agent/data/config.yaml
api:
  listen: "127.0.0.1:9970"
```

Depois: `sudo systemctl restart buscalogo-agent`.

Os pacotes desktop e server são conflitantes — instale só um.

### Compilar do código

```bash
# Opcional: baixar binários Yggdrasil, CoreDNS, CouchDB
make assets

make build          # → ./buscalogo-agent
make run            # compila e executa

# Tarball portátil
make dist

# Pacote completo (agent + janela + extensões)
make deb

# Pacote servidor headless (systemd, sem janela)
make deb-agent-server
```

### Janela do desktop

```bash
cd desktop/buscalogo-agent-rs
cargo run --release
```

A janela anterior (Neutralino) continua disponível com `make deb UI=neutralino`, e precisa de `npm install -g @neutralinojs/neu`.

Veja [desktop/buscalogo-desktop/README.md](desktop/buscalogo-desktop/README.md).

### BuscaLogo DNS (só usar a rede)

Para quem quer apenas **acessar** sites e serviços `.bl` / `.lo`, sem contribuir com o projeto.

**Usuário final — pacote `.deb`:**

```bash
make deb-dns                                   # → dist/buscalogo-dns_<versão>_amd64.deb
sudo apt install ./buscalogo-dns_*_amd64.deb   # já termina com .bl/.lo resolvendo
```

O instalador faz, como root e de uma vez, tudo o que exige privilégio: serviço systemd `buscalogo-dns` (malha + DNS, sobe no boot), DNS do sistema apontado para o resolver local (só `.bl`/`.lo`; o resto da internet não muda) e CA raiz no trust store. No fim ele confere se `buscalogo.bl` resolve. O app na bandeja abre no login e instala a CA nos navegadores do usuário, sem pedir senha. Remover o pacote desfaz o DNS e a CA.

**Usuário final — Windows 10/11 (64 bits):**

```bash
make dns-windows   # → dist/BuscaLogoDNS-<versão>-setup.exe (gerado no Linux)
```

Requer `makensis` (pacote `nsis`), `x86_64-w64-mingw32-windres` e ImageMagick. O instalador (~13 MB) pede administrador uma vez e faz tudo: serviço `BuscaLogoDNS` (início automático, reinicia se cair), regras de DNS do Windows (NRPT) só para `.bl`/`.lo`, CA raiz no repositório da máquina (válida só para HTTPS) e ícone na bandeja. No fim confere se `buscalogo.bl` resolve. `setup.exe /S` instala em silêncio; desinstalar desfaz tudo.

É a versão mais leve: um único `.exe` é o serviço e a bandeja, o DNS roda dentro dele (tag de build `dnslite`, sem CoreDNS) e o painel abre em uma janela do Edge só quando pedido. Não instala junto com o Agent completo. Dados em `C:\ProgramData\BuscaLogo DNS`; log em `data\logs\buscalogo-dns.log`.

**Atualização automática:** o serviço procura o manifesto do release `dns-canal` a cada 6 horas, confere a assinatura Ed25519 e o SHA-256, instala e, se a versão nova não funcionar, volta à anterior (`internal/selfupdate`). A versão fica em `VERSION` e a publicação é feita por `scripts/release-dns.sh`. A chave privada fica fora do repositório; sem ela, as instalações existentes param de receber atualizações.

**Uso portátil (desenvolvimento), sem instalar:**

```bash
make build-dns
./buscalogo-dns            # painel em http://127.0.0.1:9970
./buscalogo-dns -no-trust  # não instala a rootCA no sistema nem nos navegadores
./buscalogo-dns -no-setup  # não pede privilégio (TUN do Yggdrasil e DNS do sistema ficam manuais)
```

Na primeira execução ele pede privilégio (sudo/pkexec) para três coisas: dar permissão de TUN ao Yggdrasil, apontar o DNS do sistema para o resolver local e instalar a rootCA no trust store.

| Tem | Não tem |
|-----|---------|
| Mesh Yggdrasil | Conta / login |
| Ledger de domínios (somente leitura) | Scraper e CouchDB |
| CoreDNS resolvendo `.bl` / `.lo` | Busca P2P |
| rootCA instalada (HTTPS dos sites) | Hospedagem de sites e registro de domínios |

Usa o mesmo `config.yaml` do Agent; o perfil é aplicado em memória e as rotas de contribuição da API respondem 404. Não rode junto com o Agent completo na mesma máquina (mesmas portas e binários).

## Primeiro uso

1. Inicie o Agent (ou o app desktop).
2. Sem conta → tela de **cadastro**.
3. Com conta, sem sessão → tela de **login** (app bloqueado até autenticar).
4. A sessão persiste em `data/identity/session.json` (sobrevive a reinícios).
5. Exporte o **backup JSON** (inclui chave privada) na aba Perfil — guarde em local seguro.

Os scrapes são assinados com sua chave ed25519 para atribuição de autoria na rede.

## Arquitetura

```
                +-------------------------+
                |     BuscaLogo Agent     |
                |       (binário Go)      |
                +-------------------------+
                   |      |        |
               CoreDNS  Yggdrasil  Scraper
                   |      |        |
                   +------+--------+
                          |
                 API HTTP  127.0.0.1:9970
                          |
              Painel web / janela do desktop
                          |
                    Extensão do navegador
```

Dados e binários embutidos ficam no home do Agent (em geral `/opt/buscalogo` na instalação, ou `data/` em desenvolvimento).

## Configuração

Arquivo principal: `config.yaml` (no diretório de dados do Agent).

Padrões relevantes:

| Item | Padrão |
|------|--------|
| Painel / API | `127.0.0.1:9970` |
| CouchDB | `127.0.0.1:5984` |
| DNS | CoreDNS local (domínios `.bl` / `.lo`) |
| Scraper | ativo → CouchDB |

Flags:

```bash
buscalogo-agent            # com bandeja (quando disponível)
buscalogo-agent --no-tray  # headless (usado pela janela)
```

## Extensão do navegador

| Pasta | Destino |
|-------|---------|
| `extension/chrome/` | Chrome, Chromium, Edge, Brave (MV3) |
| `extension/firefox/` | Firefox 109+ (MV3) |

Lojas e empacotamento: [extension/README.md](extension/README.md) · [extension/store/STORE.md](extension/store/STORE.md)

Chrome Web Store: [BuscaLogo Agent](https://chromewebstore.google.com/detail/buscalogo-agent/gecmkbanhikgnhpcdibplcfndapclneh)

## Estrutura do projeto

```
cmd/agent/           Entrada do Agent
internal/            API, conta, scraper, CouchDB, P2P, DNS, Yggdrasil, updates…
frontend/            Painel web embutido (go:embed)
desktop/             Janela: buscalogo-agent-rs (Rust); buscalogo-desktop (Neutralino, ainda usada pelo BuscaLogo DNS)
extension/           Extensões do navegador
assets/              Binários (Yggdrasil, CoreDNS, CouchDB)
sites/               Exemplos de sites .bl / .lo
www/                 Assets estáticos de sites
dist/                Scripts e artefatos de empacotamento
```

## Desenvolvimento

```bash
make build
make test
make vet
make fmt
```

Releases em tags `v*` via [`.github/workflows/release.yml`](.github/workflows/release.yml).

```bash
make release              # patch
make release BUMP=minor
make release BUMP=0.2.0
```

O script sobe commit + tag; o Actions publica o **Agent** (`.deb`/MSI) e o **registry** (`.deb` + binários amd64/arm64 no `manifest.json`). Nós com `update.enabled: true` atualizam sozinhos.

**Ordem de release (TLD `.lo` / mesh):** publique o **Agent/registry** (este repo) primeiro; o **Dpanel** embute o binário do Agent — só faça release do Dpanel depois que a tag com suporte a `.bl`/`.lo` estiver disponível.

## Repositórios relacionados

- **buscalogo.com** — frontend público de busca
- **bl-scraper-server** — referência de compatibilidade do scraper/API
- **server** — serviços backend do ecossistema BuscaLogo

## Observações

O BuscaLogo Agent faz parte do projeto BuscaLogo. Prefira listeners locais para API e CouchDB, salvo se quiser expor de propósito na mesh.

---

**Idiomas:** [English](README.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md)
