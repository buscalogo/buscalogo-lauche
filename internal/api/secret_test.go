package api

import (
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"buscalogo-agent/internal/account"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/logx"
)

func TestChavesSoNoPainelLocal(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:9970", "[::]:9970"} {
		cfg := config.Default()
		cfg.API.Listen = listen
		cfg.API.Token = "senha-de-teste"
		s := New(cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		for _, path := range []string{"/api/yggdrasil/identity", "/api/account/export", "/api/account/import", "/api/config", "/api/p2p/config", "/api/scraper/config",
			"/api/couchdb/regenerate-password", "/api/logs/recent"} {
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

// O painel aberto por outro computador manda o próprio endereço na origem. Com a sessão de quem
// entrou, ou a senha da API, ele vale como o painel local; sem elas, não.
func TestPainelAbertoPelaRede(t *testing.T) {
	const corpo = `{"username":"akira","password":"secret12"}`
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	cfg := config.Default()
	cfg.API.Listen = "0.0.0.0:9970"
	cfg.API.Token = "senha-de-teste"
	// Um CouchDB de mentira na pasta temporária: o teste não olha o que estiver instalado.
	cfg.CouchDB.Port, cfg.CouchDB.Mode, cfg.CouchDB.ExternalPath = 1, "external", t.TempDir()
	if err := os.Mkdir(filepath.Join(cfg.CouchDB.ExternalPath, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.CouchDB.ExternalPath, "bin", "couchdb"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	buf := logx.NewBuffer(16)
	s := New(cfg, buf, nil, nil, couchdb.New(cfg, buf), nil, account.New(nil, nil), nil, nil, nil, nil, nil, nil)
	pede := func(metodo, caminho, corpo, host, origem string, cab ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
		r.Host, r.RemoteAddr = host, "192.168.0.9:1"
		if origem != "" {
			r.Header.Set("Origin", origem)
		}
		for i := 0; i < len(cab); i += 2 {
			r.Header.Set(cab[i], cab[i+1])
		}
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		return w
	}
	const host, rede = "192.168.0.5:9970", "http://192.168.0.5:9970"
	if w := pede("POST", "/api/account/register", corpo, host, rede); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w := pede("POST", "/api/account/login", corpo, host, rede)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	cookie := strings.Split(w.Header().Get("Set-Cookie"), ";")[0]

	for _, caso := range []struct {
		nome, metodo, caminho, host, origem string
		cab                                 []string
		passa                               bool
	}{
		{"sessão", "GET", "/api/config", host, rede, []string{"Cookie", cookie}, true},
		{"senha da API", "GET", "/api/config", host, rede, []string{"Authorization", "Bearer senha-de-teste"}, true},
		{"sem nada", "GET", "/api/config", host, rede, nil, false},
		{"sessão falsa", "GET", "/api/config", host, rede, []string{"Cookie", strings.Split(cookie, "=")[0] + "=x"}, false},
		{"outro site com a sessão", "GET", "/api/config", host, "https://mau.bl", []string{"Cookie", cookie}, false},
		{"outra porta com a sessão", "GET", "/api/config", host, "http://192.168.0.5:8080", []string{"Cookie", cookie}, false},
		{"navegador diz que é de fora", "GET", "/api/config", host, rede, []string{"Cookie", cookie, "Sec-Fetch-Site", "cross-site"}, false},
		{"trocar a senha do CouchDB", "POST", "/api/couchdb/regenerate-password", host, rede, []string{"Cookie", cookie}, true},
		{"trocar a senha do CouchDB, de outro site", "POST", "/api/couchdb/regenerate-password", host, "https://mau.bl", []string{"Cookie", cookie}, false},
	} {
		if w := pede(caso.metodo, caso.caminho, "{}", caso.host, caso.origem, caso.cab...); (w.Code != 403 && w.Code != 401) != caso.passa {
			t.Errorf("%s: %d", caso.nome, w.Code)
		}
	}
	if w := pede("POST", "/api/account/register", `{"username":"outra","password":"secret12","substituir_conta":true}`, host, rede, "Cookie", cookie); w.Code != 200 {
		t.Errorf("substituir a conta: %d %s", w.Code, w.Body)
	}
}

// Um site pode apontar o próprio nome para 127.0.0.1 e ler a API como se fosse a página dela. O
// navegador ainda manda o nome do site no Host.
func TestNomeDeOutroSiteApontadoParaCa(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	cfg := config.Default()
	cfg.API.Listen = "0.0.0.0:9970"
	s := New(cfg, logx.NewBuffer(16), nil, nil, nil, nil, account.New(nil, nil), nil, nil, nil, nil, nil, nil)
	pede := func(host string) int {
		r := httptest.NewRequest("GET", "/api/config", nil)
		r.Host, r.RemoteAddr = host, "127.0.0.1:1"
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, h := range []string{"mau.exemplo:9970", "mau.exemplo", "127.0.0.1.mau.exemplo:9970", "203.0.113.7:9970", ""} {
		if c := pede(h); c != 403 {
			t.Errorf("%q: %d", h, c)
		}
	}
	locais := []string{"127.0.0.1:9970", "localhost:9970", "LOCALHOST:9970", "[::1]:9970", "127.0.0.1"}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			locais = append(locais, net.JoinHostPort(n.IP.String(), "9970"))
		}
	}
	for _, h := range locais {
		if c := pede(h); c != 200 {
			t.Errorf("%q: %d", h, c)
		}
	}
}
