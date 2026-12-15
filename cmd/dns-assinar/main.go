// dns-assinar gera a chave de atualização do BuscaLogo DNS e assina o manifesto de cada versão.
//
//	dns-assinar chave  -key ARQUIVO
//	dns-assinar assinar -key ARQUIVO -version X -base URL -windows setup.exe -linux pacote.deb -out atualizacao.json
//	dns-assinar conferir -in atualizacao.json
//
// A chave privada nunca entra no repositório nem no GitHub: quem a tiver consegue instalar
// programas, como administrador, em todos os computadores com o BuscaLogo DNS.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"buscalogo-agent/internal/selfupdate"
)

func main() {
	if len(os.Args) < 2 {
		fail(errors.New("use: dns-assinar chave | assinar | conferir"))
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	key := fs.String("key", "", "arquivo da chave privada")
	ver := fs.String("version", "", "versão publicada")
	base := fs.String("base", "", "endereço da pasta onde os pacotes serão baixados")
	win := fs.String("windows", "", "instalador do Windows")
	lin := fs.String("linux", "", "pacote .deb")
	in := fs.String("in", "", "manifesto a conferir")
	out := fs.String("out", "atualizacao.json", "manifesto assinado")
	_ = fs.Parse(os.Args[2:])
	var err error
	switch os.Args[1] {
	case "chave":
		err = newKey(*key)
	case "assinar":
		err = sign(*key, *ver, strings.TrimRight(*base, "/"), *win, *lin, *out)
	case "conferir":
		err = check(*in)
	default:
		err = fmt.Errorf("comando desconhecido: %s", os.Args[1])
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "erro:", err)
	os.Exit(1)
}

func newKey(path string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// O_EXCL: nunca sobrescreve uma chave existente.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return nil
}

func sign(keyFile, ver, base, win, lin, out string) error {
	if ver == "" || base == "" || (win == "" && lin == "") {
		return errors.New("informe -version, -base e ao menos um pacote")
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("arquivo de chave inválido")
	}
	m := selfupdate.Manifest{Version: ver, Published: time.Now().UTC().Format(time.RFC3339), Assets: map[string]selfupdate.Asset{}}
	for name, path := range map[string]string{"windows_amd64": win, "linux_amd64": lin} {
		if path == "" {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		m.Assets[name] = selfupdate.Asset{URL: base + "/" + filepath.Base(path), SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}
	}
	b, err := selfupdate.Sign(m, ed25519.NewKeyFromSeed(seed))
	if err != nil {
		return err
	}
	return os.WriteFile(out, b, 0o644)
}

// check usa as chaves embutidas no programa: é a mesma conferência que os clientes fazem.
func check(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	keys, err := selfupdate.ParseKeys(selfupdate.PublicKeys)
	if err != nil {
		return err
	}
	m, err := selfupdate.Open(b, keys)
	if err != nil {
		return err
	}
	fmt.Printf("assinatura válida: versão %s\n", m.Version)
	for name, a := range m.Assets {
		fmt.Printf("  %s %d bytes %s\n    %s\n", name, a.Size, a.SHA256, a.URL)
	}
	return nil
}
