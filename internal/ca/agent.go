package ca

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/paths"
)

// IssueURLResolver returns candidate registry base URLs for CA issue/root.
type IssueURLResolver func() []string

// SigningKeyFunc returns the account Ed25519 private key.
type SigningKeyFunc func() (ed25519.PrivateKey, error)

// AgentHelper helps Agents fetch root CA and issue leaf certs from registries.
type AgentHelper struct {
	Cfg     *config.Config
	Buf     *logx.Buffer
	Resolve IssueURLResolver
	SignKey SigningKeyFunc
	// FilterDomains optionally restricts SANs to domains the account owns in the ledger.
	FilterDomains func(domains []string) []string
	// PolicyCA devolve os endereços de certificados das regras assinadas. Vazio = descoberta
	// de emissores na rede.
	PolicyCA func() []string

	mu   sync.RWMutex
	root []byte

	// leafMu deixa pedir, trocar e recuperar o certificado um por vez: os arquivos em disco são
	// um conjunto só (chave, certificado e cadeia).
	leafMu sync.Mutex
}

// SetRootCache guarda em memória e em data/certs/rootCA.pem as raízes confiáveis: as embutidas
// ou, se o programa não embutir nenhuma, a recebida. O arquivo alimenta o NODE_EXTRA_CA_CERTS.
func (h *AgentHelper) SetRootCache(pemBytes []byte) error {
	if len(pemBytes) == 0 {
		return fmt.Errorf("root vazio")
	}
	if roots := TrustedRoots(pemBytes); len(roots) > 0 {
		pemBytes = bundlePEM(roots)
	}
	h.mu.Lock()
	h.root = append([]byte{}, pemBytes...)
	h.mu.Unlock()
	dir, err := paths.Certs()
	if err != nil {
		return err
	}
	return WriteRootFile(filepath.Join(dir, RootCertName), pemBytes)
}

// RootPEM devolve as raízes em memória ou em disco. Na primeira chamada, o arquivo em disco é
// regravado só com as embutidas.
func (h *AgentHelper) RootPEM() []byte {
	dir, err := paths.Certs()
	if err != nil {
		return nil
	}
	return h.loadRootCache(filepath.Join(dir, RootCertName), EmbeddedRootsPEM())
}

// loadRootCache lê o cache de raízes e, havendo raízes de base, regrava o arquivo só com elas:
// entram as que faltam (nó atualizado, cache semeado pelo pacote) e saem as estranhas, que
// versões antigas guardavam de qualquer emissor.
func (h *AgentHelper) loadRootCache(path string, base [][]byte) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.root) > 0 {
		return append([]byte{}, h.root...)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if merged := bundlePEM(trustedRoots(base, b)); len(merged) > 0 && !bytes.Equal(merged, b) {
		b = merged
		if err := WriteRootFile(path, b); err != nil && h.Buf != nil {
			h.Buf.Warnf("ca", "atualizar o cache de raízes: %v", err)
		}
	}
	h.root = append([]byte{}, b...)
	return b
}

// EnsureRoot fetches rootCA from a registry if local cache is empty.
func (h *AgentHelper) EnsureRoot() ([]byte, error) {
	if b := h.RootPEM(); len(b) > 0 {
		return b, nil
	}
	if emb := bundlePEM(TrustedRoots()); len(emb) > 0 {
		if err := h.SetRootCache(emb); err != nil && h.Buf != nil {
			h.Buf.Warnf("ca", "gravar o cache de raízes: %v", err)
		}
		return emb, nil
	}
	for _, base := range h.issueBases() {
		cli := &Client{BaseURL: base}
		pemBytes, err := cli.FetchRoot()
		if err != nil {
			if h.Buf != nil {
				h.Buf.Warnf("ca", "fetch root %s: %v", base, err)
			}
			continue
		}
		if err := h.SetRootCache(pemBytes); err != nil {
			return nil, err
		}
		if h.Buf != nil {
			h.Buf.Infof("ca", "rootCA baixada de %s", base)
		}
		return pemBytes, nil
	}
	return nil, fmt.Errorf("não foi possível obter rootCA de nenhum registry")
}

// ForceEnsureLeaf pede um certificado novo mesmo que o atual sirva. Se o pedido falhar, o atual
// continua no disco.
func (h *AgentHelper) ForceEnsureLeaf(domains []string, certDir string) error {
	return h.forceEnsureLeaf(domains, certDir, EmbeddedRootsPEM())
}

func (h *AgentHelper) forceEnsureLeaf(domains []string, certDir string, base [][]byte) error {
	h.leafMu.Lock()
	defer h.leafMu.Unlock()
	// Com endereço nas regras, nada sai do lugar antes de a resposta ser conferida.
	if urls := h.policyURLs(); len(urls) > 0 {
		return h.seAindaVale(h.ensure(urls, domains, certDir, base, true), certDir, base)
	}
	// Se nenhum emissor responder, o certificado atual volta: perder todos os sites por causa de
	// um pedido que falhou seria pior que ficar sem o nome novo.
	names := []string{LeafCertName, LeafKeyName, ChainName}
	for _, n := range names {
		p := filepath.Join(certDir, n)
		_ = os.Remove(p + ".antes")
		_ = os.Rename(p, p+".antes")
	}
	err := h.ensure(nil, domains, certDir, base, false)
	for _, n := range names {
		p := filepath.Join(certDir, n)
		if err != nil {
			if _, e := os.Stat(p + ".antes"); e == nil {
				_ = os.Rename(p+".antes", p)
			}
		} else {
			_ = os.Remove(p + ".antes")
		}
	}
	return h.seAindaVale(err, certDir, base)
}

// EnsureLeaf issues (or reuses) a leaf cert covering domains into certDir.
// Reuses only if the existing leaf is signed by the BuscaLogo root CA.
func (h *AgentHelper) EnsureLeaf(domains []string, certDir string) error {
	return h.ensureLeaf(domains, certDir, EmbeddedRootsPEM())
}

// ensureLeaf recebe as raízes de base (as embutidas, fora dos testes).
func (h *AgentHelper) ensureLeaf(domains []string, certDir string, base [][]byte) error {
	h.leafMu.Lock()
	defer h.leafMu.Unlock()
	return h.seAindaVale(h.ensure(h.policyURLs(), domains, certDir, base, false), certDir, base)
}

// seAindaVale marca o erro com ErrCertificadoAtualValido quando o certificado em disco serve,
// qualquer que seja o motivo da falha (emissor fora do ar, conta sem sessão…): sem isso, o
// servidor de sites o trocaria por um autoassinado.
func (h *AgentHelper) seAindaVale(err error, certDir string, base [][]byte) error {
	if err != nil && diskOK(certDir, h.trustedRoots(base), nil, time.Now()) {
		return fmt.Errorf("%w: %w", ErrCertificadoAtualValido, err)
	}
	return err
}

// ensure segue o fluxo das regras quando há urls, e a descoberta de emissores quando não há.
// force só vale no primeiro. Quem chama segura leafMu.
func (h *AgentHelper) ensure(urls, domains []string, certDir string, base [][]byte, force bool) error {
	roots := h.trustedRoots(base)
	if len(roots) == 0 {
		return fmt.Errorf("nenhuma raiz confiável para conferir o certificado")
	}
	if len(urls) > 0 {
		h.recoverPrevious(certDir, roots)
	}
	domains, err := NormalizeDomains(domains)
	if err != nil {
		return err
	}
	if h.FilterDomains != nil {
		domains = h.FilterDomains(domains)
		if len(domains) == 0 {
			return fmt.Errorf("nenhum domínio registrado no ledger para esta conta — registre o .bl/.lo antes de pedir certificado CA")
		}
		domains, err = NormalizeDomains(domains)
		if err != nil {
			return err
		}
	}
	renewBefore := 7 * 24 * time.Hour
	if h.Cfg != nil {
		if d, err := time.ParseDuration(strings.TrimSpace(h.Cfg.CA.RenewBefore)); err == nil && d > 0 {
			renewBefore = d
		}
	}
	if len(urls) > 0 {
		return h.ensureLeafFromPolicy(urls, domains, certDir, roots, renewBefore, force)
	}
	certPath := filepath.Join(certDir, LeafCertName)
	keyPath := filepath.Join(certDir, LeafKeyName)
	// Na troca de raiz valem a antiga e a nova.
	rootPEM := bundlePEM(roots)
	if leafOK(certPath, keyPath, domains, renewBefore, rootPEM) {
		return nil
	}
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
	bases := h.issueBases()
	if len(bases) == 0 {
		return fmt.Errorf("nenhum registry CA configurado — defina ca.issue_url ou registry.static_peers")
	}
	issuers, probeNotes := h.discoverIssuers(bases, rootFingerprints(rootPEM)...)
	if len(issuers) == 0 {
		detail := strings.Join(probeNotes, "; ")
		if detail == "" {
			detail = fmt.Sprintf("%d candidato(s) sem resposta can_issue", len(bases))
		}
		return fmt.Errorf("nenhum registry emissor online (can_issue) com a rootCA da mesh — %s", detail)
	}
	var lastErr error
	for _, iss := range issuers {
		// Qualquer nó pode se anunciar como emissor: nada é gravado antes de a cadeia chegar a uma
		// raiz confiável.
		certPEM, chainPEM, _, err := requestChain(iss.BaseURL, priv, domains, keyPEM, csrPEM, roots)
		if err != nil {
			lastErr = err
			if h.Buf != nil {
				h.Buf.Warnf("ca", "issue %s: %v", iss.BaseURL, err)
			}
			continue
		}
		if err := WriteLeafMaterial(certDir, keyPEM, certPEM, chainPEM); err != nil {
			return err
		}
		_ = saveLastIssuerURL(iss.BaseURL)
		if h.Buf != nil {
			h.Buf.Infof("ca", "leaf emitido por %s (fp=%s lat=%s) para %v", iss.BaseURL, iss.Fingerprint, iss.Latency.Truncate(time.Millisecond), domains)
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("nenhum registry CA alcançável")
	}
	return lastErr
}

func (h *AgentHelper) issueBases() []string {
	// Com endereço nas regras assinadas, ninguém mais é consultado.
	if urls := h.policyURLs(); len(urls) > 0 {
		return urls
	}
	var out []string
	seen := map[string]bool{}
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	// Prefer last successful issuer, then explicit config, then hints / mesh.
	if u := loadLastIssuerURL(); u != "" {
		add(u)
	}
	if h.Cfg != nil {
		add(h.Cfg.CA.IssueURL)
	}
	for _, ip := range loadPreferredIssuerIPs() {
		add(BaseURLFromYgg(ip, 9970))
	}
	if h.Resolve != nil {
		for _, u := range h.Resolve() {
			add(u)
		}
	}
	if h.Cfg != nil {
		for _, ip := range h.Cfg.Registry.StaticPeers {
			add(BaseURLFromYgg(ip, 9970))
		}
	}
	for _, ip := range loadKnownRegistryIPs() {
		add(BaseURLFromYgg(ip, 9970))
	}
	if ip := strings.TrimSpace(config.DefaultRegistryYggIP); ip != "" {
		add(BaseURLFromYgg(ip, 9970))
	}
	return out
}

// discoverIssuers probes candidates in parallel and keeps only nodes that
// advertise can_issue with one of the mesh root fingerprints.
// Returns apt issuers and short notes about rejected/unreachable candidates.
func (h *AgentHelper) discoverIssuers(bases []string, wantFPs ...string) ([]IssuerProbe, []string) {
	type result struct {
		idx int
		p   *IssuerProbe
	}
	ch := make(chan result, len(bases))
	for i, base := range bases {
		i, base := i, base
		go func() {
			cli := &Client{BaseURL: base}
			p, _ := cli.ProbeStatus()
			if p == nil {
				p = &IssuerProbe{BaseURL: base, Err: fmt.Errorf("probe nil")}
			}
			ch <- result{idx: i, p: p}
		}()
	}
	probes := make([]*IssuerProbe, len(bases))
	for range bases {
		r := <-ch
		probes[r.idx] = r.p
	}
	var issuers []IssuerProbe
	var notes []string
	addNote := func(s string) {
		if len(notes) >= 6 {
			return
		}
		notes = append(notes, s)
	}
	for _, p := range probes {
		if p == nil || p.Err != nil {
			if p != nil && p.Err != nil {
				if h.Buf != nil {
					h.Buf.Warnf("ca", "probe %s: %v", p.BaseURL, p.Err)
				}
				addNote(fmt.Sprintf("%s inacessível", shortenBase(p.BaseURL)))
			}
			continue
		}
		if !p.CanIssue {
			if h.Buf != nil {
				h.Buf.Infof("ca", "registry %s online mas não assina (can_issue=false)", p.BaseURL)
			}
			addNote(fmt.Sprintf("%s can_issue=false", shortenBase(p.BaseURL)))
			continue
		}
		if len(wantFPs) > 0 && !slices.Contains(wantFPs, p.Fingerprint) {
			if h.Buf != nil {
				h.Buf.Warnf("ca", "registry %s fingerprint divergente (got=%s want=%s) — ignorado", p.BaseURL, p.Fingerprint, strings.Join(wantFPs, ","))
			}
			addNote(fmt.Sprintf("%s fp divergente", shortenBase(p.BaseURL)))
			continue
		}
		issuers = append(issuers, *p)
	}
	// Um emissor antigo não cobre os subdomínios: ele só serve se não houver outro.
	sort.SliceStable(issuers, func(i, j int) bool { return issuers[i].Wildcard && !issuers[j].Wildcard })
	if h.Buf != nil {
		h.Buf.Infof("ca", "emissores aptos: %d de %d candidatos", len(issuers), len(bases))
	}
	return issuers, notes
}

func shortenBase(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "http://"), "https://")
	if len(u) > 48 {
		return u[:45] + "…"
	}
	return u
}

func leafOK(certPath, keyPath string, wantDomains []string, renewBefore time.Duration, rootPEM []byte) bool {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return false
	}
	if _, err := os.Stat(keyPath); err != nil {
		return false
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}
	if time.Until(cert.NotAfter) < renewBefore {
		return false
	}
	// Self-signed / unknown issuer must never count as a mesh CA leaf.
	if len(rootPEM) == 0 || !leafSignedByRoot(cert, rootPEM) {
		return false
	}
	have := map[string]bool{}
	for _, d := range cert.DNSNames {
		have[strings.ToLower(d)] = true
	}
	for _, d := range wantDomains {
		if !have[strings.ToLower(d)] {
			return false
		}
	}
	return true
}

func leafSignedByRoot(cert *x509.Certificate, rootPEM []byte) bool {
	if cert == nil || len(rootPEM) == 0 {
		return false
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(rootPEM) {
		return false
	}
	opts := x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if len(cert.DNSNames) > 0 {
		opts.DNSName = cert.DNSNames[0]
	}
	_, err := cert.Verify(opts)
	return err == nil
}
