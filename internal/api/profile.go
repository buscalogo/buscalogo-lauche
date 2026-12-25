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
		if s.profile == ProfileDNS {
			// Só o app desktop pode exibir o painel dentro de outra página: um site que o
			// escondesse em um quadro faria a pessoa clicar em "Registrar" sem ver.
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' http://127.0.0.1:* http://localhost:*")
		}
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
	case "/api/yggdrasil/identity", "/api/account/export", "/api/account/import", "/api/config", "/api/p2p/config", "/api/scraper/config":
		return true
	}
	return strings.HasPrefix(path, "/api/logs/")
}

// fromPanel diz se o pedido vem do painel deste computador, ou de quem tem a senha da API ou
// sessão própria.
func (s *Server) fromPanel(r *http.Request) bool {
	if foreignOrigin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback() && r.Header.Get("X-Forwarded-For") == "" || s.tokenOK(r) || s.accountFromRequest(r) != nil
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
		// Páginas .bl podem ler o que é público, mas não mudar nada (publicar pastas, trocar peers…).
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			web := strings.HasPrefix(r.Header.Get("Origin"), "http") || r.Header.Get("Origin") == "null"
			if web && foreignOrigin(r) && r.URL.Path != "/api/scraper/tasks" && !strings.HasPrefix(r.URL.Path, "/api/site/") &&
				!strings.EqualFold(originHost(r), r.Host) && !s.tokenOK(r) {
				writeErr(w, http.StatusForbidden, "ação permitida só pelo painel local")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func originHost(r *http.Request) string {
	u, err := url.Parse(r.Header.Get("Origin"))
	if err != nil {
		return ""
	}
	return u.Host
}
