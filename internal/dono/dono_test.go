package dono

import (
	"crypto/ed25519"
	"os"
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
