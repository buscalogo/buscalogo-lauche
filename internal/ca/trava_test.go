package ca

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Pedidos simultâneos (partida, mudança de site, conferência diária) não podem se misturar no
// disco: um de cada vez, e no fim a chave combina com a cadeia.
func TestPedidosSimultaneosNaoSeMisturam(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	falso := novoEmissorFalso(t, raiz)
	var dentro, maximo atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := dentro.Add(1); n > maximo.Load() {
			maximo.Store(n)
		}
		defer dentro.Add(-1)
		time.Sleep(5 * time.Millisecond)
		falso.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	h.PolicyCA = func() []string { return []string{srv.URL} }
	dir := t.TempDir()
	raizes := [][]byte{raiz.PEM}

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			pede := h.forceEnsureLeaf
			if i%3 == 0 {
				pede = h.ensureLeaf
			}
			if err := pede([]string{"loja.bl"}, dir, raizes); err != nil {
				t.Errorf("pedido %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if n := maximo.Load(); n != 1 {
		t.Errorf("%d pedidos ao mesmo tempo, esperava um de cada vez", n)
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(dir, ChainName), filepath.Join(dir, LeafKeyName)); err != nil {
		t.Errorf("chave e cadeia trocadas no disco: %v", err)
	}
	if got := arquivos(t, dir); len(got) != 3 {
		t.Errorf("%d arquivos no disco, esperava 3", len(got))
	}
}
