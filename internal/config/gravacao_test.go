//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func modo(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// A config tem senhas: só a pessoa dona lê, e uma gravação interrompida não a deixa pela metade.
func TestConfigGravadaDeUmaVezESoParaODono(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BUSCALOGO_HOME", home)
	c, err := Load() // sem arquivo, cria
	if err != nil {
		t.Fatal(err)
	}
	p := c.Path()
	if m := modo(t, p); m != 0o600 {
		t.Errorf("config nova: %o", m)
	}
	// A de versões anteriores, ou copiada pelo pacote, é fechada ao abrir.
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(); err != nil {
		t.Fatal(err)
	}
	if m := modo(t, p); m != 0o600 {
		t.Errorf("config de antes: %o", m)
	}
	// Quem está lendo o arquivo anterior continua com ele inteiro.
	aberto, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer aberto.Close()
	antes, _ := aberto.Stat()
	c.Node.Name = "novo"
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if agora, _ := os.Stat(p); os.SameFile(antes, agora) {
		t.Error("a config foi escrita por cima da anterior")
	}
	if l, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*")); len(l) != 1 {
		t.Errorf("sobraram arquivos: %v", l)
	}
	// Pasta de dados com a config em outro lugar: o atalho continua sendo um atalho.
	fora := filepath.Join(t.TempDir(), "minha.yaml")
	if err := os.Rename(p, fora); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fora, p); err != nil {
		t.Fatal(err)
	}
	c.Node.Name = "pelo-atalho"
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(p); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("o atalho virou arquivo")
	}
	if c, err = Load(); err != nil || c.Node.Name != "pelo-atalho" {
		t.Errorf("%v", err)
	}
}
