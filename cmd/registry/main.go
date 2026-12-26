package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"buscalogo-agent/internal/api"
	"buscalogo-agent/internal/ca"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/coredns"
	"buscalogo-agent/internal/dns"
	"buscalogo-agent/internal/emissor"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/p2pdomain"
	"buscalogo-agent/internal/paths"
	"buscalogo-agent/internal/singleinstance"
	"buscalogo-agent/internal/sites"
	"buscalogo-agent/internal/store"
	"buscalogo-agent/internal/update"
	"buscalogo-agent/internal/yggdrasil"
)

func main() {
	log.SetFlags(log.Ltime)

	home, err := paths.Home()
	if err != nil {
		log.Fatalf("home: %v", err)
	}
	unlock, err := singleinstance.Lock(home)
	if err != nil {
		log.Fatalf("instância: %v — pare o outro processo (systemctl status buscalogo-registry) antes de iniciar de novo", err)
	}
	defer unlock()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if err := cfg.ApplyRegistryNodeDefaults(); err != nil {
		log.Fatalf("defaults registry-node: %v", err)
	}

	buf := logx.NewBuffer(cfg.Cache.Size)
	buf.SetEcho(true) // systemd/PM2/stdout vê sync e rede
	log.Printf("BuscaLogo Registry Node (home=%s)", home)
	buf.Infof("registry", "Registry Node iniciando (home=%s)", home)
	buf.Infof("ca", "raízes embutidas (SHA-256): %s", strings.Join(ca.EmbeddedRootFingerprints(), ", "))
	buf.Infof("registry", "API: http://%s", cfg.API.Listen)
	buf.Infof("registry", "modo: Ygg + ledger/gossip + sites + DNS (sem scraper/CouchDB/P2P busca)")
	buf.Infof("registry", "logs: journalctl -u buscalogo-registry -f | pm2 logs | curl http://%s/api/logs/recent?n=50", cfg.API.Listen)

	cdns := coredns.New(cfg, buf)
	ygg := yggdrasil.New(cfg, buf)

	// Garante binário Ygg embutido/extraído ANTES de subir a mesh.
	yggBin, err := ygg.BinaryPath()
	if err != nil {
		log.Fatalf("Yggdrasil binário: %v (rode 'make assets' em buscalogo-lauche)", err)
	}
	buf.Infof("registry", "Yggdrasil binary: %s", yggBin)
	log.Printf("Yggdrasil será iniciado — no 1º boot gera identidade e IPv6 estável (grave em ygg.ip para os Agents)")

	dnsMgr := dns.NewManager(cfg, buf, cdns)
	sitesMgr := sites.New(cfg, buf)

	var ledgerEng *ledger.Engine
	var domainGossip *p2pdomain.Service
	st, err := store.Open(cfg.Registry.Engine, cfg.Registry.Path)
	if err != nil {
		log.Fatalf("registry store: %v", err)
	}
	ledgerEng = ledger.NewEngine(st, buf)
	ledgerEng.SetOnHostsWrite(func(path string) {
		buf.Infof("ledger", "hosts atualizado: %s", path)
		if cfg.DNS.Enabled {
			_, _ = cdns.WriteCorefile()
		}
	})
	if err := emissor.Connect(ledgerEng); err != nil {
		buf.Warnf("registry", "política de domínios: %v", err)
	}
	if _, err := st.WriteHostsFile(); err != nil {
		buf.Warnf("registry", "hosts: %v", err)
	}
	domainGossip = p2pdomain.New(ledgerEng, buf, cfg.Registry.GossipTopic, cfg.Registry.ListenPort)
	domainGossip.SetRole(p2pdomain.RoleRegistry)
	domainGossip.SetPeerHealth(p2pdomain.PeerHealth{
		StaleAfter:   config.ParseDurationDefault(cfg.Registry.PeerStaleAfter, 5*time.Minute),
		OfflineAfter: config.ParseDurationDefault(cfg.Registry.PeerOfflineAfter, time.Hour),
		PruneAfter:   config.ParseDurationDefault(cfg.Registry.PeerPruneAfter, 24*time.Hour),
	})
	domainGossip.SetExchangeInterval(config.ParseDurationDefault(cfg.Registry.PeerExchangeInterval, 30*time.Second))
	domainGossip.SetBootstrapURL(cfg.Registry.BootstrapURL)
	domainGossip.SetYggPeersFn(func() []string {
		return ygg.PeerAddresses()
	})
	domainGossip.SetStaticPeers(cfg.Registry.StaticPeers)
	if n, err := domainGossip.ApplyBootstrapHTTP(context.Background()); err != nil {
		buf.Warnf("registry", "bootstrap HTTP (%s): %v — usando static_peers / descoberta", cfg.Registry.BootstrapURL, err)
	} else if n > 0 {
		buf.Infof("registry", "bootstrap HTTP: %d registries de %s", n, cfg.Registry.BootstrapURL)
	} else if strings.TrimSpace(cfg.Registry.BootstrapURL) != "" && cfg.Registry.BootstrapURL != "off" {
		buf.Infof("registry", "bootstrap HTTP: lista vazia em %s — fallback rede", cfg.Registry.BootstrapURL)
	}

	caDir := ca.DirForHome(home)
	allowGen := cfg.CA.GenerateIfMissing || os.Getenv("BUSCALOGO_CA_GENERATE") == "1"
	var caAuth *ca.Authority
	var errCA error
	if allowGen {
		caAuth, errCA = ca.EnsureRootAllowGenerate(caDir)
		if errCA == nil {
			buf.Warnf("ca", "CA gerada/carregada com generate_if_missing — use UMA raiz na malha (fingerprint=%s)", caAuth.FingerprintSHA256())
		}
	} else {
		caAuth, errCA = ca.LoadMeshCA(caDir)
	}
	if errCA != nil {
		buf.Warnf("ca", "sem CA neste nó (%v) — só gossip/ledger; Agents pedem leaf a emissores com rootCA-key", errCA)
		caAuth = nil
	} else if caAuth.CanIssue() {
		buf.Infof("ca", "emissor online em %s (fingerprint=%s)", caDir, caAuth.FingerprintSHA256())
		buf.Infof("ca", "backup da chave: %s/%s — só em registries emissores", caDir, ca.RootKeyName)
		sitesMgr.SetCertIssuer(&ca.LocalIssuer{Auth: caAuth, Buf: buf})
	} else {
		buf.Infof("ca", "rootCA pública em %s (fingerprint=%s) — este nó NÃO assina (sem chave)", caDir, caAuth.FingerprintSHA256())
	}

	updater := update.NewProduct(cfg, buf, update.ProductRegistry)
	// API completa com serviços opcionais nil (sem scraper/couch/account/p2p).
	srv := api.New(cfg, buf, cdns, ygg, nil, nil, nil, nil, dnsMgr, sitesMgr, updater, ledgerEng, domainGossip)
	if caAuth != nil {
		srv.SetCA(caAuth)
	}
	updater.StartBackground()

	if err := sitesMgr.SyncHosts(); err != nil {
		buf.Warnf("registry", "sites.hosts: %v", err)
	}

	start := func(name string, enabled bool, fn func() error) {
		if !enabled {
			buf.Infof("registry", "%s desabilitado", name)
			return
		}
		if err := fn(); err != nil {
			buf.Errorf("registry", "falha %s: %v", name, err)
		}
	}

	start("Yggdrasil", cfg.Yggdrasil.Enabled, ygg.Start)
	if cfg.Yggdrasil.Enabled {
		time.Sleep(1500 * time.Millisecond)
	}

	if cfg.Yggdrasil.Enabled {
		go func() {
			for i := 0; i < 40; i++ {
				ip := ygg.SelfAddress()
				if ip == "" {
					time.Sleep(500 * time.Millisecond)
					continue
				}
				if err := domainGossip.Start(context.Background(), ip, nil, cfg.Registry.BootstrapPeers); err != nil {
					buf.Errorf("registry", "p2pdomain: %v", err)
					return
				}
				writeBootstrapFile(buf, ygg, domainGossip)
				time.Sleep(2 * time.Second)
				res := domainGossip.SyncNow(context.Background())
				buf.Infof("registry", "sync inicial: connected=%d applied=%d tried=%d peers=%d",
					res.Connected, res.Applied, res.Tried, res.Peers)
				// Reescreve bootstrap após gossip ter addrs.
				writeBootstrapFile(buf, ygg, domainGossip)
				return
			}
			buf.Warnf("registry", "Ygg IPv6 indisponível — bootstrap adiado")
		}()
	}

	start("CoreDNS", cfg.DNS.Enabled, cdns.Start)
	if err := sitesMgr.Start(); err != nil {
		buf.Errorf("registry", "sites: %v", err)
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil {
			buf.Errorf("registry", "API: %v", err)
		}
	}()

	panel := "http://" + cfg.API.Listen
	log.Printf("registry pronto — painel %s", panel)
	log.Printf("bootstrap: cat $BUSCALOGO_HOME/data/registry-bootstrap.txt")
	buf.Infof("registry", "painel %s", panel)

	go statusTicker(buf, ygg, domainGossip, ledgerEng)

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	<-sigs

	buf.Infof("registry", "encerrando...")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	_ = sitesMgr.Stop()
	_ = cdns.Stop()
	_ = domainGossip.Stop()
	_ = ygg.Stop()
	_ = ledgerEng.Close() // por último: espera o motor, que pode estar refazendo o registro
	buf.Infof("registry", "encerrado")
}

// statusTicker resume a rede a cada minuto (visível no PM2).
func statusTicker(buf *logx.Buffer, ygg *yggdrasil.Service, gossip *p2pdomain.Service, eng *ledger.Engine) {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for range t.C {
		ip := ygg.SelfAddress()
		st := map[string]any{}
		if gossip != nil {
			st = gossip.Status()
		}
		domains := 0
		if eng != nil {
			if list, err := eng.Store().ListDNS(); err == nil {
				domains = len(list)
			}
		}
		buf.Infof("registry", "rede: ygg=%s peers=%v known=%v registries=%v online=%v serve_events=%v sync_events=%v domains=%d last_serve=%v",
			ip,
			st["peers"], st["known_agents"], st["known_registries"], st["registries_online"],
			st["serve_events"], st["sync_events"],
			domains, st["last_serve"])
	}
}

func writeBootstrapFile(buf *logx.Buffer, ygg *yggdrasil.Service, gossip *p2pdomain.Service) {
	dataDir, err := paths.Data()
	if err != nil {
		return
	}
	ip := ygg.SelfAddress()
	if ip == "" {
		return
	}
	port := 4401
	discover := port + 1
	st := map[string]any{}
	if gossip != nil {
		st = gossip.Status()
		if p, ok := st["port"].(int); ok && p > 0 {
			port = p
			discover = port + 1
		}
	}
	var addrs string
	if raw, ok := st["addrs"].([]string); ok && len(raw) > 0 {
		for _, a := range raw {
			addrs += a + "\n"
		}
	}
	peerID, _ := st["peer_id"].(string)
	body := fmt.Sprintf(`# BuscaLogo Registry bootstrap
# Compile Agents with:
#   go build -ldflags "-X buscalogo-agent/internal/config.DefaultRegistryYggIP=%s" ./cmd/agent
#
YGG_IP=%s
DISCOVER_PORT=%d
LIBP2P_PORT=%d
PEER_ID=%s
ADDRS=
%s
`, ip, ip, discover, port, peerID, addrs)

	path := filepath.Join(dataDir, "registry-bootstrap.txt")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		buf.Warnf("registry", "bootstrap file: %v", err)
		return
	}
	buf.Infof("registry", "bootstrap escrito: %s (Ygg=%s)", path, ip)
	log.Printf("REGISTRY BOOTSTRAP Ygg IPv6 = %s (discover :%d)", ip, discover)
}
