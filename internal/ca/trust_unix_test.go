//go:build unix

package ca

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestArquivosDeConfianca(t *testing.T) {
	alvo := &trustTarget{dir: "/ancoras", ext: ".crt"}
	for n, want := range map[int][]string{
		1: {"/ancoras/buscalogo-root-ca.crt"},
		2: {"/ancoras/buscalogo-root-ca.crt", "/ancoras/buscalogo-root-ca-2.crt"},
		3: {"/ancoras/buscalogo-root-ca.crt", "/ancoras/buscalogo-root-ca-2.crt", "/ancoras/buscalogo-root-ca-3.crt"},
	} {
		if got := alvo.files(n); !reflect.DeepEqual(got, want) {
			t.Errorf("%d raízes: %v", n, got)
		}
	}
}

func TestConfiancaSoComTodas(t *testing.T) {
	r1, r2 := raizDeTeste(t).PEM, raizDeTeste(t).PEM
	alvo := &trustTarget{dir: t.TempDir(), ext: ".crt"}
	grava := func(nome string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(alvo.dir, nome), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	quer := [][]byte{r1, r2}
	if alvo.hasRoots(quer) || alvo.hasRoots(nil) {
		t.Fatal("diretório vazio não é confiável")
	}
	grava("buscalogo-root-ca.crt", r1)
	if alvo.hasRoots(quer) {
		t.Fatal("só a antiga instalada: falta a nova")
	}
	grava("buscalogo-root-ca-2.crt", r1)
	if alvo.hasRoots(quer) {
		t.Fatal("o arquivo existe, mas não contém a raiz nova")
	}
	grava("buscalogo-root-ca-2.crt", r2)
	if !alvo.hasRoots(quer) {
		t.Fatal("as duas instaladas")
	}
	// binário sem raiz embutida: vale a existência do primeiro arquivo, como antes
	if !alvo.hasRoots(nil) {
		t.Fatal("sem raiz embutida, basta o arquivo")
	}

	grava("outra-ca.crt", r1)
	want := []string{
		filepath.Join(alvo.dir, "buscalogo-root-ca-2.crt"),
		filepath.Join(alvo.dir, "buscalogo-root-ca.crt"),
	}
	if got := alvo.installedFiles(); !reflect.DeepEqual(got, want) {
		t.Fatalf("a remoção deve levar só as raízes BuscaLogo: %v", got)
	}
}

func TestConfiancaDeAppsPedeTodas(t *testing.T) {
	r1, r2 := raizDeTeste(t).PEM, raizDeTeste(t).PEM
	home := t.TempDir()
	quer := [][]byte{r1, r2}
	if userFilesHaveRoots(home, quer) {
		t.Fatal("sem arquivo")
	}
	if _, err := writeUserRootCA(home, r1); err != nil {
		t.Fatal(err)
	}
	if userFilesHaveRoots(home, quer) {
		t.Fatal("falta a nova")
	}
	if _, err := writeUserRootCA(home, bundlePEM(quer)); err != nil {
		t.Fatal(err)
	}
	if !userFilesHaveRoots(home, quer) {
		t.Fatal("as duas no rootCA.pem")
	}
	if _, err := writeUserRootCA(home, bundlePEM(append(quer[:2:2], raizDeTeste(t).PEM))); err != nil {
		t.Fatal(err)
	}
	if userFilesHaveRoots(home, quer) {
		t.Fatal("há uma raiz estranha: é preciso reinstalar")
	}
	if _, err := writeUserRootCA(home, bundlePEM(quer)); err != nil {
		t.Fatal(err)
	}
	// um ca-bundle.crt antigo (SSL_CERT_FILE) também precisa ser refeito
	if err := os.WriteFile(userBundlePath(home), r1, 0o644); err != nil {
		t.Fatal(err)
	}
	if userFilesHaveRoots(home, quer) {
		t.Fatal("bundle desatualizado")
	}
}

// Usa o certutil de verdade, mas só em bancos NSS dentro de um diretório temporário.
func TestNSSUmaEntradaPorRaiz(t *testing.T) {
	certutil, err := exec.LookPath("certutil")
	if err != nil {
		t.Skip("sem certutil")
	}
	r1, r2 := raizDeTeste(t).PEM, raizDeTeste(t).PEM
	home := t.TempDir()
	db := filepath.Join(home, ".pki", "nssdb")

	if _, err := installNSSTrust(nil, home, [][]byte{r1}); err != nil {
		t.Fatal(err)
	}
	if nssHasRoots(certutil, db, [][]byte{r1, r2}) {
		t.Fatal("falta a nova")
	}
	for range 2 { // reinstalar não duplica
		if _, err := installNSSTrust(nil, home, [][]byte{r1, r2}); err != nil {
			t.Fatal(err)
		}
	}
	if !nssHasRoots(certutil, db, [][]byte{r1, r2}) {
		t.Fatal("as duas deveriam estar no NSS")
	}
	if n := len(splitRoots(nssExport(certutil, db))); n != 2 {
		t.Fatalf("%d certificados no banco, esperava 2", n)
	}
	removeNSSRoots(certutil, db)
	if n := len(splitRoots(nssExport(certutil, db))); n != 0 {
		t.Fatalf("sobraram %d certificados", n)
	}
}
