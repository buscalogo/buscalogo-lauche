package ca

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	blcrypto "buscalogo-agent/internal/crypto"
	"buscalogo-agent/internal/ledger"
)

const IssueSkew = 5 * time.Minute

// IssueRequest is the JSON body for POST /api/ca/issue.
type IssueRequest struct {
	Domains     []string `json:"domains"`
	CSR         string   `json:"csr"`          // PEM
	OwnerPubKey string   `json:"owner_pubkey"` // hex Ed25519
	Timestamp   int64    `json:"timestamp"`    // unix ms
	Signature   string   `json:"signature"`    // hex
}

// IssueResponse is returned by the registry.
type IssueResponse struct {
	Cert  string `json:"cert"`  // leaf PEM
	Chain string `json:"chain"` // site + raiz, ou site + chave de emissão (Administração)
}

// CanonicalIssuePayload builds the bytes signed by the domain owner.
func CanonicalIssuePayload(ownerPub []byte, domains []string, csrPEM []byte, timestampMS int64) []byte {
	norm := make([]string, 0, len(domains))
	for _, d := range domains {
		d = ledger.NormalizeDomain(d)
		if d != "" {
			norm = append(norm, d)
		}
	}
	sort.Strings(norm)
	sum := sha256.Sum256(csrPEM)
	var b bytes.Buffer
	writeLenBytes(&b, ownerPub)
	_ = binary.Write(&b, binary.BigEndian, uint32(len(norm)))
	for _, d := range norm {
		writeLenBytes(&b, []byte(d))
	}
	writeLenBytes(&b, sum[:])
	_ = binary.Write(&b, binary.BigEndian, timestampMS)
	return b.Bytes()
}

func writeLenBytes(b *bytes.Buffer, v []byte) {
	_ = binary.Write(b, binary.BigEndian, uint32(len(v)))
	b.Write(v)
}

// SignIssueWithKey signs using ed25519 private key bytes.
func SignIssueWithKey(priv []byte, ownerPub []byte, domains []string, csrPEM []byte, timestampMS int64) ([]byte, error) {
	payload := CanonicalIssuePayload(ownerPub, domains, csrPEM, timestampMS)
	return blcrypto.Sign(priv, payload)
}

// VerifyIssueRequest checks signature and timestamp window.
func VerifyIssueRequest(ownerPub []byte, domains []string, csrPEM []byte, timestampMS int64, sig []byte) error {
	if len(ownerPub) != 32 {
		return fmt.Errorf("owner_pubkey inválida")
	}
	now := time.Now().UnixMilli()
	if timestampMS < now-IssueSkew.Milliseconds() || timestampMS > now+IssueSkew.Milliseconds() {
		return fmt.Errorf("timestamp fora da janela (±%s)", IssueSkew)
	}
	payload := CanonicalIssuePayload(ownerPub, domains, csrPEM, timestampMS)
	if !blcrypto.Verify(ownerPub, payload, sig) {
		return fmt.Errorf("assinatura inválida")
	}
	return nil
}

// GenerateLeafKeyAndCSR creates an ECDSA key + CSR for dnsNames.
func GenerateLeafKeyAndCSR(dnsNames []string) (keyPEM, csrPEM []byte, err error) {
	if len(dnsNames) == 0 {
		return nil, nil, fmt.Errorf("dnsNames vazio")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.CertificateRequest{
		Subject: pkix.Name{
			Organization: []string{"BuscaLogo"},
			CommonName:   dnsNames[0],
		},
		DNSNames: dnsNames,
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		return nil, nil, err
	}
	csrPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return keyPEM, csrPEM, nil
}

// renomear é trocado nos testes para simular falha e queda no meio da troca.
var renomear = os.Rename

// sufixoAnterior marca a cópia do conjunto que está sendo substituído.
const sufixoAnterior = ".antes"

// leafFiles são os arquivos de um certificado de site, na ordem da troca. A cadeia vai por
// último: é ela, com a chave, que o servidor carrega.
var leafFiles = []struct {
	name string
	mode os.FileMode
}{
	{LeafKeyName, 0o600},
	{LeafCertName, 0o644},
	{ChainName, 0o644},
}

// WriteLeafMaterial writes site.key, site.crt and site-chain.crt into certDir.
// Os três são preparados à parte e só então trocados. O conjunto anterior, se estiver
// inteiro, fica em cópia (.antes) até a troca terminar: um erro o restaura na hora, e uma queda
// do processo é desfeita no próximo início.
func WriteLeafMaterial(certDir string, keyPEM, certPEM, chainPEM []byte) error {
	if err := os.MkdirAll(certDir, 0o755); err != nil {
		return err
	}
	if len(chainPEM) == 0 {
		chainPEM = certPEM
	}
	defer func() {
		for _, f := range leafFiles {
			_ = os.Remove(filepath.Join(certDir, f.name+".novo"))
		}
	}()
	for i, data := range [][]byte{keyPEM, certPEM, chainPEM} {
		f := leafFiles[i]
		if err := writeFresh(filepath.Join(certDir, f.name+".novo"), data, f.mode); err != nil {
			return err
		}
	}
	// Um conjunto incompleto não substitui a cópia de um anterior que ainda sirva.
	saved := pairMatches(certDir)
	if saved {
		if err := saveLeaf(certDir); err != nil {
			return err
		}
	}
	for i, f := range leafFiles {
		p := filepath.Join(certDir, f.name)
		if err := renomear(p+".novo", p); err != nil {
			if saved {
				if errRestore := restoreLeaf(certDir, i); errRestore != nil {
					return fmt.Errorf("%w (e o certificado anterior não foi restaurado: %v)", err, errRestore)
				}
				removeSaved(certDir)
			}
			return err
		}
	}
	removeSaved(certDir)
	return nil
}

// removeSaved descarta a cópia do conjunto anterior.
func removeSaved(certDir string) {
	for _, f := range leafFiles {
		_ = os.Remove(filepath.Join(certDir, f.name+sufixoAnterior))
	}
}

// writeFresh grava um arquivo novo: um resto antigo manteria as permissões dele.
func writeFresh(path string, data []byte, mode os.FileMode) error {
	_ = os.Remove(path)
	return os.WriteFile(path, data, mode)
}

// pairMatches informa se a chave e o certificado servidos (a cadeia, se houver) combinam.
func pairMatches(certDir string) bool {
	cert := filepath.Join(certDir, ChainName)
	if _, err := os.Stat(cert); err != nil {
		cert = filepath.Join(certDir, LeafCertName)
	}
	_, err := tls.LoadX509KeyPair(cert, filepath.Join(certDir, LeafKeyName))
	return err == nil
}

// saveLeaf copia o conjunto atual para os arquivos .antes, sem tirá-lo do lugar.
func saveLeaf(certDir string) error {
	for _, f := range leafFiles {
		p := filepath.Join(certDir, f.name)
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(p + sufixoAnterior)
			continue
		}
		if err == nil {
			err = writeFresh(p+sufixoAnterior, data, f.mode)
		}
		if err != nil {
			return fmt.Errorf("guardar o certificado anterior: %w", err)
		}
	}
	return nil
}

// restoreLeaf devolve dos .antes os n primeiros arquivos. As cópias continuam lá, inteiras,
// para uma queda durante a restauração poder ser refeita.
func restoreLeaf(certDir string, n int) error {
	var errs []error
	for _, f := range leafFiles[:n] {
		p := filepath.Join(certDir, f.name)
		data, err := os.ReadFile(p + sufixoAnterior)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil {
			err = writeFresh(p+".novo", data, f.mode)
		}
		if err == nil {
			err = os.Rename(p+".novo", p)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// NormalizeDomains cleans and validates .bl/.lo hosts.
func NormalizeDomains(domains []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, d := range domains {
		d = ledger.NormalizeDomain(d)
		if d == "" || seen[d] {
			continue
		}
		if !ledger.ValidDomain(d) {
			return nil, fmt.Errorf("domínio inválido: %s", d)
		}
		seen[d] = true
		out = append(out, d)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("nenhum domínio válido")
	}
	sort.Strings(out)
	return out, nil
}

// DecodeHex soft-decodes hex strings.
func DecodeHex(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	return hex.DecodeString(s)
}
