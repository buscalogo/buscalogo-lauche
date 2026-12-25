package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"buscalogo-agent/internal/account"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/coredns"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/dns"
	"buscalogo-agent/internal/dono"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/p2p"
	"buscalogo-agent/internal/scraper"
	"buscalogo-agent/internal/sites"
	"buscalogo-agent/internal/store"
	"buscalogo-agent/internal/yggdrasil"
)

// agenteParado monta a API com os serviços de verdade, todos parados, numa pasta temporária.
func agenteParado(t *testing.T) *Server {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	cfg := config.Default()
	cfg.API.Token = "segredo-token"
	cfg.CouchDB.AdminPassword = "segredo-couch"
	cfg.CouchDB.Port = 1 // nada escuta aqui
	cfg.Yggdrasil.Peers = []string{"tls://a.exemplo:1?password=segredo-peer"}
	cfg.P2P.SignalingURLs = []string{"wss://ana:segredo-sinal@s.exemplo"}
	cfg.Sites = []config.Site{{Host: "x.bl", Type: "proxy", Upstream: "http://ana:segredo-site@127.0.0.1:3000", Enabled: true}}
	buf := logx.NewBuffer(64)
	cdb := couchdb.New(cfg, buf)
	cdns := coredns.New(cfg, buf)
	scr := scraper.New(cfg, cdb, buf)
	return New(cfg, buf, cdns, yggdrasil.New(cfg, buf), cdb, scr, account.New(nil, buf), p2p.New(cfg, nil, buf), dns.NewManager(cfg, buf, cdns), sites.New(cfg, buf), nil, nil, nil)
}

func pede(s *Server, metodo, caminho, origem string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(metodo, caminho, strings.NewReader("{}"))
	r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1"
	if origem != "" {
		r.Header.Set("Origin", origem)
	}
	w := httptest.NewRecorder()
	// Sem os serviços, passar pela proteção pode terminar em pânico; quem chama só olha o 403.
	defer func() { _ = recover() }()
	s.srv.Handler.ServeHTTP(w, r)
	return w
}

func TestLeituraNaoEntregaSenhas(t *testing.T) {
	s := agenteParado(t)
	carregaSite(t, s)
	for _, p := range []string{"/api/status", "/api/config", "/api/couchdb/info", "/api/p2p/status", "/api/sites", "/api/scraper/config", "/api/scraper/info", "/api/dns/status", "/api/yggdrasil/info"} {
		w := pede(s, "GET", p, "")
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("%s: %d", p, w.Code)
		}
		if i := strings.Index(w.Body.String(), "segredo-"); i >= 0 {
			t.Errorf("%s entrega %q", p, w.Body.String()[i:i+13])
		}
	}
}

// carregaSite põe no ar, sem abrir porta, o site da config: é a lista que as rotas mostram.
func carregaSite(t *testing.T, s *Server) {
	t.Helper()
	if err := s.sites.LoadSites(); err != nil {
		t.Fatal(err)
	}
	if l := s.sites.ListSites(); len(l) != 1 || !strings.Contains(l[0].Upstream, "segredo-site") {
		t.Fatalf("o teste precisa de um site com senha: %d", len(l))
	}
}

// O site de registro mostra o destino de cada site, sem a senha.
func TestEstadoDoSiteNaoEntregaSenhas(t *testing.T) {
	s := agenteParado(t)
	carregaSite(t, s)
	st, err := store.Open("badger", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.ledger = ledger.NewEngine(st, nil)
	keys := dono.New(t.TempDir())
	s.SetOwnerKeys(keys)
	priv, _ := keys.Key()
	if _, err := s.ledger.SignAndApply(priv, ledger.TypeRegister, "x.bl", ledger.Records{AAAA: []string{"200::1"}}, nil); err != nil {
		t.Fatal(err)
	}
	const reg = "https://registro.bl"
	_ = setSiteGrant(reg, true)
	_ = setSiteGrant(reg+publishGrant, true)
	w := pede(s, "GET", "/api/site/estado", reg)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "127.0.0.1:3000") || strings.Contains(w.Body.String(), "segredo-") {
		t.Errorf("%d, com senha: %v", w.Code, strings.Contains(w.Body.String(), "segredo-"))
	}
}

// Uma página .bl qualquer só enxerga o que já é público na rede.
func TestPaginaDaRedeSoLeOQueEPublico(t *testing.T) {
	s := agenteParado(t)
	const mau, reg = "https://mau.bl", "https://registro.bl"
	acao := func(w *httptest.ResponseRecorder) string { return w.Header().Get("Access-Control-Allow-Origin") }
	for _, o := range []string{mau, "http://mau.lo", reg, "https://exemplo.com", "null"} {
		for _, p := range []string{"/api/status", "/api/account/me", "/api/sites", "/api/p2p/status", "/api/couchdb/info", "/api/dns/status", "/api/scraper/results",
			"/api/scraper/lookup", "/api/scraper/tasks", "/api/registry/peers", "/api/registry/status", "/api/registry/bootstrap", "/api/yggdrasil/info", "/api/network/ports", "/api/dominios"} {
			if w := pede(s, "GET", p, o); w.Code != 403 || acao(w) != "" {
				t.Errorf("%s leu %s: %d %q", o, p, w.Code, acao(w))
			}
			if w := pede(s, "OPTIONS", p, o); acao(w) != "" {
				t.Errorf("%s pode consultar %s", o, p)
			}
		}
		for _, p := range []string{"/api/scraper/tasks", "/api/sites", "/api/shutdown", "/api/couchdb/regenerate-password", "/api/account/register", "/api/account/logout"} {
			if w := pede(s, "POST", p, o); w.Code != 403 || acao(w) != "" {
				t.Errorf("%s usou %s: %d", o, p, w.Code)
			}
		}
	}
	for _, p := range []string{"/api/version", "/api/dns-query?name=x.bl", "/dns-query?name=x.bl"} {
		if w := pede(s, "GET", p, mau); w.Code != 200 || acao(w) != mau || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%s: %d %v", p, w.Code, w.Header())
		}
	}
	// O site de registro continua chegando às rotas dele, que conferem origem e autorização.
	if w := pede(s, "OPTIONS", "/api/site/registrar", reg); acao(w) != reg || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Content-Type") {
		t.Errorf("registro.bl: %v", w.Header())
	}
	// Painel, app desktop, extensão e programas sem navegador seguem como antes.
	for _, o := range []string{"", "http://127.0.0.1:9970", "http://localhost:41234", "chrome-extension://abc"} {
		if w := pede(s, "GET", "/api/status", o); w.Code != 200 || acao(w) != o {
			t.Errorf("%q: %d %q", o, w.Code, acao(w))
		}
	}
}

func TestPainelNaoAbreDentroDeOutroSite(t *testing.T) {
	if c := pede(agenteParado(t), "GET", "/", "").Header().Get("Content-Security-Policy"); !strings.Contains(c, "frame-ancestors") {
		t.Errorf("política: %q", c)
	}
}

// Num servidor aberto à rede, consultar a conta não pode dar a sessão de quem está conectado.
func TestConsultaDeContaNaoEntregaASessao(t *testing.T) {
	_, chama := comConta(t, "0.0.0.0:9970")
	const corpo = `{"username":"akira","password":"secret12"}`
	if w, d := chama(pedido{"POST", "/api/account/register", corpo, "", painel}); w.Code != 200 {
		t.Fatal(d)
	}
	w, d := chama(pedido{"GET", "/api/account/me", "", "192.168.0.9:1", ""})
	if w.Header().Get("Set-Cookie") != "" || d["logged_in"] != false || d["login_required"] != true || d["locked"] != true || d["user"] != nil || d["signing"] != nil {
		t.Errorf("pela rede: cookie=%v %v", w.Header().Get("Set-Cookie") != "", d)
	}
	if w, d := chama(pedido{"GET", "/api/account/me", "", "", ""}); w.Header().Get("Set-Cookie") == "" || d["logged_in"] != true {
		t.Errorf("painel local: %v", d)
	}
	// Entrando com a senha, quem está na rede usa a própria sessão.
	w, _ = chama(pedido{"POST", "/api/account/login", corpo, "192.168.0.9:1", ""})
	if w.Code != 200 || w.Header().Get("Set-Cookie") == "" {
		t.Errorf("entrada pela rede: %d", w.Code)
	}
}

// Salvar de novo um site com o destino que a lista mostrou não troca a senha pela máscara.
func TestSalvarSiteComDestinoMascarado(t *testing.T) {
	s := agenteParado(t)
	carregaSite(t, s)
	salva := func(host, upstream string) int {
		r := httptest.NewRequest("POST", "/api/sites", strings.NewReader(`{"host":"`+host+`","type":"proxy","upstream":"`+upstream+`","enabled":true}`))
		r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1"
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		return w.Code
	}
	const guardado = "http://ana:segredo-site@127.0.0.1:3000"
	if c := salva("x.bl", "http://ana:***@127.0.0.1:3000"); c != 200 || s.cfg.Snapshot().Sites[0].Upstream != guardado {
		t.Errorf("%d: a senha foi trocada pela máscara", c)
	}
	for _, caso := range [][2]string{{"x.bl", "http://ana:***@127.0.0.1:4000"}, {"y.bl", "http://ana:***@127.0.0.1:3000"}} {
		if c := salva(caso[0], caso[1]); c != 400 {
			t.Errorf("%v: %d", caso, c)
		}
	}
	if l := s.cfg.Snapshot().Sites; len(l) != 1 || l[0].Upstream != guardado {
		t.Error("a recusa mudou os sites")
	}
	if c := salva("x.bl", "http://ana:nova@127.0.0.1:4000"); c != 200 || s.cfg.Snapshot().Sites[0].Upstream != "http://ana:nova@127.0.0.1:4000" {
		t.Errorf("trocar a senha de verdade: %d", c)
	}
}
