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
