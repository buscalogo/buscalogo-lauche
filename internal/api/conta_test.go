package api

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"buscalogo-agent/internal/account"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/logx"
)

const painel = "http://127.0.0.1:9970"

type pedido struct{ metodo, caminho, corpo, de, origem string }

// comConta monta a API com uma conta em arquivo, numa pasta temporária.
func comConta(t *testing.T, listen string) (chave string, chama func(pedido) (*httptest.ResponseRecorder, map[string]any)) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BUSCALOGO_HOME", home)
	cfg := config.Default()
	cfg.API.Listen = listen
	s := New(cfg, nil, nil, nil, nil, nil, account.New(nil, nil), nil, nil, nil, nil, nil, nil)
	return filepath.Join(home, "data", "identity", "account.key"), func(p pedido) (*httptest.ResponseRecorder, map[string]any) {
		r := httptest.NewRequest(p.metodo, p.caminho, strings.NewReader(p.corpo))
		r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1"
		if p.de != "" {
			r.RemoteAddr = p.de
		}
		if p.origem != "" {
			r.Header.Set("Origin", p.origem)
		}
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		var d map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return w, d
	}
}

func TestRotaDeCadastroNaoTrocaAConta(t *testing.T) {
	chave, chama := comConta(t, "0.0.0.0:9970")
	cria := func(nome, extra, de string) (int, map[string]any) {
		w, d := chama(pedido{"POST", "/api/account/register", `{"username":"` + nome + `","password":"secret12"` + extra + `}`, de, painel})
		return w.Code, d
	}
	if c, d := cria("akira", "", ""); c != 200 {
		t.Fatal(c, d)
	}
	antes, err := os.ReadFile(chave)
	if err != nil {
		t.Fatal(err)
	}
	if c, d := cria("outra", "", ""); c != 409 || d["conta_existente"] != true || !strings.Contains(d["error"].(string), "já tem uma conta") {
		t.Errorf("sem confirmação: %d %v", c, d)
	}
	if c, d := cria("outra", `,"substituir_conta":true`, "192.168.0.9:1"); c != 403 {
		t.Errorf("substituição pedida pela rede: %d %v", c, d)
	}
	if agora, _ := os.ReadFile(chave); string(agora) != string(antes) {
		t.Fatal("a chave mudou sem confirmação")
	}
	if c, d := cria("outra", `,"substituir_conta":true`, ""); c != 200 {
		t.Errorf("com confirmação: %d %v", c, d)
	}
	if l, _ := filepath.Glob(filepath.Join(filepath.Dir(chave), "account-*.key")); len(l) != 1 {
		t.Errorf("chave anterior: %v", l)
	}
}

func TestRotaDeEntradaAvisaQueFaltaAChave(t *testing.T) {
	chave, chama := comConta(t, "127.0.0.1:9970")
	const corpo = `{"username":"akira","password":"secret12"}`
	if w, d := chama(pedido{"POST", "/api/account/register", corpo, "", painel}); w.Code != 200 {
		t.Fatal(d)
	}
	if err := os.Remove(chave); err != nil {
		t.Fatal(err)
	}
	w, d := chama(pedido{"POST", "/api/account/login", corpo, "", painel})
	if w.Code != 409 || d["chave_ausente"] != true || !strings.Contains(d["error"].(string), "backup") {
		t.Errorf("%d %v", w.Code, d)
	}
	if _, err := os.Stat(chave); err == nil {
		t.Error("a entrada criou uma chave")
	}
}

func TestRotaDeEntradaAvisaChaveDanificada(t *testing.T) {
	chave, chama := comConta(t, "127.0.0.1:9970")
	const corpo = `{"username":"akira","password":"secret12"}`
	if w, d := chama(pedido{"POST", "/api/account/register", corpo, "", painel}); w.Code != 200 {
		t.Fatal(d)
	}
	if err := os.WriteFile(chave, []byte("xx"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, d := chama(pedido{"POST", "/api/account/login", corpo, "", painel})
	if w.Code != 409 || d["chave_ausente"] != true || d["chave_danificada"] != true {
		t.Errorf("%d %v", w.Code, d)
	}
}

func TestRotaDaContaDescreveAChave(t *testing.T) {
	chave, chama := comConta(t, "0.0.0.0:9970")
	me := func(de string) any {
		_, d := chama(pedido{"GET", "/api/account/me", "", de, ""})
		return d["chave"]
	}
	if v := me(""); v != nil {
		t.Errorf("computador novo: %v", v)
	}
	if w, d := chama(pedido{"POST", "/api/account/register", `{"username":"akira","password":"secret12"}`, "", painel}); w.Code != 200 {
		t.Fatal(d)
	}
	antes, _ := os.ReadFile(chave)
	// A troca de quem perdeu a chave não passa com a chave boa.
	const perdida = `{"username":"akira","password":"secret34","substituir_conta":true,"chave_perdida":true}`
	w, d := chama(pedido{"POST", "/api/account/register", perdida, "", painel})
	if w.Code != 409 || d["chave"] != "ok" || !strings.Contains(d["error"].(string), "funcionando") {
		t.Errorf("%d %v", w.Code, d)
	}
	if agora, _ := os.ReadFile(chave); string(agora) != string(antes) {
		t.Fatal("a chave mudou")
	}
}

func TestRotaDaContaAvisaChaveSemCadastro(t *testing.T) {
	chave, chama := comConta(t, "0.0.0.0:9970")
	if err := os.MkdirAll(filepath.Dir(chave), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chave, []byte("xx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, d := chama(pedido{"GET", "/api/account/me", "", "", ""}); d["chave"] != "sem_cadastro" || d["has_account"] != false {
		t.Errorf("chave sem cadastro: %v", d)
	}
	if _, d := chama(pedido{"GET", "/api/account/me", "", "192.168.0.9:1", ""}); d["chave"] != nil {
		t.Errorf("contou para a rede: %v", d)
	}
	if w, d := chama(pedido{"POST", "/api/account/register", `{"username":"akira","password":"secret12"}`, "", painel}); w.Code != 409 || d["conta_existente"] != true {
		t.Errorf("criar conta: %d %v", w.Code, d)
	}
}

// Só a resposta que garante que não há conta nem chave pode levar à tela de criar conta.
func TestRotaDaContaSoPedeContaNovaComCerteza(t *testing.T) {
	const rede = "192.168.0.9:1"
	me := func(s *Server, de string) map[string]any {
		r := httptest.NewRequest("GET", "/api/account/me", nil)
		r.Host, r.RemoteAddr = "127.0.0.1:9970", de
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		var d map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return d
	}
	monta := func(a *account.Service) *Server {
		cfg := config.Default()
		cfg.API.Listen = "0.0.0.0:9970"
		return New(cfg, nil, nil, nil, nil, nil, a, nil, nil, nil, nil, nil, nil)
	}
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	cfg := config.Default()
	cfg.CouchDB.Enabled, cfg.CouchDB.Port = true, 1 // nada escuta aqui
	semBanco := account.New(couchdb.New(cfg, logx.NewBuffer(16)), nil)
	for nome, s := range map[string]*Server{"sem o serviço": monta(nil), "sem o banco": monta(semBanco)} {
		for _, de := range []string{"127.0.0.1:1", rede} {
			d := me(s, de)
			if _, disse := d["has_account"]; disse || d["setup_required"] != false || d["conta_indisponivel"] != true || d["error"] == nil || d["locked"] != true {
				t.Errorf("%s, %s: %v", nome, de, d)
			}
		}
	}
	novo := monta(account.New(nil, nil))
	for _, de := range []string{"127.0.0.1:1", rede} {
		if d := me(novo, de); d["has_account"] != false || d["setup_required"] != true || d["conta_indisponivel"] != nil {
			t.Errorf("computador novo, %s: %v", de, d)
		}
	}
	chave, chama := comConta(t, "0.0.0.0:9970")
	if err := os.MkdirAll(filepath.Dir(chave), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chave, []byte("xx"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, de := range []string{"", rede} {
		if _, d := chama(pedido{"GET", "/api/account/me", "", de, ""}); d["has_account"] != false || d["setup_required"] != false {
			t.Errorf("chave sem cadastro, %q: %v", de, d)
		}
	}
}

// Os pedidos da janela do aplicativo (Neutralino, WebKitGTK 2.50), como foram vistos na rede: a
// página fica em outra porta de 127.0.0.1 e o painel num quadro dela. Tem de abrir direto.
func TestJanelaDoAplicativoEOPainelLocal(t *testing.T) {
	_, chama := comConta(t, "127.0.0.1:9970")
	if w, d := chama(pedido{"POST", "/api/account/register", `{"username":"akira","password":"secret12"}`, "", painel}); w.Code != 200 {
		t.Fatal(d)
	}
	s := New(config.Default(), nil, nil, nil, nil, nil, account.New(nil, nil), nil, nil, nil, nil, nil, nil)
	entra := func(site, origem, encaminhado string) bool {
		r := httptest.NewRequest("GET", "/api/account/me", nil)
		r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1"
		r.Header.Set("Sec-Fetch-Site", site)
		if origem != "" {
			r.Header.Set("Origin", origem)
		}
		if encaminhado != "" {
			r.Header.Set("X-Forwarded-For", encaminhado)
		}
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		var d map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return d["logged_in"] == true
	}
	if !entra("same-origin", "", "") || !entra("same-site", "http://127.0.0.1:34065", "") {
		t.Error("a janela do aplicativo teve de entrar de novo")
	}
	if entra("cross-site", "", "") || entra("cross-site", "https://x.exemplo", "") || entra("same-origin", "", "192.168.0.9") {
		t.Error("um pedido de fora passou por painel local")
	}
}

// Quem está na tela de espera não tem como entrar: o reparo é aceito sem sessão, mas só no painel
// deste computador.
func TestReparoDoBancoSoNoPainelLocal(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	reparos := 0
	antes := reparaCouch
	reparaCouch = func(*couchdb.Service) error { reparos++; return nil }
	t.Cleanup(func() { reparaCouch = antes })
	const rede = "192.168.0.9:1"
	for _, listen := range []string{"127.0.0.1:9970", "0.0.0.0:9970"} {
		cfg := config.Default()
		cfg.API.Listen, cfg.API.Token, cfg.CouchDB.Port = listen, "segredo", 1
		s := New(cfg, nil, nil, nil, couchdb.New(cfg, logx.NewBuffer(8)), nil, account.New(nil, nil), nil, nil, nil, nil, nil, nil)
		for _, c := range []struct {
			nome, de string
			cab      map[string]string
			passa    bool
		}{
			{"janela", "", map[string]string{"Origin": painel, "Sec-Fetch-Site": "same-origin"}, true},
			{"rede", rede, nil, false},
			{"rede, com o token", rede, map[string]string{"Authorization": "Bearer segredo"}, true},
			{"site", "", map[string]string{"Origin": "https://x.exemplo", "Sec-Fetch-Site": "cross-site"}, false},
			{"site .bl", "", map[string]string{"Origin": "https://loja.bl"}, false},
			{"formulário de um site", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, false},
			{"proxy", "", map[string]string{"X-Forwarded-For": "1.2.3.4"}, false},
		} {
			r := httptest.NewRequest("POST", "/api/couchdb/repair", nil)
			r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1"
			if c.de != "" {
				r.RemoteAddr = c.de
			}
			for k, v := range c.cab {
				r.Header.Set(k, v)
			}
			w, n := httptest.NewRecorder(), reparos
			s.srv.Handler.ServeHTTP(w, r)
			if (w.Code == 200) != c.passa || (reparos > n) != c.passa {
				t.Errorf("%s, %s: %d %s", listen, c.nome, w.Code, w.Body)
			}
		}
	}
}

// O painel, com uma página simulada: quem perdeu a chave acha a saída, e quem tem a chave boa não
// a vê. Precisa do Node; sem ele é pulado.
func TestPainelOfereceASaidaCerta(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sem o Node")
	}
	if out, err := exec.Command(node, "testdata/conta_painel.js", "../../frontend/app.js").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// "Abrir o registro.bl" funciona no navegador e nas janelas Neutralino, inclusive na que ficou aberta
// de uma versão anterior e não conhece o pedido. Precisa do Node; sem ele é pulado.
func TestPainelAbreORegistro(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sem o Node")
	}
	out, err := exec.Command(node, "testdata/registro_painel.js", "../../frontend/app.js",
		"../../desktop/buscalogo-desktop/resources/js/main.js").CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
