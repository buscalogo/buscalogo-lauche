package api

import (
	"net/http/httptest"
	"testing"

	"buscalogo-agent/internal/config"
)

func TestChavesSoNoPainelLocal(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:9970", "[::]:9970"} {
		cfg := config.Default()
		cfg.API.Listen = listen
		cfg.API.Token = "senha-de-teste"
		s := New(cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		for _, path := range []string{"/api/yggdrasil/identity", "/api/account/export", "/api/config", "/api/logs/recent"} {
			try := func(from, header, value string) (code int) {
				// Sem os serviços, passar pela proteção pode terminar em pânico; aqui só importa o 403.
				defer func() { _ = recover() }()
				r := httptest.NewRequest("GET", path, nil)
				r.Host, r.RemoteAddr = "127.0.0.1:9970", from
				if header != "" {
					r.Header.Set(header, value)
				}
				w := httptest.NewRecorder()
				s.srv.Handler.ServeHTTP(w, r)
				return w.Code
			}
			for name, code := range map[string]int{
				"rede":            try("[200::9]:1", "", ""),
				"repassado":       try("127.0.0.1:1", "X-Forwarded-For", "200::9"),
				"site .bl":        try("127.0.0.1:1", "Origin", "https://mau.bl"),
				"outro site":      try("127.0.0.1:1", "Sec-Fetch-Site", "cross-site"),
				"senha de outrem": try("[200::9]:1", "Authorization", "Bearer errada"),
			} {
				if code != 403 {
					t.Errorf("%s %s por %s: %d", listen, path, name, code)
				}
			}
			if try("127.0.0.1:1", "Origin", "http://127.0.0.1:9970") == 403 || try("[200::9]:1", "Authorization", "Bearer senha-de-teste") == 403 {
				t.Errorf("%s %s: painel local ou senha certa recusados", listen, path)
			}
		}
	}
}

func TestSiteNaoMudaOAgent(t *testing.T) {
	cfg := config.Default()
	cfg.API.Listen = "127.0.0.1:9970"
	s := New(cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	post := func(path, origin string) (code int) {
		defer func() { _ = recover() }()
		r := httptest.NewRequest("POST", path, nil)
		r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1"
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, o := range []string{"https://mau.bl", "null"} {
		if c := post("/api/sites", o); c != 403 {
			t.Errorf("%s publicou um site: %d", o, c)
		}
	}
	for _, o := range []string{"http://127.0.0.1:9970", "chrome-extension://abc"} {
		if c := post("/api/sites", o); c == 403 {
			t.Errorf("%s foi recusado", o)
		}
	}
}
