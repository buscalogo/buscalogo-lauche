package sites

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"buscalogo-agent/internal/ca"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
)

// materialComEmissao grava site.key/site.crt/site-chain.crt assinados por uma intermediária
// e devolve a raiz.
func materialComEmissao(t *testing.T, dir string) []byte {
	t.Helper()
	raiz, err := ca.GenerateRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "BuscaLogo Emissão"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, raiz.Cert, &key.PublicKey, raiz.Key)
	if err != nil {
		t.Fatal(err)
	}
	inter, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	emissao := &ca.Authority{Cert: inter, Key: key, PEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
	keyPEM, csr, err := ca.GenerateLeafKeyAndCSR([]string{"buscalogo.bl"})
	if err != nil {
		t.Fatal(err)
	}
	certPEM, chainPEM, err := emissao.SignCSR(csr, []string{"buscalogo.bl"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := ca.WriteLeafMaterial(dir, keyPEM, certPEM, chainPEM); err != nil {
		t.Fatal(err)
	}
	return raiz.PEM
}

type emissorQueFalha struct{ err error }

func (e emissorQueFalha) EnsureLeaf([]string, string) error { return e.err }
func (e emissorQueFalha) EnsureRoot() ([]byte, error)       { return nil, e.err }
func (e emissorQueFalha) RootPEM() []byte                   { return nil }

func managerDeTeste(t *testing.T, issuer CertIssuer) (*Manager, string) {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	cfg := &config.Config{}
	cfg.Web.TLS.CertDir = t.TempDir()
	m := New(cfg, logx.NewBuffer(16))
	m.SetCertIssuer(issuer)
	return m, cfg.Web.TLS.CertDir
}

func TestCertificadoComIntermediariaContaComoDaCA(t *testing.T) {
	m, dir := managerDeTeste(t, nil)
	raiz := materialComEmissao(t, dir)
	if !m.leafFileSignedByRoot(raiz) {
		t.Fatal("cadeia com intermediária não reconhecida")
	}
}

func TestFalhaDaAdministracaoMantemOCertificadoAtual(t *testing.T) {
	m, dir := managerDeTeste(t, emissorQueFalha{fmt.Errorf("%w: fora do ar", ca.ErrCertificadoAtualValido)})
	materialComEmissao(t, dir)
	antes, err := os.ReadFile(filepath.Join(dir, ca.LeafKeyName))
	if err != nil {
		t.Fatal(err)
	}

	certFile, keyFile, err := m.ensureTLSMaterial()
	if err != nil {
		t.Fatal(err)
	}
	if certFile != filepath.Join(dir, ca.ChainName) || keyFile != filepath.Join(dir, ca.LeafKeyName) {
		t.Fatalf("servindo %s e %s", certFile, keyFile)
	}
	depois, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(antes, depois) {
		t.Fatal("a chave foi sobrescrita")
	}
	if _, _, _, mode := m.TLSStatus(); mode != "ca" {
		t.Fatalf("modo %q", mode)
	}
}

// Sem certificado aproveitável, o comportamento continua o de sempre.
func TestOutraFalhaContinuaCaindoNoSelfSigned(t *testing.T) {
	m, dir := managerDeTeste(t, emissorQueFalha{errors.New("sem emissor")})
	certFile, _, err := m.ensureTLSMaterial()
	if err != nil {
		t.Fatal(err)
	}
	if certFile != filepath.Join(dir, defaultCertName) {
		t.Fatalf("servindo %s", certFile)
	}
	if _, _, _, mode := m.TLSStatus(); mode != "self_signed" {
		t.Fatalf("modo %q", mode)
	}
}
