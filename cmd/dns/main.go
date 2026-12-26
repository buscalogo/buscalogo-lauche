// buscalogo-dns é o cliente base da rede BuscaLogo: só o necessário para USAR a rede.
//
// Sobe a mesh Yggdrasil, sincroniza o ledger de domínios (somente leitura) e resolve
// .bl / .lo pelo CoreDNS local, além de instalar a rootCA para o HTTPS dos sites.
// Não tem conta, scraper, CouchDB, busca P2P nem hospedagem — quem quiser contribuir
// instala o Agent completo (cmd/agent).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"buscalogo-agent/internal/api"
	"buscalogo-agent/internal/ca"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/dns"
	"buscalogo-agent/internal/dono"
	"buscalogo-agent/internal/emissor"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/navegador"
	"buscalogo-agent/internal/p2pdomain"
	"buscalogo-agent/internal/paths"
	"buscalogo-agent/internal/selfupdate"
	"buscalogo-agent/internal/singleinstance"
	"buscalogo-agent/internal/store"
	"buscalogo-agent/internal/system"
	"buscalogo-agent/internal/tray"
	"buscalogo-agent/internal/yggdrasil"
)

func main() {
	log.SetFlags(log.Ltime)
	noTrust := flag.Bool("no-trust", false, "não instala a rootCA no sistema nem nos navegadores/apps do usuário")
	noSetup := flag.Bool("no-setup", false, "não pede privilégio: não concede TUN ao Yggdrasil nem aponta o DNS do sistema para o BuscaLogo")
	noTray := flag.Bool("no-tray", false, "roda sem ícone na bandeja (servidor/headless)")
	systemSetup := flag.Bool("system-setup", false, "instalador (root): prepara DNS do sistema, privilégio de rede e rootCA, e sai")
	systemTeardown := flag.Bool("system-teardown", false, "desinstalador (root): desfaz DNS do sistema e remove a rootCA, e sai")
	userTrust := flag.Bool("user-trust", false, "instala a rootCA nos navegadores/apps do usuário atual, imprime o estado em JSON e sai")
	trustStatus := flag.Bool("trust-status", false, "imprime em JSON onde a rootCA já é confiável e sai")
	waitReady := flag.Duration("wait-ready", 0, "instalador: espera até este tempo o sistema resolver buscalogo.bl (sai com 0 se resolveu)")
	updating := flag.Bool("update", false, "com -system-setup: atualização, mantém o DNS desligado se a pessoa desligou")
	applyUpdate := flag.String("apply-update", "", "uso interno: instala a atualização descrita neste arquivo e sai")
	platform := platformFlags()
	flag.Parse()

	// Modos de linha de comando: não sobem serviço nenhum.
	switch {
	case *trustStatus:
		printTrustState(nil)
		return
	case *userTrust:
		os.Exit(runUserTrust())
	case *applyUpdate != "":
		if err := selfupdate.Apply(*applyUpdate); err != nil {
			log.Fatalf("atualização: %v", err)
		}
		return
	case *systemSetup:
		os.Exit(runSystemSetup(*updating))
	case *systemTeardown:
		os.Exit(runSystemTeardown())
	case *waitReady > 0:
		os.Exit(runWaitReady(*waitReady))
	}
	if platform.run(clientOptions{noTrust: *noTrust, noSetup: *noSetup, noTray: *noTray}) {
		return
	}
	runClient(clientOptions{noTrust: *noTrust, noSetup: *noSetup, noTray: *noTray}, nil)
}

type clientOptions struct {
	noTrust, noSetup, noTray bool
}

// runClient sobe a rede e bloqueia até sair pela bandeja, por sinal ou por stop (serviço Windows).
func runClient(o clientOptions, stop <-chan struct{}) {
	noTrust, noSetup, noTray := &o.noTrust, &o.noSetup, &o.noTray

	// Como serviço do sistema (root): sem bandeja e sem mexer em navegador — isso é de cada
	// usuário, e o app desktop chama "-user-trust" na sessão dele.
	asService := system.IsRoot()
	if asService {
		*noTray = true
	}

	home, err := paths.Home()
	if err != nil {
		log.Fatalf("home: %v", err)
	}
	unlock, err := singleinstance.Lock(home)
	if err != nil {
		log.Fatalf("instância: %v — já existe um BuscaLogo (Agent ou DNS) rodando neste diretório", err)
	}
	defer unlock()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if err := cfg.ApplyDNSClientDefaults(); err != nil {
		log.Fatalf("perfil dns: %v", err)
	}

	buf := logx.NewBuffer(cfg.Cache.Size)
	buf.SetEcho(true)
	log.Printf("BuscaLogo DNS (home=%s)", home)
	buf.Infof("dns-client", "BuscaLogo DNS iniciando (home=%s)", home)
	buf.Infof("ca", "raízes embutidas (SHA-256): %s", strings.Join(ca.EmbeddedRootFingerprints(), ", "))
	buf.Infof("dns-client", "perfil: mesh Ygg + ledger (leitura) + DNS .bl/.lo + rootCA — sem conta, scraper, busca P2P ou sites")
	buf.Infof("dns-client", "painel: http://%s", cfg.API.Listen)
	buf.Infof("dns-client", "resolver: %s:%d (modo=%s)", cfg.DNS.Listen, cfg.DNS.Port, cfg.DNS.Mode)

	// Este nó não hospeda sites: um sites.hosts antigo (de um Agent completo no mesmo
	// diretório) apontaria domínios para 127.0.0.1, onde nada responde.
	if p, err := paths.SitesHostsFile(); err == nil {
		if _, statErr := os.Stat(p); statErr == nil {
			if err := os.WriteFile(p, nil, 0o644); err != nil {
				buf.Warnf("dns-client", "limpar sites.hosts: %v", err)
			}
		}
	}

	cdns := newResolver(cfg, buf)
	ygg := yggdrasil.New(cfg, buf)
	dnsMgr := dns.NewManager(cfg, buf, cdns)

	engine := cfg.Registry.Engine
	if engine != "sqlite" {
		engine = "badger-compact"
	}
	st, err := store.Open(engine, cfg.Registry.Path)
	if err != nil {
		log.Fatalf("ledger store: %v", err)
	}
	ledgerEng := ledger.NewEngine(st, buf)
	ledgerEng.SetOnHostsWrite(func(path string) {
		buf.Infof("ledger", "hosts atualizado: %s", path)
		_, _ = cdns.WriteCorefile()
	})
	if err := emissor.Connect(ledgerEng); err != nil {
		buf.Warnf("dns-client", "política de domínios: %v", err)
	}
	if _, err := st.WriteHostsFile(); err != nil {
		buf.Warnf("dns-client", "hosts do ledger: %v", err)
	}

	gossip := p2pdomain.New(ledgerEng, buf, cfg.Registry.GossipTopic, cfg.Registry.ListenPort)
	gossip.SetBootstrapURL(cfg.Registry.BootstrapURL)
	gossip.SetYggPeersFn(func() []string { return ygg.PeerAddresses() })
	gossip.SetStaticPeers(cfg.Registry.StaticPeers)
	if n, err := gossip.ApplyBootstrapHTTP(context.Background()); err != nil {
		buf.Warnf("dns-client", "bootstrap HTTP (%s): %v — usando static_peers / descoberta", cfg.Registry.BootstrapURL, err)
	} else if n > 0 {
		buf.Infof("dns-client", "bootstrap HTTP: %d registries", n)
	}

	// rootCA pública: embutida no binário ou baixada de um registry. Sem chave de conta,
	// este helper nunca pede certificado de site — só a raiz para confiar nos sites alheios.
	caHelper := &ca.AgentHelper{
		Cfg:      cfg,
		Buf:      buf,
		PolicyCA: ca.PolicyCAFrom(ledgerEng),
		Resolve: func() []string {
			var urls []string
			seen := map[string]bool{}
			for _, p := range gossip.ListRegistries() {
				ip := strings.TrimSpace(p.YggIP)
				if ip == "" || seen[ip] {
					continue
				}
				seen[ip] = true
				urls = append(urls, ca.BaseURLFromYgg(ip, 9970))
			}
			return urls
		},
	}
	// O cache em disco é regravado só com as raízes embutidas (RootPEM). A confiança dos apps é
	// conferida antes, porque uma raiz estranha nesse arquivo é o sinal para reinstalar.
	appsOK := *noTrust || asService || ca.AppTrustInstalled()
	_ = caHelper.RootPEM()
	if asService && !*noTrust {
		go func() {
			if ca.SystemTrustInstalled() {
				return
			}
			if pem, err := caHelper.EnsureRoot(); err == nil && len(pem) > 0 {
				if err := ca.InstallSystemTrust(buf, ca.TrustedRoots(pem)...); err != nil {
					buf.Warnf("ca", "rootCA no trust store do sistema: %v", err)
				}
			}
		}()
	} else if !*noTrust {
		go func() {
			st := ca.CurrentTrustState()
			if st.Complete() && appsOK {
				return
			}
			// Dependência (certutil) só é instalada sozinha na primeira execução, para não
			// pedir senha a cada boot; depois disso fica no menu da bandeja / painel.
			_ = installTrust(buf, caHelper, firstTrustAttempt())
		}()
	}

	srv := api.New(cfg, buf, cdns, ygg, nil, nil, nil, nil, dnsMgr, nil, nil, ledgerEng, gossip)
	srv.SetProfile(api.ProfileDNS)
	srv.SetRootProvider(caHelper.RootPEM)
	if data, err := paths.Data(); err == nil {
		srv.SetOwnerKeys(dono.New(data))
	}
	if asService {
		if dir, err := paths.UpdatesDir(); err != nil {
			buf.Warnf("atualizacao", "diretório: %v", err)
		} else {
			upd := selfupdate.New(selfupdate.Options{
				Dir:     dir,
				APIURL:  "http://" + cfg.API.Listen,
				Enabled: func() bool { return cfg.Update.EnabledOrDefault() }, // lê a cada uso: muda pelo painel
				Buf:     buf,
			})
			srv.SetSelfUpdater(upd)
			go upd.Run(context.Background())
		}
	}

	// Sem cap_net_admin o Yggdrasil não cria o TUN e fica em loop de queda.
	if !*noSetup {
		ensureYggPrivilege(buf, ygg)
	}
	if err := ygg.Start(); err != nil {
		buf.Errorf("dns-client", "falha ao iniciar Yggdrasil: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)

	go func() {
		for i := 0; i < 120; i++ {
			ip := ygg.SelfAddressReady()
			if ip == "" {
				time.Sleep(time.Second)
				continue
			}
			if err := gossip.Start(context.Background(), ip, nil, cfg.Registry.BootstrapPeers); err != nil {
				buf.Warnf("dns-client", "ledger gossip: %v (tentativa %d)", err, i+1)
				time.Sleep(time.Second)
				continue
			}
			time.Sleep(3 * time.Second)
			res := gossip.SyncNow(context.Background())
			buf.Infof("dns-client", "sync inicial do ledger: connected=%d applied=%d tried=%d peers=%d",
				res.Connected, res.Applied, res.Tried, res.Peers)
			return
		}
		buf.Warnf("dns-client", "Ygg sem IPv6/TUN — domínios .bl/.lo não serão resolvidos até a mesh subir")
	}()

	if err := cdns.Start(); err != nil {
		buf.Errorf("dns-client", "falha ao iniciar CoreDNS: %v", err)
	} else {
		time.Sleep(500 * time.Millisecond)
		dnsMgr.EnsureSystemIntegration()
		// O cliente só serve para alguma coisa se o sistema consultar o resolver dele:
		// na primeira execução passa do modo local (:5333) para o modo sistema (:53).
		// Como serviço quem faz isso é o instalador: reiniciar não desfaz a escolha da pessoa.
		if !*noSetup && !asService && cfg.DNS.Mode != "system" {
			if err := dnsMgr.EnableSystem(); err != nil {
				buf.Warnf("dns-client", "DNS do sistema não configurado (%v) — ative em DNS → Usar no sistema, ou rode com privilégio", err)
			} else {
				buf.Infof("dns-client", "DNS do sistema apontado para o BuscaLogo — .bl/.lo resolvem em qualquer aplicativo")
			}
		}
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil {
			buf.Errorf("dns-client", "API: %v", err)
		}
	}()
	log.Printf("BuscaLogo DNS pronto — painel http://%s", cfg.API.Listen)

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	if stop != nil {
		go func() {
			<-stop
			sigs <- syscall.SIGTERM
		}()
	}

	shutdown := func() {
		buf.Infof("dns-client", "encerrando...")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = cdns.Stop()
		_ = gossip.Stop()
		_ = ygg.Stop()
		_ = ledgerEng.Close() // por último: espera o motor, que pode estar refazendo o registro
		buf.Infof("dns-client", "encerrado")
	}

	if *noTray || !tray.DesktopAvailable() {
		buf.Infof("dns-client", "sem bandeja (headless) — encerre com Ctrl+C / SIGTERM")
		<-sigs
		shutdown()
		return
	}

	if env := tray.CheckEnvironment(); !env.OK {
		buf.Warnf("dns-client", "o ícone da bandeja pode não aparecer: %s — %s", env.Warning, env.Details)
	}
	go func() {
		<-sigs
		tray.QuitDNSClient()
	}()
	quitAsked := tray.RunDNSClient(tray.DNSClientOptions{
		PanelURL:  "http://" + cfg.API.Listen,
		HomeURL:   "https://buscalogo.bl/",
		Buf:       buf,
		YggStatus: ygg.Status,
		DNSStatus: cdns.Status,
		MeshAddr:  ygg.SelfAddressReady,
		DNSMode:   func() string { return cfg.DNS.Mode },
		Domains: func() int {
			list, err := ledgerEng.Store().ListDNS()
			if err != nil {
				return 0
			}
			return len(list)
		},
		TrustOK: func() bool { return ca.CurrentTrustState().Complete() },
		InstallTrust: func() error {
			// Pedido explícito do usuário: instala também o que faltar (certutil).
			return installTrust(buf, caHelper, true)
		},
		RestartNetwork: func() {
			if err := ygg.Restart(); err != nil {
				buf.Errorf("dns-client", "reiniciar Yggdrasil: %v", err)
			}
			time.Sleep(1500 * time.Millisecond)
			if err := cdns.Restart(); err != nil {
				buf.Errorf("dns-client", "reiniciar CoreDNS: %v", err)
			}
		},
	})
	if !quitAsked {
		buf.Warnf("dns-client", "bandeja indisponível neste ambiente — seguindo sem ícone")
		<-sigs
	}
	shutdown()
}

// firstTrustAttempt devolve true só na primeira chamada de todas (marca em data/certs).
func firstTrustAttempt() bool {
	dir, err := paths.Certs()
	if err != nil {
		return false
	}
	marker := filepath.Join(dir, ".trust-setup-attempted")
	if _, err := os.Stat(marker); err == nil {
		return false
	}
	_ = os.WriteFile(marker, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
	return true
}

// ensureYggPrivilege concede cap_net_admin/cap_net_raw ao binário do Yggdrasil (uma vez).
func ensureYggPrivilege(buf *logx.Buffer, ygg *yggdrasil.Service) {
	binary, err := ygg.BinaryPath()
	if err != nil {
		buf.Warnf("dns-client", "binário yggdrasil: %v", err)
		return
	}
	if system.HasCapContains(binary, "cap_net_admin") {
		return
	}
	if err := system.SetCapNet(buf, binary); err != nil {
		buf.Warnf("dns-client", "sem privilégio para criar o TUN (%v) — a mesh não sobe; conceda em Rede → Configurar privilégio", err)
		return
	}
	buf.Infof("dns-client", "privilégio de rede (TUN) concedido ao Yggdrasil")
}

// installTrust coloca a rootCA no trust store do sistema, no NSS dos navegadores e nos
// apps do usuário, para o HTTPS dos sites .bl/.lo abrir sem aviso de certificado.
func installTrust(buf *logx.Buffer, h *ca.AgentHelper, installDeps bool) error {
	pem, err := h.EnsureRoot()
	if err != nil || len(pem) == 0 {
		buf.Warnf("ca", "rootCA indisponível — HTTPS .bl/.lo vai mostrar aviso até sincronizar: %v", err)
		return fmt.Errorf("rootCA indisponível: %w", err)
	}
	st, err := ca.InstallEverywhere(buf, ca.TrustedRoots(pem), installDeps)
	if err != nil {
		buf.Warnf("ca", "instalação da rootCA incompleta: %v", err)
	}
	buf.Infof("ca", "rootCA: sistema=%v navegadores=%v apps=%v — reinicie o navegador para valer", st.System, st.Browsers, st.Apps)
	return err
}

// printTrustState imprime o estado de confiança da rootCA em JSON (consumido pelo app desktop).
func printTrustState(err error) {
	st := ca.CurrentTrustState()
	out := map[string]any{"system": st.System, "browsers": st.Browsers, "apps": st.Apps, "complete": st.Complete()}
	if err != nil {
		out["error"] = err.Error()
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}

// runUserTrust instala a rootCA no NSS dos navegadores e nos apps do usuário atual.
// Não pede privilégio: o certutil vem como dependência do pacote e a parte do sistema
// já foi feita pelo instalador.
func runUserTrust() int {
	roots := ca.EmbeddedRootsPEM()
	if len(roots) == 0 {
		printTrustState(fmt.Errorf("rootCA não embutida neste binário"))
		return 1
	}
	_, err := ca.InstallUserTrust(nil, roots...)
	printTrustState(err)
	if err != nil {
		return 1
	}
	return 0
}

// setupServices carrega a config no perfil só-DNS e devolve o necessário para os modos de instalador.
func setupServices() (*config.Config, *logx.Buffer, *yggdrasil.Service, *dns.Manager, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := cfg.ApplyDNSClientDefaults(); err != nil {
		return nil, nil, nil, nil, err
	}
	buf := logx.NewBuffer(256)
	buf.SetEcho(true)
	return cfg, buf, yggdrasil.New(cfg, buf), dns.NewManager(cfg, buf, newResolver(cfg, buf)), nil
}

// runSystemSetup faz, de uma vez e como root, tudo o que exige privilégio: assim o usuário
// final não vê pedido de senha e o DNS já funciona quando o serviço sobe.
func runSystemSetup(updating bool) int {
	if !system.IsRoot() {
		fmt.Fprintln(os.Stderr, "system-setup precisa de root/Administrador")
		return 1
	}
	if err := platformBeforeSetup(); err != nil {
		fmt.Fprintln(os.Stderr, "preparar diretório de dados:", err)
		return 1
	}
	cfg, buf, ygg, dnsMgr, err := setupServices()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		return 1
	}
	buf.Infof("setup", "preparando o sistema (home=%s)", cfg.Path())
	failed := false
	ensureYggPrivilege(buf, ygg)
	if updating && cfg.DNS.Mode != "system" {
		buf.Infof("setup", "DNS do sistema mantido como a pessoa deixou (desligado)")
	} else if err := dnsMgr.SetupSystem(); err != nil {
		buf.Errorf("setup", "DNS do sistema: %v", err)
		failed = true
	} else {
		buf.Infof("setup", "DNS do sistema apontado para o BuscaLogo")
	}
	if roots := ca.EmbeddedRootsPEM(); len(roots) > 0 {
		if err := ca.InstallSystemTrust(buf, roots...); err != nil {
			buf.Errorf("setup", "rootCA no sistema: %v", err)
			failed = true
		} else {
			buf.Infof("setup", "rootCA instalada no trust store do sistema")
		}
	} else {
		buf.Warnf("setup", "rootCA não embutida — HTTPS .bl/.lo vai dar aviso")
	}
	if err := navegador.EnableFirefox(); err != nil {
		buf.Warnf("setup", "Firefox não vai reconhecer .bl/.lo sem http://: %v", err)
	}
	if err := platformAfterSetup(); err != nil {
		buf.Errorf("setup", "serviço: %v", err)
		failed = true
	}
	if failed {
		return 1
	}
	return 0
}

// runWaitReady confirma, pelo resolvedor do próprio sistema, que um navegador já abriria
// um site da rede.
func runWaitReady(limit time.Duration) int {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		ips, err := net.DefaultResolver.LookupHost(ctx, "buscalogo.bl")
		cancel()
		if err == nil && len(ips) > 0 {
			fmt.Println("buscalogo.bl ->", ips[0])
			return 0
		}
		time.Sleep(time.Second)
	}
	fmt.Fprintln(os.Stderr, "buscalogo.bl ainda não resolve")
	return 1
}

// runSystemTeardown devolve o sistema ao estado anterior (remoção do pacote).
func runSystemTeardown() int {
	if !system.IsRoot() {
		fmt.Fprintln(os.Stderr, "system-teardown precisa de root/Administrador")
		return 1
	}
	svcErr := platformBeforeTeardown()
	_, buf, _, dnsMgr, err := setupServices()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		return 1
	}
	code := 0
	if svcErr != nil {
		buf.Warnf("teardown", "serviço: %v", svcErr)
		code = 1
	}
	if err := dnsMgr.TeardownSystem(); err != nil {
		buf.Warnf("teardown", "resolvedor do sistema: %v", err)
		code = 1
	}
	if err := navegador.DisableFirefox(); err != nil {
		buf.Warnf("teardown", "ajuste do Firefox: %v", err)
	}
	if err := ca.UninstallSystemTrust(buf); err != nil {
		buf.Warnf("teardown", "rootCA do sistema: %v", err)
		code = 1
	}
	return code
}
