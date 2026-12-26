package api

import (
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
)

// ProfileDNS é o perfil do binário buscalogo-dns: o nó só usa a rede
// (mesh + resolução .bl/.lo + rootCA), sem conta, scraper, busca P2P ou sites.
const ProfileDNS = "dns"

// SetProfile define o perfil do produto. Deve ser chamado antes de ListenAndServe.
func (s *Server) SetProfile(profile string) {
	s.profile = strings.TrimSpace(profile)
}

// Profile devolve o perfil atual ("" = Agent completo).
func (s *Server) Profile() string { return s.profile }

// dnsProfileBlocked lista o que não existe no cliente só-DNS. Os serviços por trás
// dessas rotas são nil nesse perfil, então a rota é recusada antes de chegar ao handler.
func dnsProfileBlocked(method, path string) bool {
	if path == "/api/account/me" {
		return false
	}
	for _, prefix := range []string{
		"/api/yggdrasil/identity", // entrega/troca a chave privada do nó
		"/api/account/",
		"/api/scraper/",
		"/api/couchdb/",
		"/api/p2p/",
		"/api/sites",
		"/api/web/",
		"/api/extension/",
	} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	switch path {
	case "/api/ca/issue", "/api/ca/renew", "/api/registry/register":
		return true
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return !dnsProfileMayChange(path)
}

// dnsProfileMayChange lista as únicas ações que alteram algo no cliente só-DNS. O daemon roda
// como root/SYSTEM e a API local não pede senha, então o resto fica fechado — em especial
// PUT /api/config, que aceita o caminho do binário do Yggdrasil.
func dnsProfileMayChange(path string) bool {
	switch path {
	case "/api/site/autorizar", "/api/site/registrar", "/api/site/endereco", "/api/site/dns", "/api/site/sair":
		return true // conferem origem e autorização em site_registro.go
	case "/api/ca/install-trust",
		"/api/registry/sync",
		"/api/registry/peers",
		"/api/system/restart-network",
		"/api/yggdrasil/setup-priv",
		"/api/dns-update/check",
		"/api/dns-update/enabled",
		"/api/dominios/registrar",
		"/api/dominios/endereco",
		"/api/dominios/transferir",
		"/api/dominios/codigo",
		"/api/dominios/recuperar":
		return true
	case "/api/shutdown":
		// Uso portátil no Linux: o app desktop encerra o daemon que ele mesmo abriu.
		return runtime.GOOS != "windows"
	}
	for _, prefix := range []string{"/api/dns/", "/api/service/yggdrasil/", "/api/service/coredns/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// foreignOrigin indica um pedido feito por uma página que não é o painel local. Navegadores
// sempre enviam Origin em POST/PUT/DELETE; sem isto, qualquer site .bl mexeria no cliente.
func foreignOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return true
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return host != "localhost" && (ip == nil || !ip.IsLoopback())
}

// profileGate recusa, no perfil só-DNS, as rotas de contribuição/hospedagem.
func (s *Server) profileGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Só o app desktop pode exibir o painel dentro de outra página: um site que o escondesse
		// em um quadro faria a pessoa clicar em "Registrar" sem ver.
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' http://127.0.0.1:* http://localhost:*")
		if s.profile == ProfileDNS && dnsProfileBlocked(r.Method, r.URL.Path) {
			writeErr(w, http.StatusNotFound, "indisponível no BuscaLogo DNS — instale o Agent completo para usar este recurso")
			return
		}
		if s.profile == ProfileDNS && r.Method != http.MethodGet && r.Method != http.MethodHead && foreignOrigin(r) && !strings.HasPrefix(r.URL.Path, "/api/site/") {
			writeErr(w, http.StatusForbidden, "ação permitida só pelo painel local")
			return
		}
		// Páginas .bl podem ler a API local (CORS); os domínios da pessoa a identificariam.
		if s.profile == ProfileDNS && strings.HasPrefix(r.URL.Path, "/api/dominios") && foreignOrigin(r) {
			writeErr(w, http.StatusForbidden, "disponível só no painel local")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// secretPath lista as rotas que entregam chaves, senhas ou registros internos.
func secretPath(path string) bool {
	switch path {
	case "/api/yggdrasil/identity", "/api/account/export", "/api/account/import", "/api/config", "/api/p2p/config", "/api/scraper/config", "/api/couchdb/regenerate-password", reparoPath:
		return true
	}
	return strings.HasPrefix(path, "/api/logs/")
}

// fromPanel diz se o pedido vem do painel deste computador, ou de quem tem a senha da API ou
// sessão própria. O painel aberto pela rede (http://192.168.0.5:9970) manda esse endereço como
// origem: ele só vale se for o mesmo a que o pedido chegou, e com a senha ou a sessão.
func (s *Server) fromPanel(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	foreign := foreignOrigin(r)
	if foreign && !strings.EqualFold(originHost(r), r.Host) {
		return false
	}
	return !foreign && fromThisMachine(r) || s.tokenOK(r) || s.accountFromRequest(r) != nil
}

// fromThisMachine diz se o pedido saiu deste computador, sem passar por outro servidor, e para um
// endereço dele. O nome no Host importa: um site pode apontar o próprio nome para 127.0.0.1, e o
// navegador passaria a tratar a API como parte desse site.
func fromThisMachine(r *http.Request) bool {
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(from)
	return ip != nil && ip.IsLoopback() && r.Header.Get("X-Forwarded-For") == "" && ownHost(r.Host)
}

// ownHost aceita localhost e os endereços IP deste computador, com ou sem a porta.
func ownHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && isOwnIP(ip)
}

// secretGate protege essas rotas, inclusive na leitura: só o painel deste computador, ou quem
// tem a senha da API ou sessão própria. Estar alguém conectado no Agent não basta, porque a
// porta pode estar aberta para a malha e sites .bl podem ler a API local.
func (s *Server) secretGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secretPath(r.URL.Path) && r.Method != http.MethodOptions {
			if !s.fromPanel(r) {
				writeErr(w, http.StatusForbidden, "disponível só no painel deste computador")
				return
			}
		}
		// Um site da rede lê o que é público e nada mais: nem o estado deste computador, nem mudanças.
		if webOrigin(r) && r.Method != http.MethodOptions && strings.HasPrefix(r.URL.Path, "/api/") && !s.tokenOK(r) {
			read := r.Method == http.MethodGet || r.Method == http.MethodHead
			if !openToWeb(r.URL.Path) || !read && !strings.HasPrefix(r.URL.Path, "/api/site/") {
				writeErr(w, http.StatusForbidden, "disponível só no painel deste computador")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// webOrigin diz se quem pede é uma página de outro site: nem o painel, nem o app desktop, nem uma
// extensão do navegador.
func webOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	return (strings.HasPrefix(o, "http") || o == "null") && foreignOrigin(r) && !strings.EqualFold(originHost(r), r.Host)
}

// openToWeb lista o que qualquer página pode pedir: a versão do programa e o que já é público na
// rede. As rotas /api/site/ conferem por conta própria a origem e a autorização da pessoa.
func openToWeb(path string) bool {
	switch path {
	case "/api/version", "/api/registry", "/api/ca/root", "/dns-query", "/api/dns-query":
		return true
	case "/api/registry/status", "/api/registry/bootstrap", "/api/registry/peers":
		return false
	}
	return strings.HasPrefix(path, "/api/site/") || strings.HasPrefix(path, "/api/registry/")
}

func originHost(r *http.Request) string {
	u, err := url.Parse(r.Header.Get("Origin"))
	if err != nil {
		return ""
	}
	return u.Host
}
