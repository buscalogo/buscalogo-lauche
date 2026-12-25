package ca

import (
	"bytes"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"buscalogo-agent/internal/ledger"
)

// Com o endereço da Administração nas regras assinadas, existe um só emissor: pede-se apenas a
// ele, a cadeia (site + chave de emissão) tem de chegar a uma raiz confiável e o certificado
// preso a uma raiz que não é a preferida (a última) é renovado.

// ErrCertificadoAtualValido acompanha a falha de um pedido à Administração quando o certificado
// em disco ainda serve: quem chama deve continuar com ele.
var ErrCertificadoAtualValido = errors.New("o certificado atual continua valendo")

// PolicyCAFrom devolve os endereços de certificados das regras assinadas em vigor no ledger.
func PolicyCAFrom(e *ledger.Engine) func() []string {
	return func() []string {
		if e == nil {
			return nil
		}
		if p := e.Policy(); p != nil {
			return p.CAURLs
		}
		return nil
	}
}

// policyURLs devolve os endereços da Administração, sem vazios nem repetidos.
func (h *AgentHelper) policyURLs() []string {
	if h.PolicyCA == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, u := range h.PolicyCA() {
		u = strings.TrimSpace(u)
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// VerifyChain confere o certificado do site (o primeiro de chainPEM), usando os demais como
// intermediários, contra as raízes, para cada domínio pedido. Devolve o índice da raiz usada,
// procurando da preferida (a última) para a primeira.
func VerifyChain(chainPEM []byte, roots [][]byte, domains []string, now time.Time) (int, error) {
	certs, err := parseChain(chainPEM)
	if err != nil {
		return -1, err
	}
	if len(domains) == 0 {
		return -1, fmt.Errorf("nenhum domínio para conferir")
	}
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	lastErr := errors.New("nenhuma raiz confiável")
	for i := len(roots) - 1; i >= 0; i-- {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(roots[i]) {
			continue
		}
		opts := x509.VerifyOptions{
			Roots:         pool,
			Intermediates: inter,
			CurrentTime:   now,
			KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		ok := true
		for _, d := range domains {
			opts.DNSName = ledger.NormalizeDomain(d)
			if opts.DNSName == "" {
				return -1, fmt.Errorf("domínio vazio")
			}
			if _, err := certs[0].Verify(opts); err != nil {
				lastErr, ok = fmt.Errorf("%s: %w", opts.DNSName, err), false
				break
			}
		}
		if ok {
			return i, nil
		}
	}
	return -1, fmt.Errorf("cadeia recusada: %w", lastErr)
}

// parseChain lê os certificados de um PEM; blocos que não são certificado são ignorados.
func parseChain(chainPEM []byte) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for rest := chainPEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("certificado ilegível na cadeia: %w", err)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("cadeia sem certificado")
	}
	return out, nil
}

// diskOK confere a cadeia e a chave gravadas, como o servidor de sites as carrega. Sem
// domínios, basta a cadeia valer para o primeiro nome do próprio certificado.
func diskOK(certDir string, roots [][]byte, domains []string, at time.Time) bool {
	return setOK(certDir, "", roots, domains, at)
}

// setOK é o diskOK de um conjunto: o atual (sufixo vazio) ou a cópia anterior.
func setOK(certDir, suffix string, roots [][]byte, domains []string, at time.Time) bool {
	chain, err := os.ReadFile(filepath.Join(certDir, ChainName+suffix))
	if err != nil {
		return false
	}
	key, err := os.ReadFile(filepath.Join(certDir, LeafKeyName+suffix))
	if err != nil {
		return false
	}
	if _, err := tls.X509KeyPair(chain, key); err != nil {
		return false
	}
	if len(domains) == 0 {
		certs, err := parseChain(chain)
		if err != nil || len(certs[0].DNSNames) == 0 {
			return false
		}
		domains = certs[0].DNSNames[:1]
	}
	_, err = VerifyChain(chain, roots, domains, at)
	return err == nil
}

// trustedRoots são as raízes aceitas no fluxo das regras: as de base (embutidas) e, só se o
// programa não embutir nenhuma, as do cache. A última é a preferida.
func (h *AgentHelper) trustedRoots(base [][]byte) [][]byte {
	if roots := splitRoots(base...); len(roots) > 0 {
		return roots
	}
	return splitRoots(h.RootPEM())
}

// recoverPrevious desfaz uma troca interrompida: se o conjunto atual não serve e a cópia
// anterior serve, ela volta para o lugar.
func (h *AgentHelper) recoverPrevious(certDir string, roots [][]byte) {
	now := time.Now()
	if diskOK(certDir, roots, nil, now) || !setOK(certDir, sufixoAnterior, roots, nil, now) {
		return
	}
	if err := restoreLeaf(certDir, len(leafFiles)); err != nil {
		if h.Buf != nil {
			h.Buf.Warnf("ca", "recuperar o certificado anterior: %v", err)
		}
		return
	}
	removeSaved(certDir)
	if h.Buf != nil {
		h.Buf.Infof("ca", "certificado anterior recuperado de uma troca interrompida")
	}
}

// ensureLeafFromPolicy é o EnsureLeaf quando as regras dizem onde pedir os certificados.
// Com force, o certificado atual não é reaproveitado, mas continua no lugar até a troca.
func (h *AgentHelper) ensureLeafFromPolicy(urls, domains []string, certDir string, roots [][]byte, renewBefore time.Duration, force bool) error {
	if len(roots) == 0 {
		return fmt.Errorf("nenhuma raiz confiável para conferir o certificado")
	}
	if !force && diskOK(certDir, roots[len(roots)-1:], domains, time.Now().Add(renewBefore)) {
		return nil
	}
	err := h.requestFromPolicy(urls, domains, certDir, roots)
	if err != nil && diskOK(certDir, roots, nil, time.Now()) {
		return fmt.Errorf("%w: %w", ErrCertificadoAtualValido, err)
	}
	return err
}

// requestFromPolicy tenta os endereços da Administração na ordem; só grava o que conferir.
func (h *AgentHelper) requestFromPolicy(urls, domains []string, certDir string, roots [][]byte) error {
	if h.SignKey == nil {
		return fmt.Errorf("sem chave de conta — faça login para emitir certificado CA")
	}
	priv, err := h.SignKey()
	if err != nil {
		return fmt.Errorf("chave de conta: %w", err)
	}
	keyPEM, csrPEM, err := GenerateLeafKeyAndCSR(domains)
	if err != nil {
		return err
	}
	var errs []error
	for _, u := range urls {
		certPEM, chainPEM, err := requestChain(u, priv, domains, keyPEM, csrPEM, roots)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", shortenBase(u), err))
			if h.Buf != nil {
				h.Buf.Warnf("ca", "pedir certificado à Administração %s: %v", u, err)
			}
			continue
		}
		if err := WriteLeafMaterial(certDir, keyPEM, certPEM, chainPEM); err != nil {
			return err
		}
		if h.Buf != nil {
			h.Buf.Infof("ca", "certificado emitido pela Administração %s para %v", u, domains)
		}
		return nil
	}
	return fmt.Errorf("a Administração não emitiu o certificado: %w", errors.Join(errs...))
}

// requestChain pede o certificado a um endereço e devolve o do site e a cadeia já conferidos.
func requestChain(base string, priv ed25519.PrivateKey, domains []string, keyPEM, csrPEM []byte, roots [][]byte) (certPEM, chainPEM []byte, err error) {
	resp, err := (&Client{BaseURL: base}).Issue(priv, domains, csrPEM)
	if err != nil {
		return nil, nil, err
	}
	leaf, err := parseChain([]byte(resp.Cert))
	if err != nil {
		return nil, nil, err
	}
	raw := resp.Chain
	if raw == "" {
		raw = resp.Cert
	}
	certs, err := parseChain([]byte(raw))
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(certs[0].Raw, leaf[0].Raw) {
		return nil, nil, fmt.Errorf("a cadeia não começa pelo certificado do site")
	}
	// Regrava só os certificados: nada mais que venha na resposta vai para o disco.
	for _, c := range certs {
		chainPEM = append(chainPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs[0].Raw})
	if _, err := tls.X509KeyPair(chainPEM, keyPEM); err != nil {
		return nil, nil, fmt.Errorf("o certificado não é da chave pedida: %w", err)
	}
	root, err := VerifyChain(chainPEM, roots, domains, time.Now())
	if err != nil {
		return nil, nil, err
	}
	if root != len(roots)-1 {
		return nil, nil, fmt.Errorf("cadeia recusada: termina numa raiz antiga, e não na preferida — o emissor ainda não assina com a raiz nova")
	}
	return certPEM, chainPEM, nil
}
