package account

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// couchFalso guarda documentos na memória e pode sair do ar.
type couchFalso struct {
	sync.Mutex
	docs map[string]map[string]any
	fora bool
	n    int
}

func novoCouch(t *testing.T) (*couchFalso, int) {
	t.Helper()
	c := &couchFalso{docs: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.Lock()
		defer c.Unlock()
		p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		sai := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
		if c.fora {
			sai(500, map[string]any{"error": "fora"})
			return
		}
		if len(p) < 2 {
			sai(201, map[string]any{"ok": true})
			return
		}
		if p[1] == "_all_docs" {
			linhas := []any{}
			for id, d := range c.docs {
				if strings.HasPrefix(id, p[0]+"/user_") {
					linhas = append(linhas, map[string]any{"id": d["_id"], "value": map[string]any{"rev": d["_rev"]}, "doc": d})
				}
			}
			sai(200, map[string]any{"rows": linhas})
			return
		}
		chave := p[0] + "/" + p[1]
		atual := c.docs[chave]
		if r.Method == http.MethodGet {
			if atual == nil {
				sai(404, map[string]any{"error": "not_found"})
			} else {
				sai(200, atual)
			}
			return
		}
		var d map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &d)
		if atual != nil && d["_rev"] != atual["_rev"] {
			sai(409, map[string]any{"error": "conflict"})
			return
		}
		c.n++
		d["_id"], d["_rev"] = p[1], strconv.Itoa(c.n)+"-x"
		c.docs[chave] = d
		sai(201, map[string]any{"ok": true, "rev": d["_rev"]})
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	porta, _ := strconv.Atoi(u.Port())
	return c, porta
}

func (c *couchFalso) muda(f func()) { c.Lock(); defer c.Unlock(); f() }

func (c *couchFalso) cadastro(t *testing.T, id string) map[string]any {
	t.Helper()
	c.Lock()
	defer c.Unlock()
	return c.docs[usersDB+"/user_"+id]
}

// noBanco cria a conta com o CouchDB de pé e devolve o arquivo da cópia.
func noBanco(t *testing.T) (*couchFalso, int, *PublicUser, string) {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	c, porta := novoCouch(t)
	u, _, err := comCouch(t, porta).Register("akira", "secret12", false)
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := usersDir()
	return c, porta, u, filepath.Join(dir, "user_"+u.ID+".json")
}

// Contas antigas só têm o cadastro no banco: entrar, ou voltar com a sessão, faz a cópia.
func TestEntrarFazACopiaQueFalta(t *testing.T) {
	for _, como := range []string{"entrar", "sessão"} {
		c, porta, _, copia := noBanco(t)
		for _, estraga := range []func() error{
			func() error { return os.Remove(copia) },
			func() error { return os.WriteFile(copia, []byte("{"), 0o600) },
		} {
			if err := estraga(); err != nil {
				t.Fatal(err)
			}
			s := comCouch(t, porta)
			if como == "entrar" {
				if _, _, err := s.Login("akira", "secret12"); err != nil {
					t.Fatal(err)
				}
			} else if s.Current() == nil {
				t.Fatal("a sessão não voltou")
			}
			c.muda(func() { c.fora = true })
			if me := comCouch(t, porta).Me(); me["logged_in"] != true {
				t.Errorf("%s: sem o banco a conta sumiu: %v", como, me)
			}
			c.muda(func() { c.fora = false })
		}
	}
}

// As duas cópias discordam: vale a mais nova, e a outra é acertada.
func TestCopiasDiferentesValeAMaisNova(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("secret34"), bcrypt.MinCost)
	futuro := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, onde := range []string{"arquivo", "banco"} {
		c, porta, u, copia := noBanco(t)
		if onde == "arquivo" {
			var d map[string]any
			_ = json.Unmarshal(le(t, copia), &d)
			d["password_hash"], d["updated_at"] = string(hash), futuro
			b, _ := json.Marshal(d)
			if err := os.WriteFile(copia, b, 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			c.muda(func() {
				d := c.docs[usersDB+"/user_"+u.ID]
				d["password_hash"], d["updated_at"] = string(hash), futuro
			})
		}
		s := comCouch(t, porta)
		if _, _, err := s.Login("akira", "secret12"); err == nil {
			t.Errorf("%s mais novo: a senha antiga ainda entra", onde)
		}
		if _, _, err := s.Login("akira", "secret34"); err != nil {
			t.Errorf("%s mais novo: %v", onde, err)
		}
		if c.cadastro(t, u.ID)["password_hash"] != string(hash) || !strings.Contains(string(le(t, copia)), string(hash)) {
			t.Errorf("%s mais novo: a outra cópia não foi acertada", onde)
		}
	}
}

// Restaurou o backup com o banco parado; o banco volta, vazio. A pessoa continua dentro.
func TestRestaurarSemBancoValeQuandoEleVolta(t *testing.T) {
	c, porta, u, copia := noBanco(t)
	s := comCouch(t, porta)
	b, err := s.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	_ = os.Remove(copia)
	c.muda(func() { c.fora, c.docs = true, map[string]map[string]any{} })
	if _, _, err := comCouch(t, porta).ImportBackup(raw, "secret56"); err != nil {
		t.Fatal(err)
	}
	c.muda(func() { c.fora = false })
	s = comCouch(t, porta)
	if me := s.Me(); me["logged_in"] != true {
		t.Errorf("saiu da conta: %v", me)
	}
	s.Logout()
	if _, _, err := s.Login("akira", "secret56"); err != nil {
		t.Error(err)
	}
	if c.cadastro(t, u.ID) == nil {
		t.Error("o banco ficou sem o cadastro")
	}
}

// Sem conseguir olhar, não se afirma que falta a chave.
func TestNaDuvidaHaChave(t *testing.T) {
	arq := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(arq, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUSCALOGO_HOME", arq) // não é uma pasta
	if !temArquivoDeChave() {
		t.Error("disse que não há chave")
	}
}
