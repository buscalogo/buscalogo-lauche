package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/subdominio"
)

// siteDomains lista os domínios da pessoa com o que o painel edita.
func (s *Server) siteDomains(pub ed25519.PublicKey) ([]map[string]any, error) {
	out := []map[string]any{}
	if pub == nil {
		return out, nil
	}
	list, err := s.ledger.Store().ListDNS()
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if !bytes.Equal(d.Owner, pub) {
			continue
		}
		m := map[string]any{"dominio": d.Domain, "enderecos": d.AAAA, "registros": subdominio.Parse(d.TXT), "versao": d.Nonce}
		if st, err := s.ledger.Store().GetState(d.Domain); err == nil && st != nil {
			m["registrado_em"], m["alterado_em"] = st.RegisterTS, st.UpdatedAt
		}
		out = append(out, m)
	}
	return out, nil
}

// siteSaveDNS troca o endereço principal e os subdomínios de uma vez, com uma só assinatura.
func (s *Server) siteSaveDNS(w http.ResponseWriter, r *http.Request, _ string) {
	var b struct {
		Domain  string              `json:"dominio"`
		Addrs   []string            `json:"enderecos"`
		Records []subdominio.Record `json:"registros"`
		Version uint64              `json:"versao"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&b); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido ilegível")
		return
	}
	b.Domain = ledger.NormalizeDomain(b.Domain)
	cur, err := s.ledger.Store().GetDNS(b.Domain)
	if err != nil || cur == nil {
		writeErr(w, http.StatusNotFound, "%s não está registrado", b.Domain)
		return
	}
	if cur.Nonce != b.Version {
		writeErr(w, http.StatusConflict, "este domínio mudou em outro lugar; confira e salve de novo")
		return
	}
	recs := ledger.Records{TTL: cur.TTL}
	for _, a := range b.Addrs {
		ip, err := s.addressOrSelf(a)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "%v", err)
			return
		}
		if !slices.Contains(recs.AAAA, ip) {
			recs.AAAA = append(recs.AAAA, ip)
		}
	}
	if len(recs.AAAA) == 0 || len(recs.AAAA) > 4 {
		writeErr(w, http.StatusBadRequest, "informe de 1 a 4 endereços principais")
		return
	}
	if recs.TXT, err = subdominio.Replace(cur.TXT, b.Records); err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	s.ownerSign(w, ledger.TypeUpdate, b.Domain, recs, nil)
}

type proxyBody struct {
	Host    string `json:"nome"`
	Target  string `json:"destino"`
	Enabled bool   `json:"ligado"`
}

// publishHandler exige a segunda permissão e que o nome seja da pessoa.
func (s *Server) publishHandler(fn func(http.ResponseWriter, proxyBody)) http.HandlerFunc {
	return s.siteHandler(true, func(w http.ResponseWriter, r *http.Request, origin string) {
		if s.sites == nil {
			writeErr(w, http.StatusNotFound, "publicar sites precisa do BuscaLogo Agent completo")
			return
		}
		if !slices.Contains(siteGrants(), origin+publishGrant) {
			writeErr(w, http.StatusForbidden, "autorize no aplicativo a publicação de programas deste computador")
			return
		}
		var b proxyBody
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil {
			writeErr(w, http.StatusBadRequest, "pedido ilegível")
			return
		}
		b.Host = strings.ToLower(strings.TrimSpace(b.Host))
		pub, _ := s.ownerPublic()
		if !subdominio.ValidHost(b.Host) || pub == nil || !s.ownsName(pub, b.Host) {
			writeErr(w, http.StatusForbidden, "%s não é um domínio seu", b.Host)
			return
		}
		fn(w, b)
	})
}

func (s *Server) ownsName(pub ed25519.PublicKey, host string) bool {
	d, err := s.ledger.Store().GetDNS(subdominio.Apex(host))
	return err == nil && d != nil && bytes.Equal(d.Owner, pub)
}

func (s *Server) siteProxies(pub ed25519.PublicKey) []map[string]any {
	var cert []string
	if info := s.sites.LeafCertInfo(); info["leaf_ca_signed"] == true {
		cert, _ = info["leaf_dns"].([]string)
	}
	editable := map[string]bool{}
	for _, c := range s.cfg.Snapshot().Sites {
		editable[strings.ToLower(c.Host)] = c.Type == "proxy"
	}
	out := []map[string]any{}
	for _, st := range s.sites.ListSites() {
		host := strings.ToLower(st.Host)
		if !s.ownsName(pub, host) {
			continue
		}
		m := map[string]any{"nome": host, "ligado": st.Enabled, "tipo": st.Type, "editavel": editable[host],
			"certificado": slices.ContainsFunc(cert, func(c string) bool { return certCovers(c, host) })}
		if st.Type == "proxy" {
			m["destino"] = config.MascaraURL(st.Upstream) // a pasta de um site estático fica só no aplicativo
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b map[string]any) int { return strings.Compare(a["nome"].(string), b["nome"].(string)) })
	return out
}

func certCovers(name, host string) bool {
	name = strings.ToLower(name)
	if rest, ok := strings.CutPrefix(name, "*."); ok {
		label, tail, _ := strings.Cut(host, ".")
		return label != "" && tail == rest
	}
	return name == host
}

// proxyTarget aceita um programa deste computador ou da rede local. Recusa nomes (que podem
// mudar de endereço depois) e os serviços internos do Agent, que não têm senha.
func (s *Server) proxyTarget(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if _, err := strconv.Atoi(raw); err == nil {
		raw = "127.0.0.1:" + raw
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("destino inválido: use a porta do programa, como 3000, ou 192.168.0.10:3000")
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() && !ip.IsPrivate() || subdominio.MeshIP(host) != "" {
		return "", errors.New("o destino precisa ser um programa deste computador ou da sua rede local")
	}
	port, err := strconv.Atoi(u.Port())
	if u.Port() == "" {
		port, err = map[string]int{"http": 80, "https": 443}[u.Scheme], nil
	}
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("porta inválida")
	}
	cfg := s.cfg.Snapshot()
	blocked := []int{cfg.Web.Port, cfg.Web.TLS.Port, cfg.CouchDB.Port, cfg.Registry.ListenPort, cfg.Registry.ListenPort + 1, 4369, 4401, 4402, 4403, 5984, 9970}
	if _, p, err := net.SplitHostPort(cfg.API.Listen); err == nil {
		n, _ := strconv.Atoi(p)
		blocked = append(blocked, n)
	}
	if slices.Contains(blocked, port) && isOwnIP(ip) {
		return "", fmt.Errorf("a porta %d é usada pelo próprio BuscaLogo e não pode ser publicada", port)
	}
	u.Host = net.JoinHostPort(ip.String(), strconv.Itoa(port))
	return strings.TrimSuffix(u.String(), "/"), nil
}

func isOwnIP(ip net.IP) bool {
	if ip.IsLoopback() {
		return true
	}
	addrs, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(addrs, func(a net.Addr) bool {
		n, ok := a.(*net.IPNet)
		return ok && n.IP.Equal(ip)
	})
}

// changeSites grava a lista e aplica sem reiniciar.
func (s *Server) changeSites(w http.ResponseWriter, fn func([]config.Site) []config.Site) {
	s.sitesMu.Lock()
	defer s.sitesMu.Unlock()
	old := s.cfg.Snapshot().Sites
	s.cfg.SetSites(fn(slices.Clone(old)))
	if err := s.cfg.Save(); err != nil {
		s.cfg.SetSites(old)
		writeErr(w, http.StatusInternalServerError, "salvar: %v", err)
		return
	}
	if err := s.sites.SyncHosts(); err != nil {
		s.buf.Warnf("api", "sync hosts: %v", err)
	}
	if s.coredns != nil {
		_, _ = s.coredns.WriteCorefile()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) siteSaveProxy(w http.ResponseWriter, b proxyBody) {
	target, err := s.proxyTarget(b.Target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	if !s.mayEditSite(w, b.Host) {
		return
	}
	s.changeSites(w, func(list []config.Site) []config.Site {
		list = slices.DeleteFunc(list, func(c config.Site) bool { return strings.EqualFold(c.Host, b.Host) })
		return append(list, config.Site{Host: b.Host, Type: "proxy", Upstream: target, Enabled: b.Enabled})
	})
	// Só pede certificado se faltar: cada pedido troca o de todos os sites.
	names, _ := s.sites.LeafCertInfo()["leaf_dns"].([]string)
	if b.Enabled && !slices.ContainsFunc(names, func(c string) bool { return certCovers(c, b.Host) }) {
		s.tryRenewSiteTLS()
	}
}

func (s *Server) siteRemoveProxy(w http.ResponseWriter, b proxyBody) {
	if !s.mayEditSite(w, b.Host) {
		return
	}
	s.changeSites(w, func(list []config.Site) []config.Site {
		return slices.DeleteFunc(list, func(c config.Site) bool { return strings.EqualFold(c.Host, b.Host) })
	})
}

// mayEditSite protege pastas publicadas e sites definidos em arquivo: só o aplicativo mexe neles.
func (s *Server) mayEditSite(w http.ResponseWriter, host string) bool {
	inConfig := slices.ContainsFunc(s.cfg.Snapshot().Sites, func(c config.Site) bool { return strings.EqualFold(c.Host, host) && c.Type == "proxy" })
	for _, st := range s.sites.ListSites() {
		if strings.EqualFold(st.Host, host) && !inConfig {
			writeErr(w, http.StatusConflict, "%s já publica uma pasta; mude isso no aplicativo", host)
			return false
		}
	}
	return true
}

func (s *Server) siteTestProxy(w http.ResponseWriter, b proxyBody) {
	target, err := s.proxyTarget(b.Target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u, _ := url.Parse(target)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", u.Host)
	if err == nil {
		_ = conn.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"responde": err == nil, "destino": target})
}
