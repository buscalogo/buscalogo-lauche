APP      := buscalogo-agent
PKG      := buscalogo-agent
GO       := go
VERSION  ?= $(shell tr -d ' \n' < VERSION 2>/dev/null || echo 0.1.0)
COMMIT   := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS  := -X buscalogo-agent/internal/version.Version=$(VERSION) -X buscalogo-agent/internal/version.Commit=$(COMMIT)

# IPv6 Ygg do registry público (opcional).
# Override: make REGISTRY_YGG_IP=205:... build
# Ou grave uma linha em ../registry/ygg.ip
REGISTRY_DIR ?= ../registry
REGISTRY_YGG_IP ?= $(shell \
  if [ -f "$(REGISTRY_DIR)/ygg.ip" ]; then head -1 "$(REGISTRY_DIR)/ygg.ip" | tr -d '[] \n'; \
  elif [ -f "$(REGISTRY_DIR)/data/data/registry-bootstrap.txt" ]; then grep -E '^YGG_IP=' "$(REGISTRY_DIR)/data/data/registry-bootstrap.txt" | head -1 | cut -d= -f2- | tr -d '[] \n'; \
  elif [ -f "$(REGISTRY_DIR)/data/registry-bootstrap.txt" ]; then grep -E '^YGG_IP=' "$(REGISTRY_DIR)/data/registry-bootstrap.txt" | head -1 | cut -d= -f2- | tr -d '[] \n'; \
  else echo ""; fi)
ifneq ($(strip $(REGISTRY_YGG_IP)),)
LDFLAGS  += -X buscalogo-agent/internal/config.DefaultRegistryYggIP=$(REGISTRY_YGG_IP)
endif

YGG_VERSION := 0.5.16
DNS_VERSION := 1.14.4
COUCH_VERSION := 3.5.2
# CouchDB sempre ~jammy (glibc 2.35): roda em Ubuntu 22.04/24.04/26.04 e Debian 12+.
# Binário compilado contra glibc antiga executa em sistemas com glibc mais nova.
DEB_CODENAME ?= jammy
COUCH_DEB_URL := https://apache.jfrog.io/artifactory/couchdb-deb/pool/C/CouchDB/couchdb_$(COUCH_VERSION)~$(DEB_CODENAME)_amd64.deb

ASSETS_DIR := assets/linux
# Arquitetura dos binários embutidos (ygg/coredns): amd64 | arm64
ASSET_ARCH ?= amd64

.PHONY: all build build-dns desktop-dns-build deb-dns dns-windows build-windows build-agent-registry assets assets-couchdb run test vet fmt clean tidy dist deb deb-registry deb-agent-server release desktop desktop-icons desktop-neutralino desktop-run desktop-build desktop-build-windows desktop-rust desktop-rust-windows msi-stage msi


all: build

build:
	@if [ -n "$(REGISTRY_YGG_IP)" ]; then echo ">> registry seed: $(REGISTRY_YGG_IP)"; else echo ">> registry seed: (nenhum — use ../registry/ygg.ip)"; fi
	@# Sem cgo: o compilador C do servidor de build usa instruções (AVX) que processadores antigos não têm.
	CGO_ENABLED=0 $(GO) build -ldflags "$(LDFLAGS)" -o $(APP) ./cmd/agent

# Cliente base "só usar a rede": mesh Ygg + DNS .bl/.lo + rootCA (sem conta/scraper/sites).
# -tags registry: não embute o CouchDB.
# Mesma versão do Agent e do Registry: o arquivo VERSION vale para os três programas.
DNS_CLIENT_VERSION ?= $(VERSION)
DNS_LDFLAGS = $(LDFLAGS) $(DNS_EXTRA_LDFLAGS)
build-dns:
	$(GO) build -trimpath -tags registry -ldflags "$(DNS_LDFLAGS)" -o buscalogo-dns ./cmd/dns
	@echo ">> buscalogo-dns pronto (rode: ./buscalogo-dns)"

# App desktop do BuscaLogo DNS: mesmo shell Neutralino do Agent + daemon buscalogo-dnsd.
desktop-dns-build: build-dns desktop-icons desktop-neutralino
	@VERSION=$(DNS_CLIENT_VERSION) ./scripts/build-dns-desktop.sh

# .deb do BuscaLogo DNS para usuário final: serviço systemd + app na bandeja.
deb-dns: desktop-dns-build
	@VERSION=$(DNS_CLIENT_VERSION) ./scripts/package-dns-deb.sh

# Instalador Windows do BuscaLogo DNS (cliente leve: resolver interno, sem CoreDNS/Neutralino).
dns-windows:
	@VERSION="$(DNS_CLIENT_VERSION)" YGG_VERSION="$(YGG_VERSION)" LDFLAGS="$(DNS_LDFLAGS)" ./scripts/package-dns-windows.sh

# Cross-compile Windows amd64 (não embute CouchDB). Baixa assets/windows se faltarem.
build-windows:
	@mkdir -p dist assets/windows
	@if [ ! -s assets/windows/coredns.exe ] || [ ! -s assets/windows/yggdrasil.exe ] || [ ! -s assets/windows/wintun.dll ]; then \
		echo ">> assets/windows incompletos — rodando scripts/fetch-windows-assets.sh"; \
		chmod +x scripts/fetch-windows-assets.sh; \
		./scripts/fetch-windows-assets.sh; \
	fi
	GOOS=windows GOARCH=amd64 $(GO) build -ldflags "$(LDFLAGS)" -o dist/$(APP).exe ./cmd/agent
	@echo ">> Windows: dist/$(APP).exe"

# Atalho: Agent + seed do registry (via registry/scripts)
build-agent-registry:
	@$(REGISTRY_DIR)/scripts/build-agent.sh

run: build
	./$(APP)

dist: build
	$(require-extensions)
	@rm -rf dist/$(APP)
	@mkdir -p dist/$(APP)
	@cp $(APP) dist/$(APP)/
	@cp -R www dist/$(APP)/
	@cp -R sites dist/$(APP)/
	@mkdir -p dist/$(APP)/extension
	@cp -a "$(EXTEN_DIR)/chrome" dist/$(APP)/extension/chrome
	@cp -a "$(EXTEN_DIR)/firefox" dist/$(APP)/extension/firefox
	@cp assets/icons/logo.png dist/$(APP)/buscalogo-agent.png
	@cp dist/install.sh dist/$(APP)/install.sh
	@chmod +x dist/$(APP)/install.sh
	@cd dist && tar -czf $(APP)-linux-amd64.tar.gz $(APP)
	@echo ">> Distribuição portátil: dist/$(APP)-linux-amd64.tar.gz"

# Janela que vai nos pacotes do Agent (deb e msi-stage): rust (padrão) ou neutralino, a antiga.
# Com UI=neutralino o resultado fica em arquivos e pastas à parte:
#   make deb UI=neutralino        → dist/buscalogo-agent_VERSÃO_amd64-neutralino.deb
#   make msi-stage UI=neutralino  → dist/msi-stage-neutralino/
# O "-neutralino" no fim do nome também impede a atualização automática de pegar esse pacote.
UI ?= rust
RUST_DIR := desktop/buscalogo-agent-rs
RUST_WIN := x86_64-pc-windows-gnu
CARGO ?= cargo
# O release compila a janela em outra máquina: com RUST_PRONTA=1 os dois arquivos abaixo já existem.
RUST_PRONTA ?=
RUST_EXE := $(RUST_DIR)/target/release/buscalogo-agent-ui
RUST_WIN_EXE := $(RUST_DIR)/target/$(RUST_WIN)/release/buscalogo-agent-ui.exe

ifeq ($(UI),rust)
UI_DEPS := desktop-rust
UI_WIN_DEPS := desktop-rust-windows
UI_SUFFIX :=
UI_NAME := Rust

define copia-janela-windows
@mkdir -p $(WIN_DIR)
@cp -f $(RUST_WIN_EXE) $(WIN_DIR)/buscalogo-agent.exe
endef

define copia-recursos-msi
endef

define prepara-janela
endef

define copia-janela
@cp $(RUST_EXE) $(DEB_DIR)/opt/buscalogo/buscalogo-agent
endef

define ajusta-pacote
endef
else ifeq ($(UI),neutralino)
UI_DEPS := desktop-neutralino
UI_WIN_DEPS := desktop-neutralino
UI_SUFFIX := -neutralino
UI_NAME := Neutralino

define copia-janela-windows
@cd $(DESKTOP_DIR) && neu build --release
@mkdir -p $(WIN_DIR)
@cp -f $(DESKTOP_DIR)/dist/buscalogo-agent/buscalogo-agent-win_x64.exe $(WIN_DIR)/buscalogo-agent.exe
@cp -f $(DESKTOP_DIR)/dist/buscalogo-agent/resources.neu $(WIN_DIR)/
endef

define copia-recursos-msi
@cp -f $(WIN_DIR)/resources.neu $(MSI_DIR)/
endef

define prepara-janela
@cp -f $(DESKTOP_DIR)/neutralino.config.json /tmp/buscalogo-neutralino.config.bak
@sed 's/"version": "[^"]*"/"version": "$(VERSION)"/' $(DESKTOP_DIR)/neutralino.config.json > /tmp/buscalogo-neutralino.config.json
@mv /tmp/buscalogo-neutralino.config.json $(DESKTOP_DIR)/neutralino.config.json
@cp -f $(APP) $(DESKTOP_DIR)/$(DAEMON_BIN)
@cd $(DESKTOP_DIR) && neu build --release
@mv -f /tmp/buscalogo-neutralino.config.bak $(DESKTOP_DIR)/neutralino.config.json
endef

define copia-janela
@cp $(DESKTOP_DIR)/dist/buscalogo-agent/buscalogo-agent-linux_x64 $(DEB_DIR)/opt/buscalogo/buscalogo-agent
@cp $(DESKTOP_DIR)/dist/buscalogo-agent/resources.neu $(DEB_DIR)/opt/buscalogo/
endef

# Com WebView: mudam as dependências e o nome com que o sistema reconhece a janela.
define ajusta-pacote
@sed -i -e '/^Recommends: /d' -e '/^Pre-Depends: /d' -e 's/^Depends: .*/Depends: libappindicator3-1 | libayatana-appindicator3-1, libgtk-3-0, libwebkit2gtk-4.1-0 | libwebkit2gtk-4.0-37, libnss3-tools/' \
	-e 's/interface desktop nativa\./interface desktop (Neutralinojs)./' $(DEB_DIR)/DEBIAN/control
@sed -i 's/^StartupWMClass=.*/StartupWMClass=buscalogo-agent/' \
	$(DEB_DIR)/usr/share/applications/buscalogo-agent.desktop $(DEB_DIR)/etc/xdg/autostart/buscalogo-agent.desktop
endef
else
$(error UI=$(UI) não existe: use UI=rust ou UI=neutralino)
endif

DEB_DIR := dist/deb$(UI_SUFFIX)
WIN_DIR := dist/buscalogo-agent-win$(UI_SUFFIX)
MSI_DIR := dist/msi-stage$(UI_SUFFIX)
DEB_FILE = $(APP)_$(VERSION)_amd64$(UI_SUFFIX).deb

desktop-rust:
	$(if $(RUST_PRONTA),@echo ">> Janela já compilada",cd $(RUST_DIR) && BUSCALOGO_VERSION=$(VERSION) $(CARGO) build --release --locked)
	@./scripts/confere-janela-linux.sh $(RUST_EXE)

desktop-rust-windows:
	@# O instalador só troca a janela por uma de versão maior: a Neutralino tem 0.1.0.0, e sem versão não entraria.
	$(if $(RUST_PRONTA),@echo ">> Janela já compilada",cd $(RUST_DIR) && BUSCALOGO_VERSION=$(VERSION) $(CARGO) build --release --locked --target $(RUST_WIN))
	@python3 scripts/confere-versao-exe.py $(RUST_WIN_EXE) $(VERSION)

deb: build desktop-icons $(UI_DEPS)
	$(require-extensions)
	$(prepara-janela)
	@rm -rf $(DEB_DIR)
	@mkdir -p $(DEB_DIR)/DEBIAN $(DEB_DIR)/opt/buscalogo/data/bin $(DEB_DIR)/usr/local/bin $(DEB_DIR)/usr/share/applications $(DEB_DIR)/etc/xdg/autostart
	$(copia-janela)
	@cp $(APP) $(DEB_DIR)/opt/buscalogo/$(DAEMON_BIN)
	@cp $(DESKTOP_DIR)/resources/icons/systrayIcon.png $(DEB_DIR)/opt/buscalogo/trayIcon.png
	@cp dist/buscalogo-agent-launch.sh $(DEB_DIR)/opt/buscalogo/launch.sh
	@cp dist/update-install.sh $(DEB_DIR)/opt/buscalogo/update-install.sh
	@chmod 755 $(DEB_DIR)/opt/buscalogo/update-install.sh
	@cp -R www $(DEB_DIR)/opt/buscalogo/
	@cp -R sites $(DEB_DIR)/opt/buscalogo/
	@mkdir -p $(DEB_DIR)/opt/buscalogo/extension
	@cp -a "$(EXTEN_DIR)/chrome" $(DEB_DIR)/opt/buscalogo/extension/chrome
	@cp -a "$(EXTEN_DIR)/firefox" $(DEB_DIR)/opt/buscalogo/extension/firefox
	@command -v zip >/dev/null && (cd $(DEB_DIR)/opt/buscalogo/extension && zip -qr chrome.zip chrome && zip -qr firefox.zip firefox) || true
	@test -f $(DEB_DIR)/opt/buscalogo/extension/chrome/manifest.json
	@test -f $(DEB_DIR)/opt/buscalogo/extension/firefox/manifest.json
	@cp assets/icons/logo.png $(DEB_DIR)/opt/buscalogo/buscalogo-agent.png
	@mkdir -p $(DEB_DIR)/opt/buscalogo/certs
	@./scripts/copia-raizes.sh internal/ca/certs $(DEB_DIR)/opt/buscalogo/certs
	@cp assets/linux/coredns $(DEB_DIR)/opt/buscalogo/data/bin/coredns
	@cp assets/linux/yggdrasil $(DEB_DIR)/opt/buscalogo/data/bin/yggdrasil
	@if [ -d assets/linux/couchdb/bin ]; then \
		rm -rf $(DEB_DIR)/opt/buscalogo/data/bin/couchdb; \
		cp -a assets/linux/couchdb $(DEB_DIR)/opt/buscalogo/data/bin/couchdb; \
	fi
	@chmod 755 $(DEB_DIR)/opt/buscalogo/buscalogo-agent $(DEB_DIR)/opt/buscalogo/$(DAEMON_BIN) $(DEB_DIR)/opt/buscalogo/launch.sh
	@ln -sf /opt/buscalogo/launch.sh $(DEB_DIR)/usr/local/bin/buscalogo-agent
	@cp dist/buscalogo-agent.desktop $(DEB_DIR)/usr/share/applications/buscalogo-agent.desktop
	@cp dist/buscalogo-agent.desktop $(DEB_DIR)/etc/xdg/autostart/buscalogo-agent.desktop
	@sed 's/^Version: .*/Version: $(VERSION)/' dist/control > $(DEB_DIR)/DEBIAN/control
	$(ajusta-pacote)
	@cp dist/postinst $(DEB_DIR)/DEBIAN/postinst
	@cp dist/postrm $(DEB_DIR)/DEBIAN/postrm
	@chmod +x $(DEB_DIR)/DEBIAN/postinst $(DEB_DIR)/DEBIAN/postrm
	@cd dist && fakeroot dpkg-deb -Zgzip --build $(notdir $(DEB_DIR)) $(DEB_FILE)
	@echo ">> Pacote .deb: dist/$(DEB_FILE)"
	@echo ">> Extensões no pacote:"
	@dpkg-deb -c dist/$(DEB_FILE) | grep -E 'extension/.*/manifest.json' || (echo ">> ERRO: manifests ausentes no .deb"; exit 1)

# .deb do registry (systemd). ARCH=amd64|arm64
deb-registry:
	@chmod +x scripts/package-registry-deb.sh
	@VERSION=$(VERSION) ARCH=$(or $(ARCH),amd64) ./scripts/package-registry-deb.sh

# .deb do Agent headless (systemd, sem janela). amd64.
deb-agent-server: build
	$(require-extensions)
	@chmod +x scripts/package-agent-server-deb.sh
	@VERSION=$(VERSION) BINARY=$(APP) ./scripts/package-agent-server-deb.sh

assets:
	@echo ">> Baixando binários $(ASSET_ARCH) para $(ASSETS_DIR)/"
	@mkdir -p $(ASSETS_DIR)
	@echo "   yggdrasil v$(YGG_VERSION) (via .deb $(ASSET_ARCH))"
	@curl -sL -o /tmp/ygg.deb https://github.com/yggdrasil-network/yggdrasil-go/releases/download/v$(YGG_VERSION)/yggdrasil-$(YGG_VERSION)-$(ASSET_ARCH).deb
	@rm -rf /tmp/ygg_extract && dpkg-deb -x /tmp/ygg.deb /tmp/ygg_extract
	@cp -f /tmp/ygg_extract/usr/bin/yggdrasil $(ASSETS_DIR)/yggdrasil
	@echo "   coredns v$(DNS_VERSION) (linux_$(ASSET_ARCH))"
	@curl -sL -o /tmp/coredns.tgz https://github.com/coredns/coredns/releases/download/v$(DNS_VERSION)/coredns_$(DNS_VERSION)_linux_$(ASSET_ARCH).tgz
	@tar -xzf /tmp/coredns.tgz -C $(ASSETS_DIR) coredns
	@chmod +x $(ASSETS_DIR)/yggdrasil $(ASSETS_DIR)/coredns
	@echo "ASSET_ARCH=$(ASSET_ARCH)" > $(ASSETS_DIR)/MANIFEST
	@echo ">> Concluído ($(ASSET_ARCH)):"
	@ls -lh $(ASSETS_DIR)/yggdrasil $(ASSETS_DIR)/coredns
	@file $(ASSETS_DIR)/yggdrasil $(ASSETS_DIR)/coredns || true

assets-couchdb:
	@echo ">> Baixando CouchDB v$(COUCH_VERSION) (~$(DEB_CODENAME)) para $(ASSETS_DIR)/couchdb/"
	@mkdir -p $(ASSETS_DIR)/couchdb
	@echo "   URL: $(COUCH_DEB_URL)"
	@curl -fsSL -o /tmp/couch.deb "$(COUCH_DEB_URL)"
	@rm -rf /tmp/couch_extract && dpkg-deb -x /tmp/couch.deb /tmp/couch_extract
	@rm -rf $(ASSETS_DIR)/couchdb && mkdir -p $(ASSETS_DIR)/couchdb
	@cp -a /tmp/couch_extract/opt/couchdb/. $(ASSETS_DIR)/couchdb/
	@echo "COUCHDB_VERSION=$(COUCH_VERSION)" > $(ASSETS_DIR)/couchdb/MANIFEST
	@echo "COUCHDB_CODENAME=$(DEB_CODENAME)" >> $(ASSETS_DIR)/couchdb/MANIFEST
	@chmod -R a+rX $(ASSETS_DIR)/couchdb
	@echo ">> CouchDB: $$(du -sh $(ASSETS_DIR)/couchdb | cut -f1)"

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -s -w .

tidy:
	$(GO) mod tidy

# Publica release (Agent .deb + registry binário + extensões): make release BUMP=patch|minor|major|0.1.4
BUMP ?= patch
release:
	@chmod +x scripts/release.sh
	@./scripts/release.sh $(BUMP)

clean:
	rm -f $(APP)
	rm -rf data/bin/* data/cache/* data/logs/*

DESKTOP_DIR := desktop/buscalogo-desktop
DESKTOP_ICONS := $(DESKTOP_DIR)/resources/icons
LOGO_SRC := assets/icons/logo.png
DAEMON_BIN := buscalogo-agentd
# Extensões embutidas no repo (caminho absoluto — CI e builds fora do cwd).
# Fallback: sibling ../exten em desenvolvimento local.
MAKEFILE_DIR := $(dir $(abspath $(lastword $(MAKEFILE_LIST))))
EXTEN_DIR := $(if $(wildcard $(MAKEFILE_DIR)extension/chrome/manifest.json),$(MAKEFILE_DIR)extension,$(abspath $(MAKEFILE_DIR)../exten))

# Garante que chrome/firefox existam antes de empacotar.
define require-extensions
	@if [ ! -f "$(EXTEN_DIR)/chrome/manifest.json" ]; then \
		echo ">> Erro: extensão Chrome não encontrada em $(EXTEN_DIR)/chrome"; \
		echo ">> Esperado: extension/chrome no repo (ou ../exten/chrome)"; \
		exit 1; \
	fi
	@if [ ! -f "$(EXTEN_DIR)/firefox/manifest.json" ]; then \
		echo ">> Erro: extensão Firefox não encontrada em $(EXTEN_DIR)/firefox"; \
		exit 1; \
	fi
	@echo ">> Extensões: $(EXTEN_DIR)/chrome + $(EXTEN_DIR)/firefox"
endef

desktop-icons:
	@mkdir -p $(DESKTOP_ICONS)
	@command -v convert >/dev/null || { echo ">> Instale imagemagick (convert) para gerar ícones"; exit 1; }
	convert $(LOGO_SRC) -background none -gravity center -crop 416x416+0+0 +repage -resize 200x200 -strip $(DESKTOP_ICONS)/appIcon.png
	convert $(LOGO_SRC) -background none -gravity center -crop 416x416+0+0 +repage -filter Lanczos -resize 24x24 -strip $(DESKTOP_ICONS)/trayIcon.png
	convert $(LOGO_SRC) -background none -gravity center -crop 416x416+0+0 +repage -resize 128x128 -define png:color-type=6 -strip $(DESKTOP_ICONS)/systrayIcon.png
	@cp -f $(DESKTOP_ICONS)/systrayIcon.png $(DESKTOP_DIR)/trayIcon.png
	@echo ">> Ícones desktop gerados (appIcon 200px, trayIcon 24px, systrayIcon 128px PNG32)"

# neutralino.js não vai ao git (.gitignore) — neu update baixa client + binários.
desktop-neutralino:
	@command -v neu >/dev/null || { echo ">> Erro: neu CLI não encontrado (npm i -g @neutralinojs/neu)"; exit 1; }
	@if [ -f $(DESKTOP_DIR)/resources/js/neutralino.js ] && [ -f $(DESKTOP_DIR)/bin/neutralino-linux_x64 ]; then \
		echo ">> Neutralino já presente (skip neu update)"; \
	else \
		echo ">> Neutralino client e binários (neu update)"; \
		cd $(DESKTOP_DIR) && neu update; \
	fi

# App desktop Neutralinojs (requer `neu` global: npm i -g @neutralinojs/neu)
desktop-run: build desktop-icons desktop-neutralino
	cp -f $(APP) $(DESKTOP_DIR)/$(DAEMON_BIN)
	cd $(DESKTOP_DIR) && neu run

desktop-build: build desktop-icons desktop-neutralino
	cp -f $(APP) $(DESKTOP_DIR)/$(DAEMON_BIN)
	cd $(DESKTOP_DIR) && neu build --release
	@cp -f $(APP) $(DESKTOP_DIR)/dist/buscalogo-agent/
	@cp -f $(DESKTOP_DIR)/resources/icons/systrayIcon.png $(DESKTOP_DIR)/dist/buscalogo-agent/trayIcon.png
	@echo ">> Desktop: $(DESKTOP_DIR)/dist/buscalogo-agent/"

# Janela + Agent Windows, compilados no Linux. Requer o alvo $(RUST_WIN) do Rust e o
# mingw-w64 (com UI=neutralino, o neu) e assets/windows (make build-windows).
desktop-build-windows: build-windows desktop-icons $(UI_WIN_DEPS)
	@cp -f dist/$(APP).exe $(DESKTOP_DIR)/$(DAEMON_BIN).exe
	$(copia-janela-windows)
	@cp -f dist/$(APP).exe $(WIN_DIR)/$(DAEMON_BIN).exe
	@cp -f $(DESKTOP_DIR)/resources/icons/systrayIcon.png $(WIN_DIR)/trayIcon.png
	@cp -f assets/windows/wintun.dll $(WIN_DIR)/wintun.dll 2>/dev/null || true
	@cd dist && zip -qr buscalogo-agent-win-amd64$(UI_SUFFIX).zip $(notdir $(WIN_DIR))
	@echo ">> Desktop Windows: $(WIN_DIR)/ e dist/buscalogo-agent-win-amd64$(UI_SUFFIX).zip"
	@echo ">> No PC: rode buscalogo-agent.exe ($(UI_NAME)) como Admin na 1ª vez"

# Staging para MSI (WiX). O .msi em si só é gerado no Windows: packaging/windows/build.ps1
msi-stage: desktop-build-windows
	@rm -rf $(MSI_DIR)
	@mkdir -p $(MSI_DIR)
	@cp -f $(WIN_DIR)/buscalogo-agentd.exe $(MSI_DIR)/
	@cp -f $(WIN_DIR)/buscalogo-agent.exe $(MSI_DIR)/
	$(copia-recursos-msi)
	@cp -f $(WIN_DIR)/trayIcon.png $(MSI_DIR)/
	@cp -f $(WIN_DIR)/wintun.dll $(MSI_DIR)/
	@echo ">> MSI stage: $(MSI_DIR)/"
	@printf '%s\n' '>> No Windows: .\packaging\windows\build.ps1$(if $(UI_SUFFIX), -Ui $(UI))'

msi:
	@echo "O MSI é gerado no Windows com WiX Toolset v4/v5."
	@echo "  1) make msi-stage"
	@echo "  2) copie dist/msi-stage + packaging/windows para o PC Windows"
	@echo "  3) .\\packaging\\windows\\build.ps1"
	@echo "Ver packaging/windows/README.md"
