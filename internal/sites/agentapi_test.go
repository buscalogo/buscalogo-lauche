package sites

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"buscalogo-agent/internal/config"
)

func TestAPILocalNaoVazaPelosSites(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.URL.Path)) }))
	defer api.Close()
	cfg := config.Default()
	cfg.API.Listen = strings.TrimPrefix(api.URL, "http://")
	m := New(cfg, nil)
	cases := []struct {
		from, path, fwd string
		want            int
	}{
		{"127.0.0.1:5", "/api/version", "", 200},
		{"127.0.0.1:5", "/api/scraper/lookup", "", 200},
		{"[200::9]:5", "/api/version", "", 403},
		{"127.0.0.1:5", "/api/version", "200::9", 403},
		{"127.0.0.1:5", "/api/yggdrasil/identity", "", 403},
		{"127.0.0.1:5", "/api/scraper/../yggdrasil/identity", "", 403},
		{"127.0.0.1:5", "/api/site/registrar", "", 403},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path, r.RemoteAddr = "/__buscalogo_agent__"+c.path, c.from
		r.Header.Set("Origin", "https://mau.example")
		if c.fwd != "" {
			r.Header.Set("X-Forwarded-For", c.fwd)
		}
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, r)
		if w.Code != c.want || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%+v: %d %v", c, w.Code, w.Header())
		}
	}
}

// A extensão pede a página a partir do próprio site hospedado aqui, então o pedido leva a origem
// do site; a API recusa origens da rede e só confia neste caminho quando os dois são o mesmo.
func TestExtensaoNaPaginaHospedadaAqui(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.URL.Path + " " + r.Header.Get("Origin")))
	}))
	defer api.Close()
	cfg := config.Default()
	cfg.API.Listen = strings.TrimPrefix(api.URL, "http://")
	m := New(cfg, nil)
	m.sites = []Site{{Host: "meu.bl", Type: "static", Enabled: true}}
	for _, c := range []struct{ host, origem, path, quer string }{
		{"meu.bl", "http://meu.bl", "/api/scraper/tasks", "/api/scraper/tasks "},
		{"meu.bl:8080", "http://meu.bl:8080", "/api/scraper/tasks", "/api/scraper/tasks "},
		{"meu.bl", "http://mau.bl", "/api/scraper/tasks", "/api/scraper/tasks http://mau.bl"},
		{"mau.bl", "http://mau.bl", "/api/scraper/tasks", "/api/scraper/tasks http://mau.bl"},
		// A página só precisa saber se o Agent está no ar, não o estado dele.
		{"meu.bl", "", "/api/status", "/api/version "},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.Host, r.URL.Path, r.RemoteAddr = c.host, "/__buscalogo_agent__"+c.path, "127.0.0.1:5"
		if c.origem != "" {
			r.Header.Set("Origin", c.origem)
		}
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, r)
		if w.Body.String() != c.quer {
			t.Errorf("%+v: %d %q", c, w.Code, w.Body.String())
		}
	}
}
