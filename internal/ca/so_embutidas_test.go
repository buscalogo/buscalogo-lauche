package ca

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"buscalogo-agent/internal/paths"
)

// registryIntruso diz can_issue: true, com a impressão digital dada, e assina com raiz própria.
func registryIntruso(t *testing.T, impressao string) (srv *httptest.Server, raiz *Authority, emissoes *atomic.Int32) {
	t.Helper()
	raiz, emissoes = raizDeTeste(t), &atomic.Int32{}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ca/status" {
			_ = json.NewEncoder(w).Encode(map[string]any{"can_issue": true, "wildcard": true, "fingerprint_sha256": impressao})
			return
		}
		emissoes.Add(1)
		var req IssueRequest
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		cert, chain, err := raiz.SignCSR([]byte(req.CSR), req.Domains, DefaultLeafTTL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(IssueResponse{Cert: string(cert), Chain: string(chain)})
	}))
	t.Cleanup(srv.Close)
	return srv, raiz, emissoes
}

// Sem endereço nas regras, qualquer nó pode se dizer emissor: a resposta dele não pode deixar
// nada para trás, nem certificado nem raiz.
func TestIntrusoNaoDeixaRaizNemCertificado(t *testing.T) {
	for nome, c := range map[string]struct {
		impressao string
		pedidos   int32
	}{
		"não informa a impressão digital": {"", 0},
		"informa a dele":                  {strings.Repeat("ab", 32), 0},
		"finge ter a raiz embutida":       {EmbeddedRootFingerprints()[0], 1},
	} {
		t.Run(nome, func(t *testing.T) {
			h := helperDeTeste(t)
			srv, _, emissoes := registryIntruso(t, c.impressao)
			h.Cfg.CA.IssueURL = srv.URL
			dir := t.TempDir()

			if err := h.EnsureLeaf([]string{"loja.bl"}, dir); err == nil {
				t.Fatal("aceitou o certificado do intruso")
			}
			if n := emissoes.Load(); n != c.pedidos {
				t.Errorf("%d pedidos de emissão, esperava %d", n, c.pedidos)
			}
			if got := arquivos(t, dir); len(got) != 0 {
				t.Errorf("gravou %d arquivos de certificado", len(got))
			}
			certs, err := paths.Certs()
			if err != nil {
				t.Fatal(err)
			}
			if got := arquivos(t, certs); len(got) != 0 {
				t.Errorf("deixou %d arquivos em data/certs", len(got))
			}
			root, err := h.EnsureRoot()
			if err != nil {
				t.Fatal(err)
			}
			mesmasRaizes(t, splitRoots(root), splitRoots(EmbeddedRootsPEM()...)...)
		})
	}
}

// Raiz estranha que já estava no cache (versões antigas a guardavam) não é aceita e sai do disco.
func TestRaizDoCacheNaoValeComRaizesEmbutidas(t *testing.T) {
	h := helperDeTeste(t)
	certs, err := paths.Certs()
	if err != nil {
		t.Fatal(err)
	}
	intrusa := raizDeTeste(t)
	arquivo := filepath.Join(certs, RootCertName)
	if err := os.WriteFile(arquivo, bundlePEM(append(EmbeddedRootsPEM(), intrusa.PEM)), 0o644); err != nil {
		t.Fatal(err)
	}
	mesmasRaizes(t, TrustedRoots(intrusa.PEM), splitRoots(EmbeddedRootsPEM()...)...)

	// Um certificado dela em disco não conta como bom.
	dir := t.TempDir()
	gravaCadeia(t, dir, intrusa, DefaultLeafTTL, "loja.bl")
	if err := h.EnsureLeaf([]string{"loja.bl"}, dir); err == nil {
		t.Fatal("aproveitou certificado de raiz que não é embutida")
	}
	// Os programas chamam RootPEM na partida.
	mesmasRaizes(t, splitRoots(h.RootPEM()), splitRoots(EmbeddedRootsPEM()...)...)
	disco, err := os.ReadFile(arquivo)
	if err != nil {
		t.Fatal(err)
	}
	mesmasRaizes(t, splitRoots(disco), splitRoots(EmbeddedRootsPEM()...)...)

	// Nem quem tenta guardá-la de propósito consegue.
	if err := h.SetRootCache(intrusa.PEM); err != nil {
		t.Fatal(err)
	}
	mesmasRaizes(t, splitRoots(h.RootPEM()), splitRoots(EmbeddedRootsPEM()...)...)
}
