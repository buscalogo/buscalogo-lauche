package ca

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// A Administração reiniciou entre dois pedidos: a conexão antiga recebe um reset. O segundo
// pedido não pode depender dela.
func TestPedidoNaoReaproveitaConexaoAntiga(t *testing.T) {
	raiz := raizDeTeste(t)
	falso := novoEmissorFalso(t, raiz)
	var mu sync.Mutex
	usadas := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		repetida := usadas[r.RemoteAddr]
		usadas[r.RemoteAddr] = true
		mu.Unlock()
		if repetida {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.(*net.TCPConn).SetLinger(0) // fecha com RST, como um processo que morreu
			_ = conn.Close()
			return
		}
		falso.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	priv, err := helperDeTeste(t).SignKey()
	if err != nil {
		t.Fatal(err)
	}
	_, csr, err := GenerateLeafKeyAndCSR([]string{"loja.bl"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		cli := &Client{BaseURL: srv.URL}
		if _, err := cli.Issue(priv, []string{"loja.bl"}, csr); err != nil {
			t.Fatalf("pedido %d: %v", i+1, err)
		}
		if _, err := cli.ProbeStatus(); err != nil {
			t.Fatalf("consulta %d: %v", i+1, err)
		}
	}
}
