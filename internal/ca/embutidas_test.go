package ca

import (
	"bytes"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

const arquivoEsperadas = "certs/esperadas.txt"

// lerEsperadas lê as impressões digitais: uma por linha, com comentários em "#".
func lerEsperadas(t *testing.T, texto string) []string {
	t.Helper()
	formato := regexp.MustCompile(`^[0-9a-f]{64}$`)
	var out []string
	for i, linha := range strings.Split(texto, "\n") {
		linha, _, _ = strings.Cut(linha, "#")
		if linha = strings.TrimSpace(linha); linha == "" {
			continue
		}
		if !formato.MatchString(linha) {
			t.Fatalf("%s, linha %d: %q não é uma impressão SHA-256 (64 dígitos hexadecimais minúsculos)", arquivoEsperadas, i+1, linha)
		}
		out = append(out, linha)
	}
	return out
}

// soEm devolve o que está em a e não está em b.
func soEm(a, b []string) []string {
	tem := map[string]bool{}
	for _, x := range b {
		tem[x] = true
	}
	var out []string
	for _, x := range a {
		if !tem[x] {
			out = append(out, x)
		}
	}
	return out
}

// Trava de publicação: o release.yml roda este teste antes de empacotar. Uma raiz esquecida fora
// do Git (o .gitignore ignora *.pem) deixaria os programas recusando os certificados novos.
func TestRaizesEmbutidasSaoAsEsperadas(t *testing.T) {
	texto, err := os.ReadFile(arquivoEsperadas)
	if err != nil {
		t.Fatalf("lista de raízes esperadas: %v", err)
	}
	esperadas, embutidas := lerEsperadas(t, string(texto)), EmbeddedRootFingerprints()
	if len(esperadas) == 0 {
		t.Fatalf("%s não lista nenhuma raiz", arquivoEsperadas)
	}
	for _, fp := range soEm(esperadas, embutidas) {
		t.Errorf("a raiz %s está em %s, mas NÃO foi embutida: falta o arquivo internal/ca/certs/rootCA-<número>.pem no Git?", fp, arquivoEsperadas)
	}
	for _, fp := range soEm(embutidas, esperadas) {
		t.Errorf("a raiz %s foi embutida, mas NÃO está em %s: acrescente-a à lista só se ela for mesmo da BuscaLogo", fp, arquivoEsperadas)
	}
}

func TestNenhumaChavePrivadaEmbutida(t *testing.T) {
	arquivos := 0
	err := fs.WalkDir(embeddedCerts, ".", func(nome string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		arquivos++
		if !nomeDeRaiz.MatchString(d.Name()) {
			t.Errorf("%s foi embutido e não é uma raiz", nome)
		}
		b, err := embeddedCerts.ReadFile(nome)
		if bytes.Contains(b, []byte("PRIVATE KEY")) {
			t.Errorf("%s contém uma chave privada e iria dentro do programa", nome)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if arquivos == 0 {
		t.Fatal("nenhum arquivo embutido")
	}
}
