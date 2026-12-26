package dono

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChaveERecuperacao(t *testing.T) {
	free := func(ed25519.PublicKey) (bool, error) { return false, nil }
	busy := func(ed25519.PublicKey) (bool, error) { return true, nil }
	a, b := New(t.TempDir()), New(t.TempDir())
	if p, err := a.Public(); p != nil || err != nil {
		t.Fatal("chave criada sem ninguém pedir")
	}
	k1, err := a.Key()
	if err != nil {
		t.Fatal(err)
	}
	if k2, _ := a.Key(); !k1.Equal(k2) {
		t.Fatal("chave mudou")
	}
	if st, _ := os.Stat(a.path); st.Mode().Perm() != 0o600 {
		t.Errorf("permissão %v", st.Mode())
	}
	code, err := a.RecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Recover(strings.Replace(code, code[:1], map[bool]string{true: "B", false: "A"}[code[0] == 'A'], 1), free); err == nil {
		t.Error("aceitou código errado")
	}
	if _, err := b.Key(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Recover(code, busy); err == nil {
		t.Error("trocou a chave de quem tem domínios")
	}
	typed := " " + strings.ToLower(strings.ReplaceAll(code, "-", " ")) + "\n"
	if p, err := b.Recover(typed, free); err != nil || !p.Equal(k1.Public()) {
		t.Error(p, err)
	}
	// Arquivo danificado nunca vira uma chave nova.
	_ = os.WriteFile(b.path, []byte("xx"), 0o600)
	if _, err := b.Key(); err == nil {
		t.Error("criou chave por cima de uma danificada")
	}
	if _, err := b.Recover(code, free); err != nil {
		t.Error(err)
	}
}

// Recuperar troca a chave deste computador: a anterior, mesmo danificada, fica guardada.
func TestRecuperarGuardaAChaveAnterior(t *testing.T) {
	free := func(ed25519.PublicKey) (bool, error) { return false, nil }
	a, b := New(t.TempDir()), New(t.TempDir())
	code, err := a.RecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Key(); err != nil {
		t.Fatal(err)
	}
	antes, _ := os.ReadFile(b.path)
	copias := func() []string {
		l, _ := filepath.Glob(filepath.Join(filepath.Dir(b.path), "dominios-*.key"))
		return l
	}
	if _, err := b.Recover(code, free); err != nil {
		t.Fatal(err)
	}
	l := copias()
	if len(l) != 1 {
		t.Fatalf("cópias: %v", l)
	}
	if got, _ := os.ReadFile(l[0]); string(got) != string(antes) {
		t.Error("a cópia não é a chave anterior")
	}
	_ = os.WriteFile(b.path, []byte("xx"), 0o600)
	if _, err := b.Recover(code, free); err != nil {
		t.Fatal(err)
	}
	if len(copias()) != 2 {
		t.Error("a chave danificada foi apagada sem cópia")
	}
	if _, err := b.Recover(code, free); err != nil || len(copias()) != 2 {
		t.Error("recuperar a mesma chave não precisa de cópia", err)
	}
}
