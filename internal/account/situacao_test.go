package account

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/logx"
)

func comCouch(t *testing.T, porta int) *Service {
	t.Helper()
	cfg := config.Default()
	cfg.CouchDB.Enabled, cfg.CouchDB.Listen, cfg.CouchDB.Port = true, "127.0.0.1", porta
	return New(couchdb.New(cfg, logx.NewBuffer(16)), nil)
}

// Na partida o CouchDB demora a responder. Sem ele não dá para dizer que não há conta.
func TestBancoForaDoArNaoViraFaltaDeConta(t *testing.T) {
	for _, comChave := range []bool{true, false} {
		_, chave, _ := comConta(t)
		dir, _ := usersDir()
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if !comChave {
			_ = os.Remove(chave)
		}
		s := comCouch(t, 1) // nada escuta aqui
		me := s.Me()
		if _, disse := me["has_account"]; disse || me["setup_required"] != false || me["conta_indisponivel"] != true || me["error"] == nil || me["logged_in"] != false {
			t.Errorf("chave=%v: %v", comChave, me)
		}
		if _, _, err := s.Register("outra", "secret12", false); err == nil {
			t.Errorf("chave=%v: criou outra conta sem saber se já havia uma", comChave)
		}
	}
}

// Com a cópia em arquivo a conta é conhecida, mesmo sem o banco.
func TestBancoForaDoArComCopiaEmArquivo(t *testing.T) {
	_, _, _ = comConta(t)
	if me := comCouch(t, 1).Me(); me["has_account"] != true || me["logged_in"] != true || me["setup_required"] != false || me["conta_indisponivel"] != nil {
		t.Errorf("%v", me)
	}
}

// O banco pode aceitar a ligação e ainda recusar a consulta; depois responde que está vazio.
func TestBancoQueAindaNaoConsulta(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	pronto := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !pronto {
			http.Error(w, `{"error":"internal_server_error"}`, 500)
		} else if strings.Contains(r.URL.Path, "_all_docs") {
			_, _ = w.Write([]byte(`{"rows":[]}`))
		} else {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	porta, _ := strconv.Atoi(u.Port())
	s := comCouch(t, porta)
	if me := s.Me(); me["conta_indisponivel"] != true || me["setup_required"] != false {
		t.Errorf("banco com erro: %v", me)
	}
	pronto = true
	if me := s.Me(); me["has_account"] != false || me["setup_required"] != true || me["conta_indisponivel"] != nil {
		t.Errorf("computador novo: %v", me)
	}
}

// Há a chave de uma conta: não é o primeiro uso.
func TestChaveSemCadastroNaoPedeContaNova(t *testing.T) {
	s, _, _ := comConta(t)
	s.Logout()
	dir, _ := usersDir()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if me := s.Me(); me["setup_required"] != false || me["has_account"] != false || me["chave"] != "sem_cadastro" {
		t.Errorf("%v", me)
	}
}
