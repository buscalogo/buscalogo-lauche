package p2pdomain

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
)

// Encerrar logo depois de iniciar: as rotinas ainda estão no meio do caminho quando o Stop zera
// os campos do serviço. Um panic numa delas derruba o programa antes de o livro de domínios ser
// fechado e de o Yggdrasil parar.
func TestEncerrarNaoDerrubaAsRotinas(t *testing.T) {
	for range 100 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		s := &Service{cancel: cancel, discLn: ln}
		fim := make(chan struct{})
		go func() { defer close(fim); s.serveDiscovery(ctx, ln) }()
		if err := s.Stop(); err != nil {
			t.Fatal(err)
		}
		espera(t, fim)
	}
}

func TestEncerrarNaoDerrubaALeituraDoGossip(t *testing.T) {
	for range 20 {
		h, err := libp2p.New(libp2p.NoListenAddrs, libp2p.DisableRelay())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		ps, err := pubsub.NewGossipSub(ctx, h)
		if err != nil {
			t.Fatal(err)
		}
		topico, err := ps.Join("teste")
		if err != nil {
			t.Fatal(err)
		}
		sub, err := topico.Subscribe()
		if err != nil {
			t.Fatal(err)
		}
		s := &Service{cancel: cancel, host: h, ps: ps, t: topico, sub: sub}
		fim := make(chan struct{})
		go func() { defer close(fim); s.loop(ctx, sub, h.ID()) }()
		if err := s.Stop(); err != nil {
			t.Fatal(err)
		}
		espera(t, fim)
	}
}

func espera(t *testing.T, fim <-chan struct{}) {
	t.Helper()
	select {
	case <-fim:
	case <-time.After(5 * time.Second):
		t.Fatal("a rotina não terminou depois do encerramento")
	}
}
