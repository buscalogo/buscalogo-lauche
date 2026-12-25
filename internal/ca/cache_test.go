package ca

import (
	"os"
	"path/filepath"
	"testing"

	"buscalogo-agent/internal/paths"
)

// Nó atualizado: o rootCA.pem em disco só tem a raiz antiga e o programa novo embute as duas.
func TestCacheAntigoRecebeRaizNova(t *testing.T) {
	antiga, nova := raizDeTeste(t).PEM, raizDeTeste(t).PEM
	arquivo := filepath.Join(t.TempDir(), RootCertName)
	if err := os.WriteFile(arquivo, antiga, 0o644); err != nil {
		t.Fatal(err)
	}
	base := [][]byte{antiga, nova}

	got := (&AgentHelper{}).loadRootCache(arquivo, base)
	mesmasRaizes(t, splitRoots(got), antiga, nova)
	disco, err := os.ReadFile(arquivo)
	if err != nil {
		t.Fatal(err)
	}
	mesmasRaizes(t, splitRoots(disco), antiga, nova)
}

func TestCacheSemArquivoContinuaVazio(t *testing.T) {
	arquivo := filepath.Join(t.TempDir(), RootCertName)
	if got := (&AgentHelper{}).loadRootCache(arquivo, [][]byte{raizDeTeste(t).PEM}); len(got) != 0 {
		t.Fatal("sem cache em disco, nada a devolver")
	}
	if _, err := os.Stat(arquivo); !os.IsNotExist(err) {
		t.Fatal("não deveria criar o arquivo")
	}
}

// RootPEM e EnsureRoot passam pelo mesmo caminho (é o que /api/ca/root entrega).
func TestRootPEMAtualizaCacheEmDisco(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	dir, err := paths.Certs()
	if err != nil {
		t.Fatal(err)
	}
	outra := raizDeTeste(t).PEM
	arquivo := filepath.Join(dir, RootCertName)
	if err := os.WriteFile(arquivo, outra, 0o644); err != nil {
		t.Fatal(err)
	}
	want := append(append([][]byte{}, EmbeddedRootsPEM()...), outra)

	h := &AgentHelper{}
	mesmasRaizes(t, splitRoots(h.RootPEM()), splitRoots(want...)...)
	got, err := h.EnsureRoot()
	if err != nil {
		t.Fatal(err)
	}
	mesmasRaizes(t, splitRoots(got), splitRoots(want...)...)
	disco, err := os.ReadFile(arquivo)
	if err != nil {
		t.Fatal(err)
	}
	mesmasRaizes(t, splitRoots(disco), splitRoots(want...)...)
}
