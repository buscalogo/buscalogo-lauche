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
