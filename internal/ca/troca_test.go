package ca

import (
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// troca substitui a renomeação durante o teste.
func troca(t *testing.T, f func(de, para string) error) {
	t.Helper()
	antes := renomear
	renomear = f
	t.Cleanup(func() { renomear = antes })
}

func aoVivo(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, n := range []string{LeafKeyName, LeafCertName, ChainName} {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		out[n] = string(b)
	}
	return out
}

func foraDoAr() string {
	s := httptest.NewServer(http.NotFoundHandler())
	s.Close()
	return s.URL
}

func TestFalhaAoRenomearRestauraOConjuntoAnterior(t *testing.T) {
	for _, falha := range []string{LeafKeyName, LeafCertName, ChainName} {
		t.Run(falha, func(t *testing.T) {
			h := helperDeTeste(t)
			velha, nova := raizDeTeste(t), raizDeTeste(t)
			raizes := [][]byte{velha.PEM, nova.PEM}
			adm := novoEmissorFalso(t, emissaoDeTeste(t, nova))
			h.PolicyCA = func() []string { return []string{adm.URL} }
			dir := t.TempDir()
			gravaCadeia(t, dir, velha, DefaultLeafTTL, "loja.bl")
			antes := aoVivo(t, dir)
			troca(t, func(de, para string) error {
				if filepath.Base(para) == falha {
					return errors.New("disco com defeito")
				}
				return os.Rename(de, para)
			})

			err := h.ensureLeaf([]string{"loja.bl"}, dir, raizes)
			if !errors.Is(err, ErrCertificadoAtualValido) {
				t.Fatalf("err=%v", err)
			}
			mesmosArquivos(t, antes, arquivos(t, dir))
		})
	}
}

// O processo morre depois de n renomeações; no início seguinte a Administração está fora.
func TestQuedaNoMeioDaTrocaRecuperaNoProximoInicio(t *testing.T) {
	for n, nome := range []string{"antes da primeira", "só a chave", "chave e certificado", "todos"} {
		t.Run(nome, func(t *testing.T) {
			h := helperDeTeste(t)
			velha, nova := raizDeTeste(t), raizDeTeste(t)
			raizes := [][]byte{velha.PEM, nova.PEM}
			dir := t.TempDir()
			gravaCadeia(t, dir, velha, DefaultLeafTTL, "loja.bl")
			antes := aoVivo(t, dir)
			key, cert, chain := cadeiaDeTeste(t, nova, DefaultLeafTTL, "loja.bl")

			feitas := 0
			troca(t, func(de, para string) error {
				if feitas == n {
					panic("queda")
				}
				if err := os.Rename(de, para); err != nil {
					return err
				}
				feitas++
				if feitas == 3 && n == 3 {
					panic("queda")
				}
				return nil
			})
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("a queda não aconteceu")
					}
				}()
				_ = WriteLeafMaterial(dir, key, cert, chain)
			}()
			renomear = os.Rename

			h.PolicyCA = func() []string { return []string{foraDoAr()} }
			err := h.ensureLeaf([]string{"loja.bl"}, dir, raizes)
			if n == 3 { // o conjunto novo ficou completo: é o da raiz preferida
				if err != nil {
					t.Fatal(err)
				}
				antes = map[string]string{LeafKeyName: string(key), LeafCertName: string(cert), ChainName: string(chain)}
			} else if !errors.Is(err, ErrCertificadoAtualValido) {
				t.Fatalf("err=%v", err)
			}
			depois := aoVivo(t, dir)
			mesmosArquivos(t, antes, depois)
		})
	}
}

// A renovação forçada não tira os arquivos do lugar enquanto espera a Administração: se o
// processo morrer nessa hora, o certificado continua lá.
func TestRenovacaoForcadaNaoMoveOsArquivosDuranteOPedido(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	dir := t.TempDir()
	gravaCadeia(t, dir, raiz, DefaultLeafTTL, "loja.bl")
	antes := aoVivo(t, dir)
	pedidos := 0
	falso := novoEmissorFalso(t, raiz)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pedidos++
		for nome, c := range antes {
			if b, err := os.ReadFile(filepath.Join(dir, nome)); err != nil || string(b) != c {
				t.Errorf("%s saiu do lugar durante o pedido", nome)
			}
		}
		falso.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	h.PolicyCA = func() []string { return []string{srv.URL} }

	if err := h.forceEnsureLeaf([]string{"loja.bl"}, dir, [][]byte{raiz.PEM}); err != nil {
		t.Fatal(err)
	}
	if pedidos != 1 {
		t.Fatalf("%d pedidos: a renovação forçada não pode reaproveitar o atual", pedidos)
	}
	if aoVivo(t, dir)[LeafKeyName] == antes[LeafKeyName] {
		t.Fatal("certificado não foi trocado")
	}
	if got := arquivos(t, dir); len(got) != 3 {
		t.Fatalf("sobraram arquivos: %d", len(got))
	}
}

// Emissor que ainda assina com a raiz antiga: nada é gravado.
func TestRecusaCadeiaDaRaizQueNaoEAPreferida(t *testing.T) {
	h := helperDeTeste(t)
	velha, nova := raizDeTeste(t), raizDeTeste(t)
	raizes := [][]byte{velha.PEM, nova.PEM}
	adm := novoEmissorFalso(t, emissaoDeTeste(t, velha))
	h.PolicyCA = func() []string { return []string{adm.URL} }

	vazio := t.TempDir()
	err := h.ensureLeaf([]string{"loja.bl"}, vazio, raizes)
	if err == nil || !strings.Contains(err.Error(), "raiz antiga") {
		t.Fatalf("err=%v", err)
	}
	if got := arquivos(t, vazio); len(got) != 0 {
		t.Fatalf("gravou %d arquivos", len(got))
	}

	// Certificado da raiz preferida dentro da janela de renovação não é substituído.
	dir := t.TempDir()
	gravaCadeia(t, dir, nova, time.Hour, "loja.bl")
	antes := arquivos(t, dir)
	for _, f := range []func([]string, string, [][]byte) error{h.ensureLeaf, h.forceEnsureLeaf} {
		if err := f([]string{"loja.bl"}, dir, raizes); !errors.Is(err, ErrCertificadoAtualValido) {
			t.Fatalf("err=%v", err)
		}
		mesmosArquivos(t, antes, arquivos(t, dir))
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(dir, ChainName), filepath.Join(dir, LeafKeyName)); err != nil {
		t.Fatal(err)
	}
}

// Conta sem sessão na partida: o certificado que ainda vale não pode dar lugar a um autoassinado.
// É o erro que diz isso a quem chama, nos dois fluxos.
func TestContaSemSessaoMantemCertificadoValido(t *testing.T) {
	raiz := raizDeTeste(t)
	raizes := [][]byte{raiz.PEM}
	semSessao := map[string]func(h *AgentHelper){
		"nenhum domínio da conta": func(h *AgentHelper) { h.FilterDomains = func([]string) []string { return nil } },
		"sem chave de conta": func(h *AgentHelper) {
			h.SignKey = func() (ed25519.PrivateKey, error) { return nil, errors.New("faça login") }
		},
	}
	for fluxo, urls := range map[string][]string{"com regras": {foraDoAr()}, "sem regras": nil} {
		for nome, desloga := range semSessao {
			t.Run(fluxo+", "+nome, func(t *testing.T) {
				h := helperDeTeste(t)
				h.PolicyCA = func() []string { return urls }
				desloga(h)
				dir := t.TempDir()
				gravaCadeia(t, dir, raiz, time.Hour, "loja.bl") // já na janela de renovação
				antes := arquivos(t, dir)
				if err := h.ensureLeaf([]string{"loja.bl"}, dir, raizes); !errors.Is(err, ErrCertificadoAtualValido) {
					t.Errorf("err=%v", err)
				}
				mesmosArquivos(t, antes, arquivos(t, dir))

				// Sem nada que sirva no disco, o erro não promete um certificado.
				if err := h.ensureLeaf([]string{"loja.bl"}, t.TempDir(), raizes); err == nil || errors.Is(err, ErrCertificadoAtualValido) {
					t.Errorf("sem certificado: err=%v", err)
				}
			})
		}
	}
}
