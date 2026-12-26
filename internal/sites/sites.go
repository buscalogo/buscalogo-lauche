package sites

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/paths"
	"gopkg.in/yaml.v3"
)

// Site é uma definição de host virtual (.bl) local, combinando config em memória
// e arquivos em sites/*.yaml (estilo Apache/Nginx sites-available).
type Site struct {
	Host     string `yaml:"host" json:"host"`
	Type     string `yaml:"type" json:"type"` // static | proxy
	Root     string `yaml:"root" json:"root"` // caminho para arquivos estáticos
	Upstream string `yaml:"upstream" json:"upstream"` // URL para proxy reverso
	Enabled  bool   `yaml:"enabled" json:"enabled"`
}

// CertIssuer obtém leaf assinado pela CA do registry (opcional no Agent).
type CertIssuer interface {
	EnsureLeaf(domains []string, certDir string) error
	EnsureRoot() ([]byte, error)
	RootPEM() []byte
}

// CertForcer re-emite leaf ignorando cache local (botão Renovar na UI).
type CertForcer interface {
	ForceEnsureLeaf(domains []string, certDir string) error
}

type Manager struct {
	cfg          *config.Config
	buf          *logx.Buffer
	issuer       CertIssuer
	web          escuta
	https        escuta
	mu           sync.RWMutex
	sites        []Site
	proxies      map[string]*httputil.ReverseProxy
	actualPort   int
	portFallback bool
	webRunning   bool
	webError     string
	tlsPort      int
	tlsRunning   bool
	tlsError     string
	tlsMode      string

	ligado  bool
	partida uint64 // muda a cada Start e Stop: quem ficou de uma partida anterior desiste

	cicloMu    sync.Mutex // Start, Stop e Restart, um por vez
	materialMu sync.Mutex // pedir, gravar e carregar o certificado, um por vez

	// certAtual é o certificado entregue em cada conexão: trocá-lo não exige fechar a porta.
	certAtual atomic.Pointer[tls.Certificate]
}

// escuta é um servidor no ar com a porta que ele ocupa.
type escuta struct {
	srv *http.Server
	ln  net.Listener
}

// fecha solta a porta na hora e dá às conexões abertas até o fim de ctx.
func (e escuta) fecha(ctx context.Context) error {
	if e.srv == nil {
		return nil
	}
	err := e.srv.Shutdown(ctx)
	// Se o Serve ainda não tinha começado, o Shutdown não conhece a porta.
	_ = e.ln.Close()
	return err
}

func New(cfg *config.Config, buf *logx.Buffer) *Manager {
	return &Manager{cfg: cfg, buf: buf, proxies: make(map[string]*httputil.ReverseProxy), actualPort: cfg.Web.Port}
}

// SetCertIssuer liga o helper CA do Agent (nil = só self_signed/files).
func (m *Manager) SetCertIssuer(issuer CertIssuer) {
	m.mu.Lock()
	m.issuer = issuer
	m.mu.Unlock()
}

// CachedRootPEM devolve a raiz em cache (para download/install no Agent).
func (m *Manager) CachedRootPEM() []byte {
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	if issuer == nil {
		return nil
	}
	if b := issuer.RootPEM(); len(b) > 0 {
		return b
	}
	b, _ := issuer.EnsureRoot()
	return b
}

// RenewTLSCert força reemissão do leaf pela CA do registry e passa a servi-lo. Só reinicia os
// servidores se o HTTPS não estiver no ar na porta configurada.
// Diferente do boot: não aceita self-signed como sucesso.
// Se houver CertIssuer, sempre tenta CA — mesmo com web.tls.mode=self_signed
// (a UI "Renovar certificado" não deve regenerar self-signed).
func (m *Manager) RenewTLSCert() error {
	m.mu.RLock()
	issuer := m.issuer
	mode := m.cfg.Web.TLS.Mode
	m.mu.RUnlock()
	if mode == "" {
		mode = "ca"
	}
	if issuer != nil {
		if err := m.renewFromIssuer(issuer, mode == "ca"); err != nil {
			return err
		}
		if mode == "ca" && m.httpsNaPortaConfigurada() {
			return nil
		}
		return m.restartSeLigado()
	}
	// força regenerar self-signed
	m.materialMu.Lock()
	certFile, keyFile, err := m.certPaths()
	if err == nil {
		_ = os.Remove(certFile)
		_ = os.Remove(keyFile)
	}
	m.materialMu.Unlock()
	if err != nil {
		return err
	}
	return m.restartSeLigado()
}

// renewFromIssuer pede outro certificado e, com servir, já o entrega nas próximas conexões.
func (m *Manager) renewFromIssuer(issuer CertIssuer, servir bool) error {
	m.materialMu.Lock()
	defer m.materialMu.Unlock()
	dir, err := m.certDir()
	if err != nil {
		return err
	}
	domains := m.tlsDomains()
	if forcer, ok := issuer.(CertForcer); ok {
		err = forcer.ForceEnsureLeaf(domains, dir)
	} else {
		certFile, keyFile, _ := m.certPaths()
		_ = os.Remove(certFile)
		_ = os.Remove(keyFile)
		err = issuer.EnsureLeaf(domains, dir)
	}
	if err != nil {
		return err
	}
	rootPEM := issuer.RootPEM()
	if len(rootPEM) == 0 {
		rootPEM, _ = issuer.EnsureRoot()
	}
	if !m.leafFileSignedByRoot(rootPEM) {
		return fmt.Errorf("leaf no disco não está assinado pela rootCA — registry respondeu mas material inválido")
	}
	if servir {
		certFile, keyFile, err := m.certPaths()
		if err != nil {
			return err
		}
		if _, err := m.loadCert(certFile, keyFile); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.tlsMode = "ca"
	m.mu.Unlock()
	return nil
}

// LoadSites combina sites da config (legado/API) com arquivos sites/*.yaml.
func (m *Manager) LoadSites() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadSitesLocked()
}

// loadSitesLocked realiza o carregamento assumindo que m.mu já está lockado.
func (m *Manager) loadSitesLocked() error {
	var loaded []Site

	// 1. Sites da config
	for _, s := range m.cfg.Sites {
		loaded = append(loaded, Site{
			Host:     s.Host,
			Type:     s.Type,
			Root:     s.Root,
			Upstream: s.Upstream,
			Enabled:  s.Enabled,
		})
	}

	// 2. Arquivos em sites/ (user + system)
	for _, dir := range m.sitesDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				m.buf.Warnf("sites", "ler %s: %v", e.Name(), err)
				continue
			}
			var s Site
			if err := yaml.Unmarshal(data, &s); err != nil {
				m.buf.Warnf("sites", "parse %s: %v", e.Name(), err)
				continue
			}
			// Resolve caminhos relativos a partir do diretório raiz da instalação
			// (diretório pai de sites/), não do próprio diretório sites/.
			if s.Root != "" && !filepath.IsAbs(s.Root) {
				s.Root = filepath.Join(filepath.Dir(dir), s.Root)
			}
			loaded = append(loaded, s)
		}
	}

	// deduplica por host (último ganha)
	byHost := make(map[string]Site)
	for _, s := range loaded {
		if s.Host == "" {
			continue
		}
		if s.Type == "" {
			s.Type = "static"
		}
		byHost[strings.ToLower(s.Host)] = s
	}

	m.sites = make([]Site, 0, len(byHost))
	for _, s := range byHost {
		m.sites = append(m.sites, s)
	}

	// reinicia proxies
	m.proxies = make(map[string]*httputil.ReverseProxy)
	return nil
}

func (m *Manager) sitesDirs() []string {
	var dirs []string
	// diretório do usuário (home)
	if home, err := paths.Home(); err == nil {
		dirs = append(dirs, filepath.Join(home, "sites"))
	}
	// diretório do sistema (onde o binário está instalado)
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			dirs = append(dirs, filepath.Join(filepath.Dir(exe), "sites"))
		}
	}
	return dirs
}

// ResolveRoot converte caminhos relativos (www/...) para absolutos baseados em home.
func (m *Manager) ResolveRoot(root string) string {
	if root == "" {
		return ""
	}
	if filepath.IsAbs(root) {
		return root
	}
	home, err := paths.Home()
	if err != nil {
		return root
	}
	return filepath.Join(home, root)
}

// Handler roteia por Host: static files ou proxy reverso.
// Prefixo reservado /__buscalogo_agent__/ espelha a API local (9970) para a
// extensão contornar bloqueios de loopback do Firefox (same-origin em *.bl).
func (m *Manager) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, agentAPIPrefix) {
			m.serveAgentAPIProxy(w, r)
			return
		}

		host := hostOnly(r.Host)
		site := m.findSite(host)
		if site == nil || !site.Enabled {
			// Fallback: acesso direto por IP (localhost, Yggdrasil IPv6, LAN).
			// Serve o primeiro site habilitado para que o agente sempre
			// responda algo, mesmo antes do DNS resolver .bl.
			if isIPAddress(host) || isLocalHost(host) {
				site = m.findDefaultSite()
			}
		}
		if site == nil || !site.Enabled {
			http.Error(w, "site "+host+" não hospedado neste agente", http.StatusNotFound)
			return
		}

		switch site.Type {
		case "proxy":
			m.serveProxy(w, r, site)
		case "static":
			fallthrough
		default:
			m.serveStatic(w, r, site)
		}
	})
}

const agentAPIPrefix = "/__buscalogo_agent__/"

// extensionMayUse lista o que a extensão do navegador usa. O resto da API (chave do nó, conta,
// configuração) só atende em 127.0.0.1:9970.
func extensionMayUse(path string) bool {
	switch path {
	case "/api/version", "/api/status", "/api/scraper/lookup", "/api/scraper/tasks":
		return true
	}
	return false
}

// fromThisMachine compara a origem da conexão com os endereços deste computador.
func fromThisMachine(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	host, _, _ = strings.Cut(host, "%")
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

func (m *Manager) serveAgentAPIProxy(w http.ResponseWriter, r *http.Request) {
	// Os sites são públicos na malha; a API local não é.
	if !fromThisMachine(r) || !extensionMayUse(strings.TrimPrefix(r.URL.Path, strings.TrimSuffix(agentAPIPrefix, "/"))) {
		http.Error(w, "indisponível", http.StatusForbidden)
		return
	}
	// CORS só para a extensão: um site qualquer não pode ler a API por aqui.
	if origin := r.Header.Get("Origin"); strings.HasPrefix(origin, "chrome-extension://") || strings.HasPrefix(origin, "moz-extension://") {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Vary", "Origin")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	apiListen := m.cfg.API.Listen
	if apiListen == "" {
		apiListen = "127.0.0.1:9970"
	}
	target, err := url.Parse("http://" + apiListen + "/")
	if err != nil {
		http.Error(w, "API listen inválido", http.StatusInternalServerError)
		return
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Director = func(req *http.Request) {
		path := strings.TrimPrefix(req.URL.Path, "/__buscalogo_agent__")
		if path == "" {
			path = "/"
		}
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		if path == "/api/status" {
			// A extensão só quer saber se o Agent responde; o estado do computador não sai por um site.
			path = "/api/version"
		}
		// A extensão age de dentro da página do site hospedado aqui; a API recusa origens da rede.
		if o, err := url.Parse(req.Header.Get("Origin")); err == nil && o.Host != "" && strings.EqualFold(o.Host, r.Host) && m.findSite(hostOnly(r.Host)) != nil {
			req.Header.Del("Origin")
		}
		req.URL.Path = path
		req.Host = target.Host
		// Remove hop-by-hop headers that confuse o reverse proxy local.
		req.Header.Del("Accept-Encoding")
	}
	proxy.ServeHTTP(w, r)
}

func (m *Manager) findSite(host string) *Site {
	m.mu.RLock()
	defer m.mu.RUnlock()
	host = strings.ToLower(host)
	for i := range m.sites {
		if strings.EqualFold(m.sites[i].Host, host) {
			return &m.sites[i]
		}
	}
	return nil
}

func (m *Manager) serveStatic(w http.ResponseWriter, r *http.Request, site *Site) {
	root := m.ResolveRoot(site.Root)
	if root == "" {
		http.Error(w, "site sem root configurado", http.StatusInternalServerError)
		return
	}
	if _, err := os.Stat(root); err != nil {
		http.Error(w, "raiz do site indisponível: "+root, http.StatusInternalServerError)
		return
	}
	m.serveSPA(w, r, root)
}

func (m *Manager) serveProxy(w http.ResponseWriter, r *http.Request, site *Site) {
	upstream := site.Upstream
	if upstream == "" {
		http.Error(w, "site proxy sem upstream", http.StatusInternalServerError)
		return
	}
	m.mu.Lock()
	proxy, ok := m.proxies[site.Host]
	if !ok {
		target, err := url.Parse(upstream)
		if err != nil {
			m.mu.Unlock()
			http.Error(w, "upstream inválido: "+err.Error(), http.StatusInternalServerError)
			return
		}
		proxy = httputil.NewSingleHostReverseProxy(target)
		m.proxies[site.Host] = proxy
	}
	m.mu.Unlock()

	// ajusta Host para o upstream
	r.Host = hostOnly(r.Host)
	proxy.ServeHTTP(w, r)
}

// serveSPA serve arquivos estáticos com fallback para index.html (rotas client-side).
func (m *Manager) serveSPA(w http.ResponseWriter, r *http.Request, root string) {
	fs := http.Dir(root)
	fsh := http.FileServer(fs)

	upath := r.URL.Path
	if upath == "/" {
		upath = "/index.html"
	}
	full := filepath.Join(root, filepath.Clean("/"+upath))
	if fi, err := os.Stat(full); err == nil && !fi.IsDir() {
		if strings.HasSuffix(upath, ".html") {
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		}
		fsh.ServeHTTP(w, r)
		return
	}

	idx := filepath.Join(root, "index.html")
	if _, err := os.Stat(idx); err == nil {
		r2 := new(http.Request)
		*r2 = *r
		r2.URL.Path = "/"
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		fsh.ServeHTTP(w, r2)
		return
	}
	http.NotFound(w, r)
}

func hostOnly(h string) string {
	// IPv6 com porta: [addr]:port
	if strings.HasPrefix(h, "[") {
		if i := strings.Index(h, "]"); i >= 0 {
			return h[1:i]
		}
		return strings.Trim(h, "[]")
	}
	// IPv4/domínio com porta
	if i := strings.LastIndex(h, ":"); i >= 0 {
		return h[:i]
	}
	return h
}

func isLocalHost(h string) bool {
	h = hostOnly(h)
	return h == "127.0.0.1" || h == "::1" || h == "localhost"
}

// isIPAddress verifica se o host é um endereço IP (IPv4 ou IPv6 sem colchetes).
func isIPAddress(host string) bool {
	host = strings.Trim(host, "[]")
	return net.ParseIP(host) != nil
}

func (m *Manager) findDefaultSite() *Site {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i := range m.sites {
		if m.sites[i].Enabled {
			return &m.sites[i]
		}
	}
	return nil
}

// WriteHostsFile gera data/sites.hosts com cada host -> bind do servidor web.
func (m *Manager) WriteHostsFile() (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.writeHostsFileLocked()
}

func (m *Manager) writeHostsFileLocked() (string, error) {
	path, err := paths.SitesHostsFile()
	if err != nil {
		return "", err
	}
	addr := m.cfg.Web.Listen
	if addr == "" {
		addr = "127.0.0.1"
	}
	var b strings.Builder
	for _, s := range m.sites {
		if !s.Enabled {
			continue
		}
		h := strings.TrimSpace(s.Host)
		if h == "" {
			continue
		}
		fmt.Fprintf(&b, "%s %s\n", addr, h)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// SyncHosts recarrega sites do disco e reescreve o hosts file.
func (m *Manager) SyncHosts() error {
	if err := m.LoadSites(); err != nil {
		return err
	}
	_, err := m.WriteHostsFile()
	return err
}

func (m *Manager) Start() error {
	m.cicloMu.Lock()
	defer m.cicloMu.Unlock()
	return m.restart()
}

// start e stop: quem chama segura cicloMu.
func (m *Manager) start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.partida++
	m.ligado = true

	if err := m.loadSitesLocked(); err != nil {
		m.buf.Warnf("sites", "falha ao carregar sites: %v", err)
	}
	if _, err := m.writeHostsFileLocked(); err != nil {
		m.buf.Warnf("sites", "falha ao escrever hosts: %v", err)
	}

	port := m.cfg.Web.Port
	if port == 0 {
		port = 80
	}
	m.actualPort = port
	m.portFallback = false
	m.webRunning = false
	m.webError = ""

	go m.runWebServer(m.partida, port)
	go m.startTLS(m.partida)
	return nil
}

func (m *Manager) Restart() error {
	m.cicloMu.Lock()
	defer m.cicloMu.Unlock()
	return m.restart()
}

// restartSeLigado não religa o que foi parado: o próximo Start já usa o certificado novo.
func (m *Manager) restartSeLigado() error {
	m.cicloMu.Lock()
	defer m.cicloMu.Unlock()
	m.mu.RLock()
	ligado := m.ligado
	m.mu.RUnlock()
	if !ligado {
		return nil
	}
	return m.restart()
}

func (m *Manager) restart() error {
	if err := m.stop(); err != nil {
		m.buf.Warnf("sites", "parar servidor web: %v", err)
	}
	return m.start()
}

func (m *Manager) runWebServer(partida uint64, port int) {
	if m.tryListen(partida, port, false) {
		return
	}
	if port == 80 {
		m.tryListen(partida, 8080, true)
	}
}

// listen ocupa o endereço e registra o servidor numa só operação: um Stop ou vê o servidor, ou
// faz a partida desistir (atual = false). Sem isso, um servidor que ainda estava subindo ficava
// preso na porta, e o seguinte ia para a alternativa.
func (m *Manager) listen(partida uint64, addr string, registra func(net.Listener)) (ln net.Listener, atual bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if partida != m.partida {
		return nil, false, nil
	}
	if ln, err = net.Listen("tcp", addr); err == nil {
		registra(ln)
	}
	return ln, true, err
}

// daPartida executa f, com mu, só se a partida ainda for a atual.
func (m *Manager) daPartida(partida uint64, f func()) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if partida != m.partida {
		return false
	}
	f()
	return true
}

func (m *Manager) listenAddrs(port int) []string {
	if m.cfg.Web.ExternalListen {
		return []string{
			fmt.Sprintf("[::]:%d", port),
			fmt.Sprintf("127.0.0.1:%d", port),
		}
	}
	listen := m.cfg.Web.Listen
	if listen == "" {
		listen = "127.0.0.1"
	}
	return []string{fmt.Sprintf("%s:%d", listen, port)}
}

// tryListen devolve false só quando nenhuma porta abriu.
func (m *Manager) tryListen(partida uint64, port int, fallback bool) bool {
	handler := m.Handler()
	for _, addr := range m.listenAddrs(port) {
		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		}
		ln, atual, err := m.listen(partida, addr, func(ln net.Listener) {
			m.web = escuta{srv, ln}
			m.actualPort = port
			m.portFallback = fallback
			m.webRunning = true
			m.webError = ""
		})
		if !atual {
			return true
		}
		if err != nil {
			m.buf.Warnf("sites", "bind %s: %v", addr, err)
			continue
		}

		if fallback {
			m.buf.Warnf("sites", "servidor web em %s (fallback — porta 80 indisponível)", addr)
		} else {
			m.buf.Infof("sites", "servidor web em %s", addr)
		}
		if _, err := m.WriteHostsFile(); err != nil {
			m.buf.Warnf("sites", "falha ao reescrever hosts: %v", err)
		}

		err = srv.Serve(ln)
		m.daPartida(partida, func() {
			m.webRunning = false
			if err != nil && err != http.ErrServerClosed {
				m.webError = err.Error()
				m.buf.Errorf("sites", "servidor web em %s: %v", addr, err)
			}
		})
		return true
	}

	msg := fmt.Sprintf("não foi possível abrir a porta %d (ocupada ou sem permissão)", port)
	if !m.daPartida(partida, func() {
		m.webRunning = false
		m.webError = msg
	}) {
		return true
	}
	m.buf.Errorf("sites", "servidor web: %s", msg)
	return false
}

func (m *Manager) WebStatus() (running bool, actualPort int, fallback bool, errMsg string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.webRunning, m.actualPort, m.portFallback, m.webError
}

func (m *Manager) Stop() error {
	m.cicloMu.Lock()
	defer m.cicloMu.Unlock()
	return m.stop()
}

func (m *Manager) stop() error {
	m.mu.Lock()
	web, https := m.web, m.https
	m.web, m.https = escuta{}, escuta{}
	m.partida++
	m.ligado = false
	m.webRunning = false
	m.tlsRunning = false
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	first := web.fecha(ctx)
	if err := https.fecha(ctx); err != nil && first == nil {
		first = err
	}
	return first
}

// ActualPort retorna a porta efetiva do servidor web (pode ser fallback 8080).
func (m *Manager) ActualPort() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.actualPort != 0 {
		return m.actualPort
	}
	if m.cfg.Web.Port != 0 {
		return m.cfg.Web.Port
	}
	return 80
}

func (m *Manager) PortFallback() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.portFallback
}

// ListSites expõe as definições carregadas para a API.
func (m *Manager) ListSites() []Site {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Site, len(m.sites))
	copy(out, m.sites)
	return out
}
