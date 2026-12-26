package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/guarda"
	"buscalogo-agent/internal/logx"
)

// comConta prepara uma pasta temporária com uma conta criada e devolve a chave gravada.
func comConta(t *testing.T) (*Service, string, []byte) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BUSCALOGO_HOME", home)
	s := New(nil, nil)
	if _, _, err := s.Register("akira", "secret12", false); err != nil {
		t.Fatal(err)
	}
	chave := filepath.Join(home, "data", "identity", "account.key")
	return s, chave, le(t, chave)
}

func le(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// separadas lista as chaves anteriores guardadas ao lado da atual.
func separadas(t *testing.T, chave string) []string {
	t.Helper()
	l, err := filepath.Glob(filepath.Join(filepath.Dir(chave), "account-*.key"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func semSobras(t *testing.T, chave string) {
	t.Helper()
	if l, _ := filepath.Glob(filepath.Join(filepath.Dir(chave), "*.tmp*")); len(l) > 0 {
		t.Errorf("sobraram arquivos temporários: %v", l)
	}
}

func TestCriarContaNaoApagaAChaveQueExiste(t *testing.T) {
	s, chave, antes := comConta(t)
	if _, _, err := s.Register("outra", "secret12", false); !errors.Is(err, ErrContaExiste) {
		t.Fatalf("esperava recusa, veio %v", err)
	}
	if !bytes.Equal(antes, le(t, chave)) {
		t.Fatal("a recusa mexeu na chave")
	}
	if u := s.Current(); u == nil || u.Username != "akira" {
		t.Errorf("a recusa mexeu na sessão: %+v", u)
	}

	// Mesmo sem nenhum cadastro legível, a chave sozinha já impede.
	if err := os.RemoveAll(filepath.Join(filepath.Dir(chave), "users")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(nil, nil).Register("outra", "secret12", false); !errors.Is(err, ErrContaExiste) {
		t.Fatalf("só a chave: %v", err)
	}
	// E uma chave danificada também: pode ser recuperável.
	if err := os.WriteFile(chave, []byte("danificada"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(nil, nil).Register("outra", "secret12", false); !errors.Is(err, ErrContaExiste) {
		t.Fatalf("chave danificada: %v", err)
	}
	if string(le(t, chave)) != "danificada" {
		t.Error("mexeu na chave danificada")
	}
}

// Sem a chave, mas com o cadastro: é caso de restaurar o backup, não de criar outra conta.
func TestCriarContaComChaveSumida(t *testing.T) {
	s, chave, _ := comConta(t)
	if err := os.Remove(chave); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Register("outra", "secret12", false); !errors.Is(err, ErrContaExiste) {
		t.Fatalf("veio %v", err)
	}
}

func TestSubstituirContaGuardaAChaveAnterior(t *testing.T) {
	s, chave, antes := comConta(t)
	if _, _, err := s.Register("outra", "secret12", true); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(antes, le(t, chave)) {
		t.Fatal("a chave não foi trocada")
	}
	l := separadas(t, chave)
	if len(l) != 1 || !bytes.Equal(antes, le(t, l[0])) {
		t.Fatalf("chave anterior não guardada: %v", l)
	}
	if st, _ := os.Stat(l[0]); st.Mode().Perm() != 0o600 {
		t.Errorf("permissão %v", st.Mode())
	}
	// Outra troca no mesmo segundo não pode escrever por cima da primeira cópia.
	if _, _, err := s.Register("terceira", "secret12", true); err != nil {
		t.Fatal(err)
	}
	if l := separadas(t, chave); len(l) != 2 {
		t.Errorf("cópias: %v", l)
	}
	semSobras(t, chave)
}

// backupDe exporta a conta de outra pasta, como se viesse de outro computador.
func backupDe(t *testing.T, nome string) (raw []byte, chave []byte) {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	s := New(nil, nil)
	if _, _, err := s.Register(nome, "secret12", false); err != nil {
		t.Fatal(err)
	}
	b, err := s.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(b)
	return raw, []byte(b.PrivateKey)
}

// muda devolve o backup com um campo trocado; "user.x" mexe dentro de user, nil apaga.
func muda(t *testing.T, raw []byte, campo string, v any) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	alvo := m
	if sub, ok := strings.CutPrefix(campo, "user."); ok {
		alvo, campo = m["user"].(map[string]any), sub
	}
	if alvo[campo] = v; v == nil {
		delete(alvo, campo)
	}
	out, _ := json.Marshal(m)
	return out
}

func TestRestaurarSoTrocaDepoisDeConferirTudo(t *testing.T) {
	bom, _ := backupDe(t, "maria")
	_, outra := backupDe(t, "joana")
	misturada := append(append([]byte{}, outra[:64]...), bytes.Repeat([]byte("0"), 64)...)
	s, chave, antes := comConta(t)
	for nome, c := range map[string]struct {
		raw   []byte
		senha string
	}{
		"senha longa demais":       {bom, strings.Repeat("a", 73)},
		"senha longa com acentos":  {bom, strings.Repeat("ã", 37)},
		"senha curta":              {bom, "abc"},
		"sem chave":                {muda(t, bom, "privateKey", nil), "secret12"},
		"sem chave, formato 1.0":   {muda(t, muda(t, bom, "privateKey", nil), "user.publicKey", nil), "secret12"},
		"chave cortada":            {muda(t, bom, "privateKey", "abcd"), "secret12"},
		"chave que não se confere": {muda(t, bom, "privateKey", string(misturada)), "secret12"},
		"chave de outra conta":     {muda(t, bom, "privateKey", string(outra)), "secret12"},
		"usuário fora da pasta":    {muda(t, bom, "user.id", "../../fora"), "secret12"},
		"arquivo que não é backup": {[]byte(`[]`), "secret12"},
	} {
		if _, _, err := s.ImportBackup(c.raw, c.senha); err == nil {
			t.Errorf("%s: aceitou", nome)
		}
		if !bytes.Equal(antes, le(t, chave)) {
			t.Fatalf("%s: a chave atual foi perdida", nome)
		}
		if u := s.Current(); u == nil || u.Username != "akira" {
			t.Errorf("%s: mexeu na sessão", nome)
		}
		if l := separadas(t, chave); len(l) != 0 {
			t.Errorf("%s: deixou cópia sem ter trocado: %v", nome, l)
		}
		semSobras(t, chave)
	}
	if _, _, err := New(nil, nil).Login("akira", "secret12"); err != nil {
		t.Errorf("a conta de antes não entra mais: %v", err)
	}
}

func TestRestaurarGuardaAChaveAnterior(t *testing.T) {
	bom, nova := backupDe(t, "maria")
	s, chave, antes := comConta(t)
	if u, _, err := s.ImportBackup(bom, "outrasenha"); err != nil || u.Username != "maria" {
		t.Fatal(u, err)
	}
	if !bytes.Equal(nova, le(t, chave)) {
		t.Fatal("a chave do backup não entrou")
	}
	if l := separadas(t, chave); len(l) != 1 || !bytes.Equal(antes, le(t, l[0])) {
		t.Fatalf("chave anterior: %v", l)
	}
	// Restaurar de novo o mesmo backup não troca a chave: não há o que guardar.
	if _, _, err := s.ImportBackup(bom, "outrasenha2"); err != nil {
		t.Fatal(err)
	}
	if l := separadas(t, chave); len(l) != 1 {
		t.Errorf("cópias à toa: %v", l)
	}
	if _, _, err := New(nil, nil).Login("maria", "outrasenha2"); err != nil {
		t.Error(err)
	}
}

// Se a gravação falhar no meio, o computador fica como estava.
func TestRestaurarComFalhaDeGravacao(t *testing.T) {
	bom, _ := backupDe(t, "maria")
	var b Backup
	if err := json.Unmarshal(bom, &b); err != nil {
		t.Fatal(err)
	}
	s, chave, antes := comConta(t)
	cadastro := filepath.Join(filepath.Dir(chave), "users", "user_"+b.User.ID+".json")
	confere := func(quando string) {
		t.Helper()
		if !bytes.Equal(antes, le(t, chave)) {
			t.Fatalf("%s: a chave atual foi perdida", quando)
		}
		if l := separadas(t, chave); len(l) != 0 {
			t.Errorf("%s: %v", quando, l)
		}
		semSobras(t, chave)
	}

	// O cadastro não grava: no lugar dele há uma pasta.
	if err := os.MkdirAll(filepath.Join(cadastro, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ImportBackup(bom, "secret12"); err == nil {
		t.Fatal("não avisou a falha do cadastro")
	}
	confere("cadastro")
	if err := os.RemoveAll(cadastro); err != nil {
		t.Fatal(err)
	}

	// A chave não troca de lugar: o cadastro novo é desfeito.
	real := trocaChave
	trocaChave = func(*guarda.Novo) error { return errors.New("disco com defeito") }
	defer func() { trocaChave = real }()
	if _, _, err := s.ImportBackup(bom, "secret12"); err == nil {
		t.Fatal("não avisou a falha da chave")
	}
	confere("chave")
	if _, err := os.Stat(cadastro); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("o cadastro novo ficou: %v", err)
	}
}

// O formato 1.0, do servidor de scraping antigo, nunca teve chave: só serve em computador sem conta.
func TestRestaurarFormatoAntigoEmComputadorVazio(t *testing.T) {
	bom, _ := backupDe(t, "maria")
	velho := muda(t, muda(t, bom, "privateKey", nil), "user.publicKey", nil)
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	if _, _, err := New(nil, nil).ImportBackup(velho, "secret12"); err != nil {
		t.Fatal(err)
	}
	// Um backup que diz qual era a chave, mas veio sem ela, não pode virar uma chave nova.
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	if _, _, err := New(nil, nil).ImportBackup(muda(t, bom, "privateKey", nil), "secret12"); err == nil {
		t.Error("criou outra chave no lugar da que faltava")
	}
}

func TestEntrarSemAChaveNaoCriaOutra(t *testing.T) {
	s, chave, antes := comConta(t)
	cadastro := func() []byte {
		l, _ := filepath.Glob(filepath.Join(filepath.Dir(chave), "users", "user_*.json"))
		if len(l) != 1 {
			t.Fatalf("cadastros: %v", l)
		}
		return le(t, l[0])
	}
	cadastroAntes := cadastro()
	backup, err := s.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(chave); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(nil, nil).Login("akira", "secret12"); !errors.Is(err, ErrSemChave) {
		t.Fatalf("esperava o aviso da chave ausente, veio %v", err)
	}
	if _, err := os.Stat(chave); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("entrar criou uma chave")
	}
	if !bytes.Equal(cadastroAntes, cadastro()) {
		t.Fatal("entrar mudou a chave pública do cadastro")
	}
	// Senha errada não revela o estado da chave.
	if _, _, err := New(nil, nil).Login("akira", "errada12"); err == nil || errors.Is(err, ErrSemChave) {
		t.Errorf("senha errada: %v", err)
	}
	// Chave danificada: também não é trocada.
	if err := os.WriteFile(chave, []byte("xx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(nil, nil).Login("akira", "secret12"); err == nil || string(le(t, chave)) != "xx" {
		t.Fatalf("chave danificada: %v", err)
	}
	// O caminho indicado funciona: restaurar o backup e entrar.
	raw, _ := json.Marshal(backup)
	if _, _, err := New(nil, nil).ImportBackup(raw, "secret12"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(antes, le(t, chave)) {
		t.Error("a chave restaurada não é a original")
	}
	if _, _, err := New(nil, nil).Login("akira", "secret12"); err != nil {
		t.Error(err)
	}
}

// Dois cadastros com o mesmo nome: a pessoa criou "ana" no computador novo e depois restaurou o
// backup da "ana" de sempre. Entra o cadastro que é da chave deste computador.
func TestEntrarComNomeRepetido(t *testing.T) {
	for i := range 6 { // os identificadores são sorteados, e com eles a ordem de busca
		bom, _ := backupDe(t, "ana")
		t.Setenv("BUSCALOGO_HOME", t.TempDir())
		s := New(nil, nil)
		if _, _, err := s.Register("ana", "provisoria", false); err != nil {
			t.Fatal(err)
		}
		restaurada, _, err := s.ImportBackup(bom, "definitiva")
		if err != nil {
			t.Fatal(err)
		}
		u, _, err := New(nil, nil).Login("ana", "definitiva")
		if err != nil || u.ID != restaurada.ID {
			t.Fatalf("%d: a senha certa foi recusada: %v", i, err)
		}
		// A senha do outro cadastro não abre a conta que está em uso.
		if _, _, err := New(nil, nil).Login("ana", "provisoria"); err == nil {
			t.Fatalf("%d: entrou com o cadastro que não tem mais a chave", i)
		}
		// Com a mesma senha nos dois, também vale o da chave.
		if _, _, err := s.ImportBackup(bom, "provisoria"); err != nil {
			t.Fatal(err)
		}
		if u, _, err := New(nil, nil).Login("ana", "provisoria"); err != nil || u.ID != restaurada.ID {
			t.Fatalf("%d: mesma senha: %v", i, err)
		}
	}
}

// Quem perdeu a chave e não tem backup precisa de uma saída: outra conta, até com o mesmo nome.
func TestSemChaveESemBackupTemSaida(t *testing.T) {
	for nome, estraga := range map[string]func(string) error{
		"ausente":    os.Remove,
		"danificada": func(p string) error { return os.WriteFile(p, []byte("xx"), 0o600) },
		// Os bytes certos com a metade pública trocada também não servem para assinar.
		"adulterada": func(p string) error {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(p, append(b[:64:64], bytes.Repeat([]byte("0"), 64)...), 0o600)
		},
	} {
		t.Run(nome, func(t *testing.T) {
			s, chave, _ := comConta(t)
			if me := s.Me(); me["chave"] != "ok" {
				t.Errorf("com a chave: %v", me["chave"])
			}
			if err := estraga(chave); err != nil {
				t.Fatal(err)
			}
			novo := New(nil, nil)
			quer, situacao := ErrChaveDanificada, "danificada"
			if nome == "ausente" {
				quer, situacao = ErrSemChave, "ausente"
			}
			if _, _, err := novo.Login("akira", "secret12"); !errors.Is(err, quer) {
				t.Fatalf("veio %v", err)
			}
			if me := novo.Me(); me["chave"] != situacao || me["locked"] != true {
				t.Errorf("situação: %v", me)
			}
			if _, _, err := novo.Register("akira", "secret34", false); !errors.Is(err, ErrContaExiste) {
				t.Fatalf("sem confirmação: %v", err)
			}
			if _, _, err := novo.Register("akira", "secret34", true); err != nil {
				t.Fatalf("mesmo nome: %v", err)
			}
			if _, _, err := New(nil, nil).Login("akira", "secret34"); err != nil {
				t.Errorf("a conta nova não entra: %v", err)
			}
			if n := len(separadas(t, chave)); nome != "ausente" && n != 1 {
				t.Errorf("o arquivo anterior não foi guardado: %d", n)
			}
		})
	}
}

// A chave de um cadastro que não está aqui também prende a pessoa na entrada.
func TestChaveSemCadastroApareceNaSituacao(t *testing.T) {
	_, outra := backupDe(t, "joana")
	_, chave, _ := comConta(t)
	if err := os.WriteFile(chave, outra, 0o600); err != nil {
		t.Fatal(err)
	}
	if me := New(nil, nil).Me(); me["chave"] != "outra" {
		t.Errorf("situação: %v", me["chave"])
	}
}

// Cadastro muito antigo, sem a chave pública: a senha dele só vale enquanto a chave deste
// computador não for de outro cadastro.
func TestCadastroSemChavePublica(t *testing.T) {
	s, _, _ := comConta(t)
	docs, err := s.cadastros()
	if err != nil || len(docs) != 1 {
		t.Fatal(len(docs), err)
	}
	docs[0].PublicKey = ""
	if err := s.putUser(docs[0]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(nil, nil).Register("akira", "secret34", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(nil, nil).Login("akira", "secret12"); err == nil {
		t.Error("a senha antiga assumiu a chave nova")
	}
	if u, _, err := New(nil, nil).Login("akira", "secret34"); err != nil || u.ID == docs[0].UserID {
		t.Errorf("a conta nova: %v", err)
	}
}

func TestCadastroSemChavePublicaSozinhoEntra(t *testing.T) {
	s, _, _ := comConta(t)
	docs, _ := s.cadastros()
	docs[0].PublicKey = ""
	if err := s.putUser(docs[0]); err != nil {
		t.Fatal(err)
	}
	u, _, err := New(nil, nil).Login("akira", "secret12")
	if err != nil || u.PublicKey == "" {
		t.Errorf("%v", err)
	}
}

// A troca de quem perdeu a chave não serve para trocar uma conta que funciona.
func TestTrocaPorChavePerdidaSoSemChave(t *testing.T) {
	s, chave, _ := comConta(t)
	antes := le(t, chave)
	if _, _, err := s.RegisterSemChave("akira", "secret34"); !errors.Is(err, ErrChaveServe) {
		t.Fatalf("com a chave boa: %v", err)
	}
	if !bytes.Equal(antes, le(t, chave)) || len(separadas(t, chave)) != 0 {
		t.Fatal("a chave mudou")
	}
	if err := os.Remove(chave); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RegisterSemChave("akira", "secret34"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(nil, nil).Login("akira", "secret34"); err != nil {
		t.Error(err)
	}
}

// Chave sem nenhum cadastro: criar conta é recusado, e a consulta precisa dizer por quê.
func TestChaveSemNenhumCadastro(t *testing.T) {
	_, chave, _ := comConta(t)
	dir, err := usersDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	s := New(nil, nil)
	for _, conteudo := range [][]byte{le(t, chave), []byte("xx")} {
		if err := os.WriteFile(chave, conteudo, 0o600); err != nil {
			t.Fatal(err)
		}
		if me := s.Me(); me["chave"] != "sem_cadastro" || me["has_account"] != false || me["setup_required"] != false {
			t.Errorf("%v", me)
		}
		if _, _, err := s.Register("akira", "secret12", false); !errors.Is(err, ErrContaExiste) {
			t.Errorf("criar por cima: %v", err)
		}
	}
	if err := os.Remove(chave); err != nil {
		t.Fatal(err)
	}
	if me := s.Me(); me["chave"] != nil {
		t.Errorf("sem conta nenhuma: %v", me["chave"])
	}
}

// Com o CouchDB fora do ar não dá para dizer que falta o cadastro: ele pode estar lá.
func TestCouchForaDoArNaoViraFaltaDeCadastro(t *testing.T) {
	_, _, _ = comConta(t)
	dir, _ := usersDir()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.CouchDB.Enabled, cfg.CouchDB.Port = true, 1 // nada escuta aqui
	s := New(couchdb.New(cfg, logx.NewBuffer(16)), nil)
	if !s.useCouch() {
		t.Fatal("o teste precisa do CouchDB ligado")
	}
	if me := s.Me(); me["chave"] != nil {
		t.Errorf("%v", me)
	}
}
