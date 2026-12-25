package ca

import (
	"bytes"
	"encoding/pem"
	"testing"
	"testing/fstest"
	"time"
)

// raizDeTeste gera uma raiz nova (mesmo Subject das demais, como numa troca de raiz).
func raizDeTeste(t *testing.T) *Authority {
	t.Helper()
	a, err := GenerateRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mesmasRaizes(t *testing.T, got [][]byte, want ...[]byte) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d raízes, esperava %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("raiz %d fora do lugar ou alterada", i+1)
		}
	}
}

func TestRaizesEmbutidasEmOrdem(t *testing.T) {
	r1, r2, r10 := raizDeTeste(t).PEM, raizDeTeste(t).PEM, raizDeTeste(t).PEM
	fsys := fstest.MapFS{
		"certs/rootCA-10.pem":    {Data: r10},
		"certs/rootCA-2.pem":     {Data: r2},
		"certs/rootCA.pem":       {Data: r1},
		"certs/rootCA-key.pem":   {Data: []byte("-----BEGIN CERTIFICATE-----\n")},
		"certs/rootCA-3.pem":     {Data: []byte("isto não é um certificado")},
		"certs/README.md":        {Data: []byte("# leia")},
		"certs/outra/rootCA.pem": {Data: r1},
	}
	mesmasRaizes(t, rootsFrom(fsys), r1, r2, r10)
}

func TestRaizesConfiaveis(t *testing.T) {
	r1, r2, r3 := raizDeTeste(t).PEM, raizDeTeste(t).PEM, raizDeTeste(t).PEM
	base := [][]byte{r1, r2}

	// havendo raízes de base, nenhuma de fora entra
	mesmasRaizes(t, trustedRoots(base, r2), r1, r2)
	mesmasRaizes(t, trustedRoots(base, r3), r1, r2)
	// um pacote com várias raízes vira uma entrada por certificado
	mesmasRaizes(t, trustedRoots(nil, bundlePEM([][]byte{r3, r1, r3})), r3, r1)
	// repetição é por DER: o mesmo certificado com texto em volta é o mesmo
	mesmasRaizes(t, trustedRoots(append(base, append([]byte("# cópia\n"), r1...))), r1, r2)
	// lixo, vazio e chave não entram
	chave := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte("x")})
	mesmasRaizes(t, trustedRoots(nil, r1, nil, []byte("lixo"), chave, r2), r1, r2)
}

func TestFolhaDeQualquerRaizEImpressoes(t *testing.T) {
	velha, nova, fora := raizDeTeste(t), raizDeTeste(t), raizDeTeste(t)
	pacote := bundlePEM([][]byte{velha.PEM, nova.PEM})
	_, csr, err := GenerateLeafKeyAndCSR([]string{"loja.bl"})
	if err != nil {
		t.Fatal(err)
	}
	for nome, c := range map[string]struct {
		a    *Authority
		want bool
	}{"velha": {velha, true}, "nova": {nova, true}, "fora": {fora, false}} {
		certPEM, _, err := c.a.SignCSR(csr, []string{"loja.bl"}, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := parseCertPEM(certPEM)
		if err != nil {
			t.Fatal(err)
		}
		if got := leafSignedByRoot(cert, pacote); got != c.want {
			t.Errorf("folha da raiz %s: aceita=%v", nome, got)
		}
	}
	got := rootFingerprints(pacote)
	if len(got) != 2 || got[0] != velha.FingerprintSHA256() || got[1] != nova.FingerprintSHA256() {
		t.Fatalf("impressões digitais: %v", got)
	}
}
