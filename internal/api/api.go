package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"buscalogo-agent/frontend"
	"buscalogo-agent/internal/account"
	"buscalogo-agent/internal/autostart"
	"buscalogo-agent/internal/ca"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/coredns"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/dns"
	"buscalogo-agent/internal/dono"
	"buscalogo-agent/internal/extension"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/netcheck"
	"buscalogo-agent/internal/openurl"
	"buscalogo-agent/internal/p2p"
	"buscalogo-agent/internal/p2pdomain"
	"buscalogo-agent/internal/paths"
	"buscalogo-agent/internal/scraper"
	"buscalogo-agent/internal/selfupdate"
	"buscalogo-agent/internal/sites"
	"buscalogo-agent/internal/system"
	"buscalogo-agent/internal/tray"
	"buscalogo-agent/internal/update"
	"buscalogo-agent/internal/version"
	"buscalogo-agent/internal/yggdrasil"
)

type Server struct {
	cfg       *config.Config
	buf       *logx.Buffer
	coredns   *coredns.Service
	ygg       *yggdrasil.Service
	couchdb   *couchdb.Service
	scraper   *scraper.Service
	account   *account.Service
	p2p       *p2p.Connector
	dns       *dns.Manager
	sites     *sites.Manager
	updater   *update.Service
	ledger    *ledger.Engine
	p2pdomain *p2pdomain.Service
	ca        *ca.Authority
	srv       *http.Server
	ln        net.Listener  // porta já reservada; nil = o ListenAndServe abre
	fim       chan struct{} // fechado no Shutdown: encerra o registro ao vivo
	fimOnce   sync.Once
	encerrar  func() // encerra o programa inteiro; nil = a própria API para os serviços
	// profile identifica o produto ("" = Agent completo, "dns" = cliente só-DNS).
	profile string
	// rootPEM fornece a rootCA pública quando não há Authority nem gerenciador de sites.
	rootPEM func() []byte

	// selfUpdater atualiza o cliente só-DNS (nil nos outros produtos).
	selfUpdater *selfupdate.Updater
	// owner guarda a chave dos domínios no cliente só-DNS; no Agent quem assina é a conta.
	owner *dono.Store

	sitesMu    sync.Mutex
	portsMu    sync.Mutex
	portsCache netcheck.Summary
	portsAt    time.Time
}

func New(cfg *config.Config, buf *logx.Buffer, cdns *coredns.Service, y *yggdrasil.Service, cdb *couchdb.Service, scr *scraper.Service, acct *account.Service, p2pConn *p2p.Connector, d *dns.Manager, sm *sites.Manager, upd *update.Service, eng *ledger.Engine, domainGossip *p2pdomain.Service) *Server {
	s := &Server{cfg: cfg, buf: buf, coredns: cdns, ygg: y, couchdb: cdb, scraper: scr, account: acct, p2p: p2pConn, dns: d, sites: sm, updater: upd, ledger: eng, p2pdomain: domainGossip, fim: make(chan struct{})}
	if upd != nil {
		upd.SetOnInstalled(func() {
			daemon, err := paths.DaemonExecutable()
			if err != nil {
				s.buf.Errorf("update", "daemon para reinício: %v", err)
				return
			}
			s.restartAgent(daemon)
		})
	}
	mux := http.NewServeMux()
	s.routes(mux)
	s.srv = &http.Server{
		Addr:              cfg.API.Listen,
		Handler:           s.hostGuard(s.corsLocal(s.mutationAuth(s.secretGate(s.profileGate(mux))))),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return s
}

// hostGuard rejeita requisições cujo Host header não corresponde ao endereço
// de escuta da API. Isso previne ataques de DNS rebinding, onde um site
// malicioso resolve seu domínio para 127.0.0.1 e faz o navegador do usuário
// atacar a API local.
func (s *Server) hostGuard(next http.Handler) http.Handler {
	listen := s.cfg.API.Listen
	// Registry público escuta em 0.0.0.0 — não aplicar rebinding guard estrito.
	if strings.HasPrefix(listen, "0.0.0.0:") || strings.HasPrefix(listen, "[::]:") || strings.HasPrefix(listen, ":") {
		return next
	}
	allowed := make(map[string]bool)
	_, port, _ := strings.Cut(listen, ":")
	for _, h := range []string{"127.0.0.1", "localhost", "::1"} {
		allowed[fmt.Sprintf("%s:%s", h, port)] = true
	}
	allowed[listen] = true
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.Host] {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// corsLocal deixa o app desktop e as extensões do navegador lerem a API. Páginas *.bl e *.lo só
// leem o que openToWeb lista.
func (s *Server) corsLocal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		switch {
		case !isAllowedCORSOrigin(origin):
		case !webOrigin(r):
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		case openToWeb(r.URL.Path):
			// Página de um site da rede: só as rotas públicas, e sem a sessão da pessoa.
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// apiExposed indica se a API escuta fora de loopback (VPS/registry).
func (s *Server) apiExposed() bool {
	listen := strings.TrimSpace(s.cfg.API.Listen)
	if listen == "" {
		return false
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return strings.HasPrefix(listen, "0.0.0.0:") ||
			strings.HasPrefix(listen, "[::]:") ||
			strings.HasPrefix(listen, ":")
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		return true
	case "127.0.0.1", "localhost", "::1":
		return false
	default:
		return true
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		return ""
	}
	const prefix = "Bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return ""
}

func (s *Server) tokenOK(r *http.Request) bool {
	tok := strings.TrimSpace(s.cfg.API.Token)
	if tok == "" {
		return false
	}
	got := bearerToken(r)
	if len(got) != len(tok) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1
}

func (s *Server) mutationPublicPath(path string) bool {
	switch path {
	case "/api/account/login", "/api/account/register", "/api/account/import",
		"/api/ca/issue", "/api/registry/event": // Agents na malha pedem leaf com prova Ed25519 (sem sessão)
		return true
	default:
		return false
	}
}

// reparoPath é a saída de quem não consegue entrar porque o banco não abre: no painel deste
// computador, dispensa a sessão.
const reparoPath = "/api/couchdb/repair"

// mutationAuth exige Bearer (api.token) ou sessão de conta para mutações
// quando a API está exposta fora de loopback.
func (s *Server) mutationAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !s.apiExposed() {
			next.ServeHTTP(w, r)
			return
		}
		if s.mutationPublicPath(r.URL.Path) || r.URL.Path == reparoPath && s.fromPanel(r) {
			next.ServeHTTP(w, r)
			return
		}
		if s.tokenOK(r) || s.accountFromRequest(r) != nil {
			next.ServeHTTP(w, r)
			return
		}
		writeErr(w, http.StatusUnauthorized, "unauthorized: configure api.token ou faça login")
	})
}

func isAllowedCORSOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "chrome-extension", "moz-extension":
		return true
	case "http", "https":
		host := strings.ToLower(u.Hostname())
		switch host {
		case "127.0.0.1", "localhost", "::1":
			return true
		}
		return ledger.HasAllowedTLD(host)
	default:
		return false
	}
}

// isLocalOrigin mantido para callers legados; preferir isAllowedCORSOrigin.
func isLocalOrigin(origin string) bool {
	return isAllowedCORSOrigin(origin)
}

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/network/ports", s.handleNetworkPorts)
	mux.HandleFunc("POST /api/service/{name}/{action}", s.handleService)
	mux.HandleFunc("GET /api/logs/recent", s.handleLogsRecent)
	mux.HandleFunc("GET /api/logs/stream", s.handleLogsStream)
	mux.HandleFunc("GET /api/config", s.handleGetConfig)
	mux.HandleFunc("PUT /api/config", s.handlePutConfig)
	mux.HandleFunc("POST /api/dns/enable-system", s.handleDNSEnable)
	mux.HandleFunc("POST /api/dns/disable-system", s.handleDNSDisable)
	mux.HandleFunc("GET /api/dns/status", s.handleDNSStatus)
	mux.HandleFunc("POST /api/dns/upstream", s.handleDNSUpstreamAdd)
	mux.HandleFunc("DELETE /api/dns/upstream/{server}", s.handleDNSUpstreamRemove)
	mux.HandleFunc("POST /api/yggdrasil/setup-priv", s.handleYggPriv)
	mux.HandleFunc("GET /api/yggdrasil/info", s.handleYggInfo)
	mux.HandleFunc("GET /api/yggdrasil/identity", s.handleYggExportIdentity)
	mux.HandleFunc("POST /api/yggdrasil/identity", s.handleYggImportIdentity)
	mux.HandleFunc("GET /api/couchdb/info", s.handleCouchInfo)
	mux.HandleFunc("POST /api/couchdb/regenerate-password", s.handleCouchRegeneratePassword)
	mux.HandleFunc("POST /api/couchdb/repair", s.handleCouchRepair)
	mux.HandleFunc("GET /api/scraper/info", s.handleScraperInfo)
	mux.HandleFunc("GET /api/scraper/tasks", s.handleScraperTasks)
	mux.HandleFunc("POST /api/scraper/tasks", s.handleScraperAddTask)
	mux.HandleFunc("POST /api/scraper/batch", s.handleScraperBatch)
	mux.HandleFunc("GET /api/scraper/stats", s.handleScraperStats)
	mux.HandleFunc("GET /api/scraper/config", s.handleScraperGetConfig)
	mux.HandleFunc("POST /api/scraper/config", s.handleScraperSetConfig)
	mux.HandleFunc("POST /api/scraper/start", s.handleScraperStart)
	mux.HandleFunc("POST /api/scraper/stop", s.handleScraperStop)
	mux.HandleFunc("POST /api/scraper/clear", s.handleScraperClear)
	mux.HandleFunc("GET /api/scraper/results", s.handleScraperResults)
	mux.HandleFunc("DELETE /api/scraper/results/{docId}", s.handleScraperDeleteResult)
	mux.HandleFunc("GET /api/scraper/sites", s.handleScraperSites)
	mux.HandleFunc("DELETE /api/scraper/sites/{hostname}", s.handleScraperDeleteSite)
	mux.HandleFunc("DELETE /api/scraper/legacy", s.handleScraperDeleteLegacy)
	mux.HandleFunc("GET /api/scraper/lookup", s.handleScraperLookup)
	mux.HandleFunc("POST /api/account/register", s.handleAccountRegister)
	mux.HandleFunc("POST /api/account/login", s.handleAccountLogin)
	mux.HandleFunc("POST /api/account/logout", s.handleAccountLogout)
	mux.HandleFunc("GET /api/account/me", s.handleAccountMe)
	mux.HandleFunc("GET /api/account/export", s.handleAccountExport)
	mux.HandleFunc("GET /api/dominios", s.handleOwnerList)
	mux.HandleFunc("GET /api/dominios/consulta", s.handleOwnerLookup)
	mux.HandleFunc("POST /api/dominios/registrar", s.ownerAction(s.ownerRegister))
	mux.HandleFunc("POST /api/dominios/endereco", s.ownerAction(s.ownerUpdate))
	mux.HandleFunc("POST /api/dominios/transferir", s.ownerAction(s.ownerTransfer))
	mux.HandleFunc("POST /api/dominios/codigo", s.ownerAction(s.ownerCode))
	mux.HandleFunc("POST /api/dominios/recuperar", s.ownerAction(s.ownerRecover))
	mux.HandleFunc("POST /api/registry/event", s.handleRegistryEvent)
	mux.HandleFunc("GET /autorizar", s.handleAuthorizePage)
	mux.HandleFunc("POST /api/site/autorizar", s.handleAuthorizeSite)
	mux.HandleFunc("GET /api/site/estado", s.siteHandler(false, s.siteState))
	mux.HandleFunc("POST /api/site/registrar", s.siteAction(s.ownerRegister))
	mux.HandleFunc("POST /api/site/endereco", s.siteAction(s.ownerUpdate))
	mux.HandleFunc("POST /api/site/dns", s.siteHandler(true, s.siteSaveDNS))
	mux.HandleFunc("POST /api/site/proxy", s.publishHandler(s.siteSaveProxy))
	mux.HandleFunc("POST /api/site/proxy/remover", s.publishHandler(s.siteRemoveProxy))
	mux.HandleFunc("POST /api/site/proxy/testar", s.publishHandler(s.siteTestProxy))
	mux.HandleFunc("POST /api/site/sair", s.siteHandler(true, s.siteLeave))
	mux.HandleFunc("GET /api/registry/status", s.handleRegistryStatus)
	mux.HandleFunc("GET /api/registry/bootstrap", s.handleRegistryBootstrap)
	mux.HandleFunc("GET /api/registry/peers", s.handleRegistryListPeers)
	mux.HandleFunc("POST /api/registry/peers", s.handleRegistryAddPeer)
	mux.HandleFunc("GET /api/registry", s.handleRegistryList)
	mux.HandleFunc("GET /api/registry/{domain}", s.handleRegistryLookup)
	mux.HandleFunc("POST /api/registry/register", s.handleRegistryRegister)
	mux.HandleFunc("POST /api/registry/sync", s.handleRegistrySync)
	mux.HandleFunc("POST /api/registry/{domain}/update", s.handleRegistryUpdate)
	mux.HandleFunc("POST /api/registry/{domain}/transfer", s.handleRegistryTransfer)
	mux.HandleFunc("GET /api/ca/root", s.handleCARoot)
	mux.HandleFunc("GET /api/ca/status", s.handleCAStatus)
	mux.HandleFunc("POST /api/ca/issue", s.handleCAIssue)
	mux.HandleFunc("POST /api/ca/install-trust", s.handleCAInstallTrust)
	mux.HandleFunc("POST /api/ca/renew", s.handleCARenew)
	mux.HandleFunc("GET /dns-query", s.handleDNSJSON)
	mux.HandleFunc("GET /api/dns-query", s.handleDNSJSON)
	mux.HandleFunc("POST /api/account/import", s.handleAccountImport)
	mux.HandleFunc("GET /api/extension/info", s.handleExtensionInfo)
	mux.HandleFunc("POST /api/extension/open-dir", s.handleExtensionOpenDir)
	mux.HandleFunc("POST /api/extension/launch", s.handleExtensionLaunch)
	mux.HandleFunc("POST /api/extension/open-store", s.handleExtensionOpenStore)
	mux.HandleFunc("POST /api/extension/shortcut", s.handleExtensionShortcut)
	mux.HandleFunc("GET /api/p2p/status", s.handleP2PStatus)
	mux.HandleFunc("GET /api/p2p/test-search", s.handleP2PTestSearch)
	mux.HandleFunc("GET /api/p2p/config", s.handleP2PGetConfig)
	mux.HandleFunc("PUT /api/p2p/config", s.handleP2PPutConfig)
	mux.HandleFunc("POST /api/p2p/config/reset", s.handleP2PResetConfig)
	mux.HandleFunc("POST /api/p2p/restart", s.handleP2PRestart)
	mux.HandleFunc("GET /api/sites", s.handleSitesList)
	mux.HandleFunc("POST /api/sites", s.handleSitesAdd)
	mux.HandleFunc("DELETE /api/sites/{host}", s.handleSitesDelete)
	mux.HandleFunc("POST /api/open-url", s.handleOpenURL)
	mux.HandleFunc("POST /api/web/enable-80", s.handleWebEnable80)
	mux.HandleFunc("POST /api/web/restart", s.handleWebRestart)
	mux.HandleFunc("GET /api/autostart", s.handleGetAutostart)
	mux.HandleFunc("POST /api/autostart/enable", s.handleAutostartEnable)
	mux.HandleFunc("POST /api/autostart/disable", s.handleAutostartDisable)
	mux.HandleFunc("POST /api/shutdown", s.handleShutdown)
	mux.HandleFunc("POST /api/system/restart-network", s.handleSystemRestartNetwork)
	mux.HandleFunc("POST /api/system/restart", s.handleSystemRestartAll)
	mux.HandleFunc("GET /api/version", s.handleVersion)
	mux.HandleFunc("GET /api/dns-update/status", s.handleSelfUpdateStatus)
	mux.HandleFunc("POST /api/dns-update/check", s.handleSelfUpdateCheck)
	mux.HandleFunc("POST /api/dns-update/enabled", s.handleSelfUpdateEnabled)
	mux.HandleFunc("GET /api/update/status", s.handleUpdateStatus)
	mux.HandleFunc("POST /api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /api/update/download", s.handleUpdateDownload)
	mux.HandleFunc("POST /api/update/install", s.handleUpdateInstall)
	mux.HandleFunc("POST /api/update/restart-app", s.handleUpdateRestartApp)
	mux.Handle("/", frontend.Handler())
}

// Listen reserva a porta da API antes de o resto do programa começar.
func Listen(cfg *config.Config) (net.Listener, error) {
	return net.Listen("tcp", listenAddr(cfg))
}

// SetListener entrega a porta reservada por Listen.
func (s *Server) SetListener(ln net.Listener) { s.ln = ln }

// SetShutdown define como /api/shutdown encerra o programa inteiro.
func (s *Server) SetShutdown(fn func()) { s.encerrar = fn }

func listenAddr(cfg *config.Config) string {
	addr := strings.TrimSpace(cfg.API.Listen)
	// Registry com 0.0.0.0 legado: promove a dual-stack para CA/gossip HTTP na mesh Ygg.
	if strings.HasPrefix(addr, "0.0.0.0:") || addr == "0.0.0.0" {
		addr = config.DualStackAPIListen(addr)
		cfg.API.Listen = addr
	}
	return addr
}

func (s *Server) ListenAndServe() error {
	s.srv.Addr = listenAddr(s.cfg)
	s.buf.Infof("api", "API ouvindo em http://%s", s.srv.Addr)
	if s.ln != nil {
		return s.srv.Serve(s.ln)
	}
	return s.srv.ListenAndServe()
}

// Shutdown fecha a API. O registro ao vivo do painel só terminava quando a pessoa fechava a
// janela, e segurava a parada até o fim do prazo; agora é encerrado aqui. O que não terminar
// dentro de ctx é cortado.
func (s *Server) Shutdown(ctx context.Context) error {
	s.fimOnce.Do(func() { close(s.fim) })
	err := s.srv.Shutdown(ctx)
	if err != nil {
		_ = s.srv.Close()
	}
	return err
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, format string, args ...any) {
	writeJSON(w, code, map[string]string{"error": fmt.Sprintf(format, args...)})
}

type statusResp struct {
	Node      config.Node    `json:"node"`
	Version   string         `json:"version"`
	DNSMode   string         `json:"dns_mode"`
	Services  map[string]any `json:"services"`
	System    dns.SystemInfo `json:"system"`
	Web       webInfo        `json:"web"`
	Systray   tray.EnvInfo   `json:"systray"`
	Autostart bool           `json:"autostart"`
	Config    config.Data    `json:"config"`
	Network   any            `json:"network,omitempty"`
	Profile   string         `json:"profile,omitempty"`
}

type webInfo struct {
	Listen         string `json:"listen"`
	Port           int    `json:"port"`
	ActualPort     int    `json:"actual_port"`
	Fallback       bool   `json:"fallback"`
	ExternalListen bool   `json:"external_listen"`
	Running        bool   `json:"running"`
	Error          string `json:"error,omitempty"`
	TLSRunning     bool   `json:"tls_running"`
	TLSPort        int    `json:"tls_port"`
	TLSError       string `json:"tls_error,omitempty"`
	TLSMode        string `json:"tls_mode,omitempty"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	running, actualPort, fallback, webErr := false, 0, false, ""
	tlsRunning, tlsPort, tlsErr, tlsMode := false, 0, "", ""
	if s.sites != nil {
		running, actualPort, fallback, webErr = s.sites.WebStatus()
		if actualPort == 0 {
			actualPort = s.sites.ActualPort()
		}
		if !running {
			fallback = s.sites.PortFallback()
		}
		tlsRunning, tlsPort, tlsErr, tlsMode = s.sites.TLSStatus()
	}
	services := map[string]any{}
	if s.coredns != nil {
		services["coredns"] = s.coredns.Status()
	}
	if s.ygg != nil {
		services["yggdrasil"] = s.ygg.Status()
	}
	if s.couchdb != nil {
		services["couchdb"] = s.couchdb.Status()
	} else {
		services["couchdb"] = map[string]any{"state": "disabled"}
	}
	if s.scraper != nil {
		services["scraper"] = s.scraper.Status()
	} else {
		services["scraper"] = map[string]any{"state": "disabled"}
	}
	if s.p2pdomain != nil {
		services["registry_gossip"] = s.p2pdomain.Status()
	}
	resp := statusResp{
		Node:     s.cfg.Node,
		Version:  version.Version,
		DNSMode:  s.cfg.DNS.Mode,
		Services: services,
		System:   dns.Detect(s.cfg),
		Web: webInfo{
			Listen:         s.cfg.Web.Listen,
			Port:           s.cfg.Web.Port,
			ActualPort:     actualPort,
			Fallback:       fallback,
			ExternalListen: s.cfg.Web.ExternalListen,
			Running:        running,
			Error:          webErr,
			TLSRunning:     tlsRunning,
			TLSPort:        tlsPort,
			TLSError:       tlsErr,
			TLSMode:        tlsMode,
		},
		Systray:   tray.CheckEnvironment(),
		Autostart: autostart.IsEnabled(),
		Config:    s.cfg.PublicSnapshot(),
		Network:   s.networkPortsSummary(actualPort, false),
		Profile:   s.profile,
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleNetworkPorts(w http.ResponseWriter, r *http.Request) {
	webPort := s.cfg.Web.Port
	if s.sites != nil {
		if p := s.sites.ActualPort(); p > 0 {
			webPort = p
		}
	}
	sum := s.networkPortsSummary(webPort, true)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "network": sum})
}

func (s *Server) networkPortsSummary(webPort int, force bool) netcheck.Summary {
	s.portsMu.Lock()
	if !force && time.Since(s.portsAt) < 25*time.Second && len(s.portsCache.Ports) > 0 {
		sum := s.portsCache
		s.portsMu.Unlock()
		return sum
	}
	s.portsMu.Unlock()

	yggIP := ""
	if s.ygg != nil {
		yggIP = s.ygg.SelfAddress()
	}
	libp2p := s.cfg.Registry.ListenPort
	if libp2p <= 0 {
		libp2p = 4401
	}
	if webPort <= 0 {
		webPort = s.cfg.Web.Port
	}
	sum := netcheck.CheckBLPorts(yggIP, libp2p, webPort, s.cfg.Web.TLS.Port)
	s.portsMu.Lock()
	s.portsCache = sum
	s.portsAt = time.Now()
	s.portsMu.Unlock()
	return sum
}

func (s *Server) handleService(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	action := r.PathValue("action")

	var err error
	switch name {
	case "coredns":
		if s.coredns == nil {
			writeErr(w, http.StatusServiceUnavailable, "CoreDNS não inicializado")
			return
		}
		err = s.applyAction(action, s.coredns.Start, s.coredns.Stop, s.coredns.Restart)
	case "yggdrasil":
		if s.ygg == nil {
			writeErr(w, http.StatusServiceUnavailable, "Yggdrasil não inicializado")
			return
		}
		err = s.applyAction(action, s.ygg.Start, s.ygg.Stop, s.ygg.Restart)
	case "couchdb":
		if s.couchdb == nil {
			writeErr(w, http.StatusServiceUnavailable, "CouchDB desabilitado neste nó")
			return
		}
		err = s.applyAction(action, s.couchdb.Start, s.couchdb.Stop, s.couchdb.Restart)
	case "scraper":
		if s.scraper == nil {
			writeErr(w, http.StatusServiceUnavailable, "Scraper desabilitado neste nó")
			return
		}
		err = s.applyAction(action, s.scraper.Start, s.scraper.Stop, s.scraper.Restart)
	case "p2p":
		if s.p2p == nil {
			writeErr(w, http.StatusServiceUnavailable, "P2P não inicializado")
			return
		}
		err = s.applyAction(action, s.p2p.Start, s.p2p.Stop, s.p2p.Restart)
	default:
		writeErr(w, http.StatusBadRequest, "serviço desconhecido: %s", name)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%s/%s: %v", name, action, err)
		return
	}
	svcs := map[string]any{}
	if s.coredns != nil {
		svcs["coredns"] = s.coredns.Status()
	}
	if s.ygg != nil {
		svcs["yggdrasil"] = s.ygg.Status()
	}
	if s.couchdb != nil {
		svcs["couchdb"] = s.couchdb.Status()
	}
	if s.scraper != nil {
		svcs["scraper"] = s.scraper.Status()
	}
	svcs["p2p"] = s.p2pStatusBrief()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "services": svcs})
}

func (s *Server) handleScraperInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": s.scraper.Info()})
}

func (s *Server) handleScraperTasks(w http.ResponseWriter, r *http.Request) {
	active, queued := s.scraper.Engine().TasksSnapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"active": active,
			"queued": queued,
			"total":  len(active) + len(queued),
		},
	})
}

func (s *Server) handleScraperAddTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL            string `json:"url"`
		Priority       string `json:"priority"`
		DiscoveredFrom string `json:"discoveredFrom"`
		Depth          int    `json:"depth"`
		MaxDepth       int    `json:"maxDepth"`
		Type           string `json:"type"`
		ScheduleDays   int    `json:"scheduleDays"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido")
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		writeErr(w, http.StatusBadRequest, "URL é obrigatória")
		return
	}
	taskID, err := s.scraper.AddTask(body.URL, body.Priority, body.Depth, body.MaxDepth, body.ScheduleDays, body.DiscoveredFrom, body.Type)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"success": true,
		"message": "Tarefa adicionada à fila",
		"data": map[string]any{
			"taskId": taskID, "url": body.URL, "priority": body.Priority,
			"scheduleDays": body.ScheduleDays, "maxDepth": body.MaxDepth,
		},
	})
}

func (s *Server) handleScraperBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URLs         []string `json:"urls"`
		Priority     string   `json:"priority"`
		MaxDepth     int      `json:"maxDepth"`
		ScheduleDays int      `json:"scheduleDays"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido")
		return
	}
	added := 0
	var ids []string
	for _, u := range body.URLs {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		id, err := s.scraper.AddTask(u, body.Priority, 0, body.MaxDepth, body.ScheduleDays, "", "batch")
		if err != nil {
			continue
		}
		if id != "" {
			added++
			ids = append(ids, id)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("%d URL(s) adicionada(s)", added),
		"data":    map[string]any{"taskIds": ids, "added": added},
	})
}

func (s *Server) handleScraperStats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    s.scraper.Engine().Stats(),
	})
}

func (s *Server) handleScraperGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    s.scraper.ConfigMap(),
	})
}

func (s *Server) handleScraperSetConfig(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido")
		return
	}
	if err := s.scraper.ApplyConfig(body); err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    s.scraper.ConfigMap(),
	})
}

func (s *Server) handleScraperStart(w http.ResponseWriter, r *http.Request) {
	if err := s.scraper.Start(); err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Scraper iniciado"})
}

func (s *Server) handleScraperStop(w http.ResponseWriter, r *http.Request) {
	if err := s.scraper.Stop(); err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Scraper parado"})
}

func (s *Server) handleScraperClear(w http.ResponseWriter, r *http.Request) {
	s.scraper.Engine().ClearQueue()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Fila limpa"})
}

func (s *Server) handleScraperResults(w http.ResponseWriter, r *http.Request) {
	limit := 10
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 20 {
		limit = 20
	}
	results, err := s.scraper.ListResults(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    results,
		"total":   len(results),
	})
}

func (s *Server) handleScraperDeleteResult(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("docId")
	if docID == "" {
		writeErr(w, http.StatusBadRequest, "docId obrigatório")
		return
	}
	if err := s.scraper.DeleteResult(docID); err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Resultado removido"})
}

func (s *Server) handleScraperSites(w http.ResponseWriter, r *http.Request) {
	sites, err := s.scraper.ListSites()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    sites,
		"total":   len(sites),
	})
}

func (s *Server) handleScraperDeleteSite(w http.ResponseWriter, r *http.Request) {
	hostname := strings.TrimSpace(r.PathValue("hostname"))
	if hostname == "" {
		writeErr(w, http.StatusBadRequest, "hostname obrigatório")
		return
	}
	if u, err := url.PathUnescape(hostname); err == nil && u != "" {
		hostname = u
	}
	stats, err := s.scraper.DeleteSite(hostname)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	s.buf.Infof("api", "site scraping removido: %s docs=%d fila=%d processados=%d",
		hostname, stats["documents"], stats["queued"], stats["processed"])
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("Removidos %d documento(s), %d da fila e %d marcas de processado",
			stats["documents"], stats["queued"], stats["processed"]),
		"data": map[string]any{
			"hostname": hostname,
			"deleted":  stats,
		},
	})
}

func (s *Server) handleScraperDeleteLegacy(w http.ResponseWriter, r *http.Request) {
	stats, err := s.scraper.DeleteLegacyScrapingDB()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	docs, _ := stats["doc_count"].(int64)
	size, _ := stats["file_size"].(int64)
	s.buf.Infof("api", "banco legado scraping removido: docs=%d size=%d", docs, size)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("Banco legado apagado (~%d docs). Espaço será liberado após compactação do CouchDB.", docs),
		"data":    stats,
	})
}

func (s *Server) handleScraperLookup(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		writeErr(w, http.StatusBadRequest, "url é obrigatória")
		return
	}
	res, err := s.scraper.Lookup(raw)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    res,
	})
}

func (s *Server) setAccountCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     account.CookieName(),
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   60 * 60 * 24 * 30,
	})
}

func (s *Server) clearAccountCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     account.CookieName(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

func (s *Server) accountFromRequest(r *http.Request) *account.PublicUser {
	if s.account == nil {
		return nil
	}
	c, err := r.Cookie(account.CookieName())
	if err != nil || c.Value == "" {
		return nil
	}
	return s.account.ValidateSession(c.Value)
}

func (s *Server) handleAccountRegister(w http.ResponseWriter, r *http.Request) {
	if s.account == nil {
		writeErr(w, http.StatusServiceUnavailable, "conta indisponível")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		// Replace só vem marcado depois que a pessoa leu o aviso e confirmou.
		Replace bool `json:"substituir_conta"`
		// LostKey: a pessoa confirmou o aviso de quem perdeu a chave, que não serve para trocar
		// uma conta que funciona.
		LostKey bool `json:"chave_perdida"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido")
		return
	}
	// Criar a primeira conta pela rede é permitido em servidores; trocar a que existe, não.
	if body.Replace && !s.fromPanel(r) {
		writeErr(w, http.StatusForbidden, "a conta só pode ser substituída no painel deste computador")
		return
	}
	register := func() (*account.PublicUser, string, error) {
		if body.Replace && body.LostKey {
			return s.account.RegisterSemChave(body.Username, body.Password)
		}
		return s.account.Register(body.Username, body.Password, body.Replace)
	}
	user, token, err := register()
	if errors.Is(err, account.ErrChaveServe) {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error(), "conta_existente": true, "chave": "ok"})
		return
	}
	if errors.Is(err, account.ErrContaExiste) {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error(), "conta_existente": true})
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	s.setAccountCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "Conta criada. Baixe o backup com a chave privada.",
		"user":    user,
		"me":      s.account.Me(),
	})
}

func (s *Server) handleAccountLogin(w http.ResponseWriter, r *http.Request) {
	if s.account == nil {
		writeErr(w, http.StatusServiceUnavailable, "conta indisponível")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido")
		return
	}
	user, token, err := s.account.Login(body.Username, body.Password)
	if errors.Is(err, account.ErrSemChave) || errors.Is(err, account.ErrChaveDanificada) {
		// chave_ausente: não há chave utilizável; a tela oferece o backup ou outra conta.
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "chave_ausente": true, "chave_danificada": errors.Is(err, account.ErrChaveDanificada)})
		return
	}
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "%v", err)
		return
	}
	s.setAccountCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": user,
		"me":   s.account.Me(),
	})
}

func (s *Server) handleAccountLogout(w http.ResponseWriter, r *http.Request) {
	if s.account != nil {
		s.account.Logout()
	}
	s.clearAccountCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAccountMe(w http.ResponseWriter, r *http.Request) {
	if s.account == nil && s.profile == ProfileDNS {
		// Cliente só-DNS: não existe conta; o painel abre direto, sem cadastro/login.
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"profile":          s.profile,
			"account_disabled": true,
			"logged_in":        false,
			"has_account":      false,
			"setup_required":   false,
			"login_required":   false,
			"locked":           false,
		})
		return
	}
	if s.account == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"logged_in":          false,
			"setup_required":     false, // não se sabe se há conta: has_account não vem
			"login_required":     false,
			"locked":             true,
			"conta_indisponivel": true,
			"error":              "serviço de conta indisponível",
		})
		return
	}
	s.account.RestoreSession()
	// Num servidor aberto à rede, quem não entrou só fica sabendo que precisa entrar: a sessão que
	// está ativa é de outra pessoa.
	if !s.fromPanel(r) {
		me := s.account.Situacao()
		me["ok"] = true
		writeJSON(w, http.StatusOK, me)
		return
	}
	// Sessão persistida conta como logada mesmo sem cookie (Neutralino perde cookie no restart).
	if tok := s.account.SessionToken(); tok != "" && s.account.Current() != nil {
		s.setAccountCookie(w, tok)
	} else {
		_ = s.accountFromRequest(r)
	}
	me := s.account.Me()
	me["ok"] = true
	writeJSON(w, http.StatusOK, me)
}

func (s *Server) handleAccountExport(w http.ResponseWriter, r *http.Request) {
	if s.account == nil {
		writeErr(w, http.StatusServiceUnavailable, "conta indisponível")
		return
	}
	if s.accountFromRequest(r) == nil && s.account.Current() == nil {
		writeErr(w, http.StatusUnauthorized, "faça login para exportar")
		return
	}
	backup, err := s.account.ExportBackup()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	uname := "account"
	if backup.User.Username != "" {
		uname = backup.User.Username
	}
	filename := fmt.Sprintf("buscalogo-backup-%s-%d.json", uname, time.Now().Unix())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(backup)
}

func (s *Server) handleAccountImport(w http.ResponseWriter, r *http.Request) {
	if s.account == nil {
		writeErr(w, http.StatusServiceUnavailable, "conta indisponível")
		return
	}
	var body struct {
		Backup      json.RawMessage `json:"backup"`
		NewPassword string          `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido")
		return
	}
	if len(body.Backup) == 0 {
		writeErr(w, http.StatusBadRequest, "backup obrigatório")
		return
	}
	user, token, err := s.account.ImportBackup(body.Backup, body.NewPassword)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	s.setAccountCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "Conta recuperada",
		"user":    user,
		"me":      s.account.Me(),
	})
}

func (s *Server) handleExtensionInfo(w http.ResponseWriter, r *http.Request) {
	root := extensionInstallRoot()
	chromeDir := filepath.Join(root, "chrome")
	firefoxDir := filepath.Join(root, "firefox")
	chromeBin, chromeErr := extension.FindChromium()
	firefoxBin, firefoxErr := extension.FindFirefox()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"root": root,
		"chrome_web_store": extension.ChromeWebStoreURL,
		"chrome": map[string]any{
			"path":        chromeDir,
			"ready":       extension.DirReady(chromeDir),
			"browser_bin": chromeBin,
			"browser_ok":  chromeErr == nil,
			"one_click":   true,
			"install":     extension.ChromeWebStoreURL,
			"hint":        "Instale pela Chrome Web Store no seu Chrome normal.",
		},
		"firefox": map[string]any{
			"path":        firefoxDir,
			"ready":       extension.DirReady(firefoxDir),
			"browser_bin": firefoxBin,
			"browser_ok":  firefoxErr == nil,
			"one_click":   false,
			"install":     "about:debugging#/runtime/this-firefox",
			"hint":        "Firefox: sideload temporário via about:debugging (AMO em breve).",
		},
	})
}

func (s *Server) handleExtensionOpenStore(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Browser string `json:"browser"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	browser := strings.ToLower(strings.TrimSpace(body.Browser))
	if browser == "" {
		browser = "chrome"
	}
	if browser != "chrome" {
		writeErr(w, http.StatusBadRequest, "por enquanto só chrome (Web Store)")
		return
	}
	bin, err := extension.OpenChromeWebStore()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	s.buf.Infof("api", "Chrome Web Store aberta (%s)", bin)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"browser": bin,
		"url":     extension.ChromeWebStoreURL,
		"message": "Chrome aberto na página da extensão na Web Store. Clique em “Usar no Chrome”.",
	})
}

func (s *Server) handleExtensionOpenDir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Browser string `json:"browser"`
		OpenUI  bool   `json:"open_ui"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	browser := strings.ToLower(strings.TrimSpace(body.Browser))
	if browser == "" {
		browser = "chrome"
	}
	if browser != "chrome" && browser != "firefox" {
		writeErr(w, http.StatusBadRequest, "browser deve ser chrome ou firefox")
		return
	}
	dir := filepath.Join(extensionInstallRoot(), browser)
	if !extension.DirReady(dir) {
		writeErr(w, http.StatusNotFound, "extensão não encontrada em %s", dir)
		return
	}
	if err := openurl.OpenPath(dir); err != nil {
		writeErr(w, http.StatusInternalServerError, "abrir pasta: %v", err)
		return
	}
	uiURL := ""
	if body.OpenUI {
		switch browser {
		case "chrome":
			uiURL = "chrome://extensions"
		case "firefox":
			uiURL = "about:debugging#/runtime/this-firefox"
		}
		if uiURL != "" {
			if err := openurl.OpenBrowserPage(uiURL); err != nil {
				s.buf.Warnf("api", "abrir página de extensões: %v", err)
			}
		}
	}
	s.buf.Infof("api", "pasta da extensão aberta: %s", dir)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"path":   dir,
		"ui_url": uiURL,
	})
}

func (s *Server) handleExtensionLaunch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Browser string `json:"browser"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	browser := strings.ToLower(strings.TrimSpace(body.Browser))
	if browser == "" {
		browser = "chrome"
	}
	dir := filepath.Join(extensionInstallRoot(), browser)
	switch browser {
	case "chrome":
		bin, profile, err := extension.LaunchChrome(dir)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "%v", err)
			return
		}
		s.buf.Infof("api", "Chrome lançado com extensão (%s, perfil=%s)", bin, profile)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"mode":    "load-extension",
			"browser": bin,
			"profile": profile,
			"path":    dir,
			"message": "Chrome aberto com a extensão BuscaLogo já ativa.",
		})
	case "firefox":
		bin, copied, err := extension.LaunchFirefoxGuide(dir)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "%v", err)
			return
		}
		msg := "Firefox aberto em about:debugging. Clique em “Carregar extensão temporária” e escolha o manifest.json da pasta aberta."
		if copied {
			msg = "Caminho copiado para a área de transferência. No Firefox: Carregar extensão temporária → cole o caminho ou use a pasta aberta."
		}
		s.buf.Infof("api", "guia Firefox aberto (%s, clipboard=%v)", bin, copied)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"mode":      "guide",
			"browser":   bin,
			"path":      dir,
			"clipboard": copied,
			"message":   msg,
		})
	default:
		writeErr(w, http.StatusBadRequest, "browser deve ser chrome ou firefox")
	}
}

func (s *Server) handleExtensionShortcut(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(extensionInstallRoot(), "chrome")
	desktop, err := extension.EnsureChromeDesktopShortcut(dir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	s.buf.Infof("api", "atalho Chrome criado: %s", desktop)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"desktop": desktop,
		"message": "Atalho “BuscaLogo no Chrome” adicionado ao menu de aplicativos.",
	})
}

func extensionInstallRoot() string {
	candidates := []string{"/opt/buscalogo/extension"}
	if exe, err := os.Executable(); err == nil {
		exe, _ = filepath.EvalSymlinks(exe)
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "extension"),
			filepath.Join(dir, "..", "extension"),
			filepath.Join(dir, "..", "exten"),
			filepath.Join(dir, "..", "..", "exten"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "extension"),
			filepath.Join(wd, "..", "exten"),
			filepath.Join(wd, "exten"),
		)
	}
	for _, c := range candidates {
		c = filepath.Clean(c)
		if extension.DirReady(filepath.Join(c, "chrome")) || extension.DirReady(filepath.Join(c, "firefox")) {
			return c
		}
	}
	return "/opt/buscalogo/extension"
}

func extensionDirReady(dir string) bool {
	return extension.DirReady(dir)
}

func (s *Server) handleP2PStatus(w http.ResponseWriter, r *http.Request) {
	if s.p2p == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"connected": false,
			"message":   "P2P não inicializado",
		})
		return
	}
	st := s.p2p.GetStats()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"connected": st.Connected,
		"message":   st.Message,
		"stats":     st,
		"config": map[string]any{
			"enabled":        s.cfg.P2PEnabled(),
			"signaling_urls": config.MascaraURLs(s.cfg.P2P.SignalingURLs),
			"max_results":    s.cfg.P2P.MaxResultsPerQuery,
		},
	})
}

func (s *Server) handleP2PGetConfig(w http.ResponseWriter, r *http.Request) {
	yamlText, err := s.cfg.P2PYAML()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	cfgPath := s.cfg.Path()
	if cfgPath == "" {
		if p, err := paths.ConfigFile(); err == nil {
			cfgPath = p
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"path": cfgPath,
		"yaml": yamlText,
		"p2p":  s.cfg.Snapshot().P2P,
	})
}

func (s *Server) handleP2PPutConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ler body: %v", err)
		return
	}
	var req struct {
		YAML string      `json:"yaml"`
		P2P  *config.P2P `json:"p2p"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido: %v", err)
		return
	}
	switch {
	case req.P2P != nil:
		if err := s.cfg.SetP2P(*req.P2P); err != nil {
			writeErr(w, http.StatusBadRequest, "%v", err)
			return
		}
	case strings.TrimSpace(req.YAML) != "":
		if err := s.cfg.ApplyP2PYAML(req.YAML); err != nil {
			writeErr(w, http.StatusBadRequest, "%v", err)
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "informe p2p ou yaml")
		return
	}
	s.restartP2PFromConfig()
	s.writeP2PConfigOK(w, "Configuração P2P salva")
}

func (s *Server) handleP2PResetConfig(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.ResetP2P(); err != nil {
		writeErr(w, http.StatusInternalServerError, "reset p2p: %v", err)
		return
	}
	s.restartP2PFromConfig()
	s.writeP2PConfigOK(w, "Configuração P2P restaurada ao padrão")
}

func (s *Server) restartP2PFromConfig() {
	if s.p2p == nil {
		return
	}
	go func() {
		if s.cfg.P2PEnabled() {
			if err := s.p2p.Restart(); err != nil {
				s.buf.Warnf("api", "reiniciar P2P após config: %v", err)
			}
		} else if err := s.p2p.Stop(); err != nil {
			s.buf.Warnf("api", "parar P2P após config: %v", err)
		}
	}()
}

func (s *Server) writeP2PConfigOK(w http.ResponseWriter, message string) {
	yamlText, _ := s.cfg.P2PYAML()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"yaml":    yamlText,
		"p2p":     s.cfg.Snapshot().P2P,
		"message": message,
	})
}

func (s *Server) handleP2PRestart(w http.ResponseWriter, r *http.Request) {
	if s.p2p == nil {
		writeErr(w, http.StatusServiceUnavailable, "P2P não inicializado")
		return
	}
	var err error
	if s.cfg.P2PEnabled() {
		err = s.p2p.Restart()
	} else {
		err = s.p2p.Stop()
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "reiniciar P2P: %v", err)
		return
	}
	st := s.p2p.GetStats()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"connected": st.Connected,
		"message":   st.Message,
		"stats":     st,
	})
}

func (s *Server) p2pStatusBrief() map[string]any {
	if s.p2p == nil {
		return map[string]any{"running": false, "connected": false}
	}
	st := s.p2p.GetStats()
	return map[string]any{
		"running":   st.Running,
		"connected": st.Connected,
		"message":   st.Message,
	}
}

func (s *Server) handleP2PTestSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "parâmetro q é obrigatório")
		return
	}
	if s.p2p == nil {
		writeErr(w, http.StatusServiceUnavailable, "P2P não inicializado")
		return
	}
	results, err := s.p2p.TestSearch(q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"query":   q,
		"count":   len(results),
		"results": results,
		"stats":   s.p2p.GetStats(),
	})
}

func (s *Server) handleCouchInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": s.couchdb.Info()})
}

func (s *Server) handleCouchRegeneratePassword(w http.ResponseWriter, r *http.Request) {
	user, pass, err := s.couchdb.RegenerateAdminPassword()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"admin_user":     user,
		"admin_password": pass,
		"info":           s.couchdb.Info(),
	})
}

// reparaCouch é variável para o teste não parar nem subir processo nenhum.
var reparaCouch = (*couchdb.Service).RepairAndStart

func (s *Server) handleCouchRepair(w http.ResponseWriter, r *http.Request) {
	if s.couchdb == nil {
		writeErr(w, http.StatusServiceUnavailable, "banco de dados indisponível")
		return
	}
	if err := reparaCouch(s.couchdb); errors.Is(err, couchdb.ErrReparando) {
		writeErr(w, http.StatusConflict, "%v", err)
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"info":   s.couchdb.Info(),
		"status": s.couchdb.Status(),
	})
}

func (s *Server) applyAction(action string, start, stop, restart func() error) error {
	switch action {
	case "start":
		return start()
	case "stop":
		return stop()
	case "restart":
		return restart()
	default:
		return fmt.Errorf("ação inválida: %s", action)
	}
}

func (s *Server) handleLogsRecent(w http.ResponseWriter, r *http.Request) {
	n := 200
	if v := r.URL.Query().Get("n"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			n = parsed
		}
	}
	writeJSON(w, http.StatusOK, s.buf.Recent(n))
}

func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming não suportado")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ctx := r.Context()
	ch, unsub := s.buf.Subscribe(ctx)
	defer unsub()

	for _, e := range s.buf.Recent(50) {
		data, _ := json.Marshal(e)
		fmt.Fprintf(w, "data: %s\n\n", data)
	}
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return
			}
			data, _ := json.Marshal(e)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		case <-s.fim:
			return
		}
	}
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cfg.PublicSnapshot())
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ler body: %v", err)
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido: %v", err)
		return
	}
	if err := s.cfg.MergeJSON(body); err != nil {
		writeErr(w, http.StatusBadRequest, "merge config: %v", err)
		return
	}
	if err := s.cfg.Save(); err != nil {
		writeErr(w, http.StatusInternalServerError, "save: %v", err)
		return
	}
	if _, hasP2P := raw["p2p"]; hasP2P && s.p2p != nil {
		go func() {
			if s.cfg.P2PEnabled() {
				if err := s.p2p.Restart(); err != nil {
					s.buf.Warnf("api", "reiniciar P2P após config: %v", err)
				}
			} else if err := s.p2p.Stop(); err != nil {
				s.buf.Warnf("api", "parar P2P após config: %v", err)
			}
		}()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.cfg.PublicSnapshot()})
}

func (s *Server) handleDNSEnable(w http.ResponseWriter, r *http.Request) {
	if err := s.dns.EnableSystem(); err != nil {
		writeErr(w, http.StatusInternalServerError, "ativar DNS sistema: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dns_mode": s.cfg.DNS.Mode, "system": dns.Detect(s.cfg)})
}

func (s *Server) handleDNSDisable(w http.ResponseWriter, r *http.Request) {
	if err := s.dns.DisableSystem(); err != nil {
		writeErr(w, http.StatusInternalServerError, "desativar DNS sistema: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dns_mode": s.cfg.DNS.Mode, "system": dns.Detect(s.cfg)})
}

func (s *Server) handleDNSStatus(w http.ResponseWriter, r *http.Request) {
	var corefile string
	if path, err := s.coredns.CorefilePath(); err == nil {
		if data, err := os.ReadFile(path); err == nil {
			corefile = string(data)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dns_mode":        s.cfg.DNS.Mode,
		"listen":          s.cfg.DNS.Listen,
		"port":            s.cfg.DNS.Port,
		"external_listen": s.cfg.DNS.ExternalListen,
		"upstream":        s.cfg.DNS.Upstream,
		"search_domains":  s.cfg.DNS.SearchDomains,
		"yggdns":          s.cfg.Yggdrasil.DnsServers,
		"yggdns_enabled":  s.cfg.Yggdrasil.Enabled && len(s.cfg.Yggdrasil.DnsServers) > 0,
		"ygg_ip":          s.ygg.SelfAddress(),
		"corefile":        corefile,
		"system":          dns.Detect(s.cfg),
		"coredns_status":  s.coredns.Status(),
	})
}

func (s *Server) handleDNSUpstreamAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Server string `json:"server"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON invalido: %v", err)
		return
	}
	body.Server = strings.TrimSpace(body.Server)
	if body.Server == "" {
		writeErr(w, http.StatusBadRequest, "server obrigatorio")
		return
	}
	s.cfg.AddUpstream(body.Server)
	if err := s.cfg.Save(); err != nil {
		writeErr(w, http.StatusInternalServerError, "save: %v", err)
		return
	}
	if err := s.coredns.Restart(); err != nil {
		s.buf.Warnf("api", "restart coredns apos add upstream: %v", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "upstream": s.cfg.DNS.Upstream})
}

func (s *Server) handleDNSUpstreamRemove(w http.ResponseWriter, r *http.Request) {
	server := r.PathValue("server")
	if server == "" {
		writeErr(w, http.StatusBadRequest, "server obrigatorio")
		return
	}
	removed := s.cfg.RemoveUpstream(server)
	if !removed {
		writeErr(w, http.StatusNotFound, "upstream %s nao encontrado", server)
		return
	}
	if err := s.cfg.Save(); err != nil {
		writeErr(w, http.StatusInternalServerError, "save: %v", err)
		return
	}
	if err := s.coredns.Restart(); err != nil {
		s.buf.Warnf("api", "restart coredns apos remover upstream: %v", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "upstream": s.cfg.DNS.Upstream})
}

func (s *Server) handleYggPriv(w http.ResponseWriter, r *http.Request) {
	binary, err := s.ygg.BinaryPath()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "binário yggdrasil: %v", err)
		return
	}
	needCap := !system.HasCapContains(binary, "cap_net_admin")
	if needCap {
		if err := system.SetCapNet(s.buf, binary); err != nil {
			writeErr(w, http.StatusInternalServerError, "conceder privilégio TUN: %v", err)
			return
		}
		s.buf.Infof("api", "privilégio cap_net_admin concedido ao yggdrasil, reiniciando")
	} else {
		s.buf.Infof("api", "yggdrasil já possui cap_net_admin/cap_net_raw, reiniciando")
	}
	if err := s.ygg.Restart(); err != nil {
		writeErr(w, http.StatusInternalServerError, "reiniciar yggdrasil: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "yggdrasil": s.ygg.Status()})
}

func (s *Server) handleYggInfo(w http.ResponseWriter, r *http.Request) {
	info := s.ygg.AdminInfo()
	if info == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": map[string]any{"reachable": false}})
		return
	}
	for i := range info.Peers {
		info.Peers[i].Endpoint = config.MascaraURL(info.Peers[i].Endpoint)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info})
}

func (s *Server) handleYggExportIdentity(w http.ResponseWriter, r *http.Request) {
	privKey, err := s.ygg.ExportIdentity()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "exportar identidade: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"private_key": privKey,
	})
}

func (s *Server) handleYggImportIdentity(w http.ResponseWriter, r *http.Request) {
	var p struct {
		PrivateKey string `json:"private_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido: %v", err)
		return
	}
	if p.PrivateKey == "" {
		writeErr(w, http.StatusBadRequest, "private_key é obrigatório")
		return
	}
	if err := s.ygg.ImportIdentity(p.PrivateKey); err != nil {
		writeErr(w, http.StatusInternalServerError, "importar identidade: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "yggdrasil": s.ygg.Status()})
}

// publicSites lista os sites sem as senhas dos endereços de destino.
func (s *Server) publicSites() []sites.Site {
	list := s.sites.ListSites()
	for i := range list {
		list[i].Upstream = config.MascaraURL(list[i].Upstream)
	}
	return list
}

func (s *Server) handleSitesList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"sites": s.publicSites()})
}

type sitePayload struct {
	Host     string `json:"host"`
	Type     string `json:"type"`
	Root     string `json:"root"`
	Upstream string `json:"upstream"`
	Enabled  bool   `json:"enabled"`
}

func (s *Server) handleSitesAdd(w http.ResponseWriter, r *http.Request) {
	s.sitesMu.Lock()
	defer s.sitesMu.Unlock()
	var p sitePayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON inválido: %v", err)
		return
	}
	if p.Host == "" {
		writeErr(w, http.StatusBadRequest, "host é obrigatório")
		return
	}
	if p.Type == "" {
		p.Type = "static"
	}
	if p.Type == "static" && p.Root == "" {
		writeErr(w, http.StatusBadRequest, "root é obrigatório para sites estáticos")
		return
	}
	if p.Type == "proxy" && p.Upstream == "" {
		writeErr(w, http.StatusBadRequest, "upstream é obrigatório para sites proxy")
		return
	}
	cur := s.cfg.Snapshot().Sites
	// A lista mostra o destino com a senha escondida; salvar o que ela mostrou mantém a senha.
	upstream, err := config.Desmascara(p.Upstream, config.UpstreamDe(cur, p.Host))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	// remove duplicado com mesmo host
	filtered := make([]config.Site, 0, len(cur)+1)
	for _, st := range cur {
		if st.Host != p.Host {
			filtered = append(filtered, st)
		}
	}
	filtered = append(filtered, config.Site{
		Host:     p.Host,
		Type:     p.Type,
		Root:     p.Root,
		Upstream: upstream,
		Enabled:  p.Enabled,
	})
	s.cfg.SetSites(filtered)
	if err := s.cfg.Save(); err != nil {
		writeErr(w, http.StatusInternalServerError, "salvar config: %v", err)
		return
	}
	if err := s.sites.SyncHosts(); err != nil {
		s.buf.Warnf("api", "sync hosts: %v", err)
	}
	if s.coredns != nil {
		_, _ = s.coredns.WriteCorefile()
	}
	s.tryRenewSiteTLS()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sites": s.publicSites()})
}

func (s *Server) handleSitesDelete(w http.ResponseWriter, r *http.Request) {
	s.sitesMu.Lock()
	defer s.sitesMu.Unlock()
	host := r.PathValue("host")
	if host == "" {
		writeErr(w, http.StatusBadRequest, "host é obrigatório na URL")
		return
	}
	cur := s.cfg.Snapshot().Sites
	filtered := make([]config.Site, 0, len(cur))
	for _, st := range cur {
		if st.Host != host {
			filtered = append(filtered, st)
		}
	}
	s.cfg.SetSites(filtered)
	if err := s.cfg.Save(); err != nil {
		writeErr(w, http.StatusInternalServerError, "salvar config: %v", err)
		return
	}
	if err := s.sites.SyncHosts(); err != nil {
		s.buf.Warnf("api", "sync hosts: %v", err)
	}
	if s.coredns != nil {
		_, _ = s.coredns.WriteCorefile()
	}
	s.tryRenewSiteTLS()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sites": s.publicSites()})
}

// tryRenewSiteTLS pede leaf CA de novo (best-effort) após mudar sites/domínios.
func (s *Server) tryRenewSiteTLS() {
	if s.sites == nil {
		return
	}
	go func() {
		if err := s.sites.RenewTLSCert(); err != nil {
			s.buf.Warnf("ca", "renovar TLS após mudança de site: %v", err)
			return
		}
		s.buf.Infof("ca", "TLS renovado após mudança de site/domínio")
	}()
}

func (s *Server) handleOpenURL(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.URL == "" {
		writeErr(w, http.StatusBadRequest, "url é obrigatória")
		return
	}
	if err := openurl.Open(body.URL); err != nil {
		writeErr(w, http.StatusBadRequest, "abrir url: %v", err)
		return
	}
	s.buf.Infof("api", "abrindo no navegador: %s", body.URL)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleWebEnable80(w http.ResponseWriter, r *http.Request) {
	daemon, err := paths.DaemonExecutable()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "descobrir executável: %v", err)
		return
	}
	if err := system.SetCapNetBindService(s.buf, daemon); err != nil {
		writeErr(w, http.StatusInternalServerError, "setcap cap_net_bind_service: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "cap_net_bind_service concedido. Reiniciando para usar portas 80 e 443...",
	})
	go s.restartAgent(daemon)
}

func (s *Server) handleWebRestart(w http.ResponseWriter, r *http.Request) {
	if err := s.sites.Restart(); err != nil {
		writeErr(w, http.StatusInternalServerError, "reiniciar servidor web: %v", err)
		return
	}
	time.Sleep(150 * time.Millisecond)
	running, port, fallback, webErr := s.sites.WebStatus()
	tlsRunning, tlsPort, tlsErr, tlsMode := s.sites.TLSStatus()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"running":     running,
		"actual_port": port,
		"fallback":    fallback,
		"error":       webErr,
		"tls_running": tlsRunning,
		"tls_port":    tlsPort,
		"tls_error":   tlsErr,
		"tls_mode":    tlsMode,
	})
}

func (s *Server) handleGetAutostart(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"enabled": autostart.IsEnabled(),
	})
}

func (s *Server) handleAutostartEnable(w http.ResponseWriter, r *http.Request) {
	if err := autostart.Enable(s.buf); err != nil {
		writeErr(w, http.StatusInternalServerError, "ativar autostart: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": autostart.IsEnabled()})
}

func (s *Server) handleAutostartDisable(w http.ResponseWriter, r *http.Request) {
	if err := autostart.Disable(s.buf); err != nil {
		writeErr(w, http.StatusInternalServerError, "desativar autostart: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": autostart.IsEnabled()})
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	go s.stopAllAndExit()
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, version.Info())
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeErr(w, http.StatusServiceUnavailable, "atualizações não disponíveis")
		return
	}
	writeJSON(w, http.StatusOK, s.updater.Status())
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeErr(w, http.StatusServiceUnavailable, "atualizações não disponíveis")
		return
	}
	st, err := s.updater.Check(true)
	if err != nil {
		writeJSON(w, http.StatusOK, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateDownload(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeErr(w, http.StatusServiceUnavailable, "atualizações não disponíveis")
		return
	}
	st, err := s.updater.Download()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeErr(w, http.StatusServiceUnavailable, "atualizações não disponíveis")
		return
	}
	st, err := s.updater.Install()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateRestartApp(w http.ResponseWriter, r *http.Request) {
	if s.updater != nil {
		s.updater.ClearNeedsRestart()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relaunch": true})
}

func (s *Server) stopAllAndExit() {
	time.Sleep(100 * time.Millisecond)
	s.buf.Infof("api", "encerrando serviços (solicitação de shutdown)")
	if s.encerrar != nil {
		s.encerrar()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.Shutdown(ctx)
	if s.p2pdomain != nil {
		_ = s.p2pdomain.Stop()
	}
	// Serviços opcionais são nil nos perfis enxutos (registry, buscalogo-dns).
	if s.sites != nil {
		_ = s.sites.Stop()
	}
	if s.coredns != nil {
		_ = s.coredns.Stop()
	}
	if s.couchdb != nil {
		_ = s.couchdb.Stop()
	}
	if s.scraper != nil {
		_ = s.scraper.Stop()
	}
	if s.ygg != nil {
		_ = s.ygg.Stop()
	}
	s.killOrphanServices()
	s.buf.Infof("api", "encerrado")
	os.Exit(0)
}

// restartAgent reinicia o daemon após setcap ou atualização .deb.
func (s *Server) restartAgent(daemon string) {
	s.buf.Infof("api", "reiniciando agente após atualização")
	if err := scheduleDaemonRestart(daemon, s.buf); err != nil {
		s.buf.Errorf("api", "agendar reinício: %v — tentando exec direto", err)
		s.stopServicesForRestart()
		time.Sleep(6 * time.Second)
		args := daemonArgs(daemon)
		env := append(os.Environ(), "BUSCALOGO_POST_UPDATE=1")
		if err := reexecDaemon(daemon, args, env); err != nil {
			s.buf.Errorf("api", "falha ao re-executar agente: %v", err)
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func (s *Server) stopServicesForRestart() {
	if s.p2p != nil {
		s.p2p.Stop()
	}
	// Serviços opcionais são nil nos perfis enxutos (registry, buscalogo-dns).
	if s.sites != nil {
		_ = s.sites.Stop()
	}
	if s.coredns != nil {
		_ = s.coredns.Stop()
	}
	if s.couchdb != nil {
		_ = s.couchdb.Stop()
	}
	if s.scraper != nil {
		_ = s.scraper.Stop()
	}
	if s.ygg != nil {
		_ = s.ygg.Stop()
	}
}

func daemonArgs(daemon string) []string {
	base := filepath.Base(daemon)
	if base == "buscalogo-agentd" {
		return []string{daemon, "--no-tray"}
	}
	if len(os.Args) > 0 && os.Args[0] == daemon {
		return os.Args
	}
	return append([]string{daemon}, os.Args[1:]...)
}
