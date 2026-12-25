package account

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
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
