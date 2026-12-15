package api

import (
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/paths"
)

// O site de registro usa a chave deste computador sem nunca recebê-la: ele pede, o programa
// confere a origem e a autorização da pessoa, e assina aqui. Transferir um domínio e ver o
// código de recuperação continuam só no programa, porque não têm volta.

// registrySites são os únicos sites atendidos.
var registrySites = []string{"https://registro.bl", "https://register.bl"}

//go:embed autorizar.html
var authorizePage []byte

// publishGrant marca a segunda permissão: abrir programas deste computador para a rede.
const publishGrant = " publicar"

var siteGrantMu sync.Mutex

func siteGrantPath() (string, error) {
	dir, err := paths.Data()
	return filepath.Join(dir, "sites-autorizados.json"), err
}

func siteGrants() []string {
	var list []string
	if p, err := siteGrantPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &list)
		}
	}
	return list
}

func setSiteGrant(site string, on bool) error {
	siteGrantMu.Lock()
	defer siteGrantMu.Unlock()
	list := slices.DeleteFunc(siteGrants(), func(s string) bool { return s == site || strings.TrimSuffix(s, publishGrant) == site && !on })
	if on {
		list = append(list, site)
	}
	p, err := siteGrantPath()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(list)
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// localRequest recusa quem não está neste computador: fora do navegador dá para inventar a
// origem, então ela só vale em conexões locais e sem repasse.
func (s *Server) localRequest(r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return !s.apiExposed() && ip != nil && ip.IsLoopback() && r.Header.Get("X-Forwarded-For") == ""
}

// siteHandler atende só os sites de registro; com needGrant, só depois da autorização.
func (s *Server) siteHandler(needGrant bool, fn func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if !s.localRequest(r) || !slices.Contains(registrySites, origin) {
			writeErr(w, http.StatusForbidden, "disponível só para o site de registro")
			return
		}
		if s.ledger == nil || s.owner == nil && s.account == nil {
			writeErr(w, http.StatusNotFound, "este programa não registra domínios")
			return
		}
		if needGrant && !slices.Contains(siteGrants(), origin) {
			writeErr(w, http.StatusUnauthorized, "autorize o site no aplicativo")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		fn(w, r, origin)
	}
}

// siteState: antes da autorização só diz que o programa existe.
func (s *Server) siteState(w http.ResponseWriter, _ *http.Request, origin string) {
	out := map[string]any{"instalado": true, "autorizado": false, "painel": 2}
	if grants := siteGrants(); slices.Contains(grants, origin) {
		pub, err := s.ownerPublic()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "%v", err)
			return
		}
		list, err := s.siteDomains(pub)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "%v", err)
			return
		}
		out["autorizado"] = true
		out["cadastro_ativo"] = pub != nil
		out["registro_aberto"] = s.ledger.Policy() != nil
		out["chave"] = hex.EncodeToString(pub)
		out["dominios"] = list
		out["pode_publicar"] = s.sites != nil
		out["publicar"] = s.sites != nil && slices.Contains(grants, origin+publishGrant)
		if s.sites != nil && out["publicar"] == true {
			out["sites"] = s.siteProxies(pub)
		}
		out["aplicativo"] = map[bool]string{true: "dns", false: "agent"}[s.owner != nil]
		if s.ygg != nil {
			out["meu_endereco"] = s.ygg.SelfAddress()
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) siteAction(fn func(http.ResponseWriter, ownerBody)) http.HandlerFunc {
	return s.siteHandler(true, func(w http.ResponseWriter, r *http.Request, _ string) {
		var b ownerBody
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil {
			writeErr(w, http.StatusBadRequest, "pedido ilegível")
			return
		}
		b.Domain = ledger.NormalizeDomain(b.Domain)
		fn(w, b)
	})
}

func (s *Server) siteLeave(w http.ResponseWriter, _ *http.Request, origin string) {
	if err := setSiteGrant(origin, false); err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthorizePage(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	// Ninguém pode exibir esta página em um quadro para roubar o clique.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	_, _ = w.Write(authorizePage)
}

// handleAuthorizeSite só aceita o clique feito na página local.
func (s *Server) handleAuthorizeSite(w http.ResponseWriter, r *http.Request) {
	u, err := url.Parse(r.Header.Get("Origin"))
	if !s.localRequest(r) || err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		writeErr(w, http.StatusForbidden, "autorize pela página do aplicativo")
		return
	}
	var b struct {
		Site     string `json:"site"`
		Publicar bool   `json:"publicar"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&b)
	if !slices.Contains(registrySites, b.Site) {
		writeErr(w, http.StatusBadRequest, "site desconhecido")
		return
	}
	// No cliente leve a chave nasce aqui; no Agent é preciso ter entrado na conta.
	if _, err := s.ownerKey(); err != nil {
		writeErr(w, http.StatusUnauthorized, "%v", err)
		return
	}
	grant := b.Site
	if b.Publicar {
		// A página só explica a publicação; a entrada no site tem que ter sido aceita antes.
		if s.sites == nil || !slices.Contains(siteGrants(), b.Site) {
			writeErr(w, http.StatusForbidden, "entre no site primeiro")
			return
		}
		grant += publishGrant
	}
	err = setSiteGrant(grant, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
