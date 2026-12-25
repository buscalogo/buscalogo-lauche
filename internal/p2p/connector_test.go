package p2p

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/scraper"
)

type fakeStore struct{ scraper.ScrapeStore }

func TestEsperaEntreTentativas(t *testing.T) {
	for n, want := range map[int]time.Duration{1: 5 * time.Second, 2: 10 * time.Second, 4: 40 * time.Second, 5: time.Minute, 5000: time.Minute} {
		if got := reconnectDelay(n); got != want {
			t.Errorf("tentativa %d: %s, quero %s", n, got, want)
		}
	}
}

// O servidor cai, recusa bem mais de 5 tentativas e volta: o Agent precisa voltar sozinho.
func TestReconectaDepoisDeQuedaLonga(t *testing.T) {
	base, limit := reconnectBaseDelay, reconnectMaxDelay
	reconnectBaseDelay, reconnectMaxDelay = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { reconnectBaseDelay, reconnectMaxDelay = base, limit })

	const refused = 12
	var calls atomic.Int32
	back := make(chan struct{})
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n > 1 && n <= 1+refused {
			http.Error(w, "fora do ar", http.StatusBadGateway)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_, _, _ = ws.ReadMessage() // PEER_CONNECT
		if n == 1 {
			return // queda
		}
		if n == 2+refused {
			close(back)
			_, _, _ = ws.ReadMessage() // mantém a conexão aberta até o Agent parar
		}
	}))
	defer srv.Close()

	cfg := &config.Config{}
	cfg.P2P.SignalingURLs = []string{"ws" + strings.TrimPrefix(srv.URL, "http")}
	c := New(cfg, fakeStore{}, logx.NewBuffer(50))
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		begin := time.Now()
		_ = c.Stop()
		if d := time.Since(begin); d > 3*time.Second {
			t.Errorf("parar demorou %s", d)
		}
	}()
	select {
	case <-back:
	case <-time.After(10 * time.Second):
		t.Fatalf("não voltou; %d conexões tentadas", calls.Load())
	}
}
