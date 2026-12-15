package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
)

func TestDNSProfileBlocked(t *testing.T) {
	cases := []struct {
		method, path string
		blocked      bool
	}{
		{http.MethodGet, "/api/status", false},
		{http.MethodGet, "/api/account/me", false},
		{http.MethodGet, "/api/dns/status", false},
		{http.MethodPost, "/api/dns/enable-system", false},
		{http.MethodGet, "/api/registry", false},
		{http.MethodGet, "/api/registry/buscalogo.bl", false},
		{http.MethodPost, "/api/registry/sync", false},
		{http.MethodPost, "/api/registry/peers", false},
		{http.MethodGet, "/api/ca/root", false},
		{http.MethodPost, "/api/ca/install-trust", false},
		{http.MethodGet, "/api/yggdrasil/info", false},
		{http.MethodGet, "/dns-query", false},
		{http.MethodGet, "/", false},

		{http.MethodPost, "/api/account/register", true},
		{http.MethodPost, "/api/account/login", true},
		{http.MethodGet, "/api/scraper/tasks", true},
		{http.MethodGet, "/api/couchdb/info", true},
		{http.MethodGet, "/api/p2p/status", true},
		{http.MethodGet, "/api/sites", true},
		{http.MethodDelete, "/api/sites/exemplo.bl", true},
		{http.MethodPost, "/api/web/restart", true},
		{http.MethodGet, "/api/extension/info", true},
		{http.MethodPost, "/api/ca/issue", true},
		{http.MethodPost, "/api/ca/renew", true},
		{http.MethodPost, "/api/registry/register", true},
		{http.MethodPost, "/api/registry/exemplo.bl/update", true},
		{http.MethodPost, "/api/registry/exemplo.bl/transfer", true},

		{http.MethodPost, "/api/system/restart-network", false},
		{http.MethodGet, "/api/dns-update/status", false},
		{http.MethodGet, "/api/dominios", false},
		{http.MethodPost, "/api/dominios/registrar", false},
		{http.MethodPost, "/api/registry/event", true},
		{http.MethodPost, "/api/dns-update/check", false},
		{http.MethodPost, "/api/dns-update/enabled", false},
		{http.MethodPost, "/api/update/install", true},
		{http.MethodPost, "/api/service/yggdrasil/restart", false},
		{http.MethodGet, "/api/config", false},
		{http.MethodPut, "/api/config", true},
		{http.MethodGet, "/api/yggdrasil/identity", true},
		{http.MethodPost, "/api/yggdrasil/identity", true},
		{http.MethodPost, "/api/system/restart", true},
		{http.MethodPost, "/api/update/install", true},
		{http.MethodPost, "/api/open-url", true},
	}
	for _, c := range cases {
		if got := dnsProfileBlocked(c.method, c.path); got != c.blocked {
			t.Errorf("%s %s: blocked=%v, esperado %v", c.method, c.path, got, c.blocked)
		}
	}
}

// Servidor no perfil só-DNS, com todos os serviços opcionais nil (como em cmd/dns).
func newDNSProfileServer(t *testing.T) (*Server, string) {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	cfg := config.Default()
	if err := cfg.ApplyDNSClientDefaults(); err != nil {
		t.Fatal(err)
	}
	s := New(cfg, logx.NewBuffer(64), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	s.SetProfile(ProfileDNS)
	return s, cfg.API.Listen
}

func TestDNSProfileServer(t *testing.T) {
	s, host := newDNSProfileServer(t)
	do := func(method, path string) (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest(method, "http://"+host+path, nil)
		rec := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec, body
	}

	// Sem conta: o painel não pode pedir cadastro nem login.
	rec, me := do(http.MethodGet, "/api/account/me")
	if rec.Code != http.StatusOK {
		t.Fatalf("account/me: status %d", rec.Code)
	}
	if me["profile"] != ProfileDNS || me["account_disabled"] != true || me["locked"] != false || me["setup_required"] != false {
		t.Errorf("account/me deveria liberar o painel: %v", me)
	}

	rec, st := do(http.MethodGet, "/api/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
	if st["profile"] != ProfileDNS {
		t.Errorf("status.profile = %v", st["profile"])
	}

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/sites"},
		{http.MethodPost, "/api/account/register"},
		{http.MethodGet, "/api/scraper/tasks"},
		{http.MethodPost, "/api/ca/renew"},
		{http.MethodPost, "/api/registry/register"},
	} {
		if rec, _ := do(c.method, c.path); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: status %d, esperado 404", c.method, c.path, rec.Code)
		}
	}

	// rootCA pública vem do provider quando não há sites nem Authority.
	s.SetRootProvider(func() []byte { return []byte("-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n") })
	if rec, _ := do(http.MethodGet, "/api/ca/root"); rec.Code != http.StatusOK {
		t.Errorf("ca/root: status %d", rec.Code)
	}
}

// O Agent completo não pode ser afetado pela trava de perfil.
func TestProfileGateIgnoresFullAgent(t *testing.T) {
	s, host := newDNSProfileServer(t)
	s.SetProfile("")
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/account/register", nil)
	rec := httptest.NewRecorder()
	s.srv.Handler.ServeHTTP(rec, req)
	if rec.Code == http.StatusNotFound {
		t.Errorf("perfil vazio não deveria bloquear rotas (status %d)", rec.Code)
	}
}

func TestDNSProfileRejectsForeignOrigin(t *testing.T) {
	s, host := newDNSProfileServer(t)
	for origin, forbidden := range map[string]bool{
		"":                           false,
		"http://" + host:             false,
		"http://localhost:41234":     false,
		"https://malicioso.bl":       true,
		"https://127.0.0.1.evil.com": true,
		"null":                       true,
		"chrome-extension://abc":     true,
	} {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/service/coredns/stop", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(rec, req)
		if got := rec.Code == http.StatusForbidden; got != forbidden {
			t.Errorf("Origin %q: status %d, esperado proibido=%v", origin, rec.Code, forbidden)
		}
	}
}
