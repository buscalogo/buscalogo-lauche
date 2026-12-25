package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/store"
)

// lento demora a gravar cada evento, para a parada chegar no meio da reconstrução.
type lento struct {
	store.Store
	gravou chan struct{}
}

func (l *lento) PutEvent(domain string, nonce uint64, raw []byte) error {
	select {
	case l.gravou <- struct{}{}:
	default:
	}
	time.Sleep(100 * time.Millisecond)
	return l.Store.PutEvent(domain, nonce, raw)
}

func TestPararEsperaAReconstrucaoDoRegistro(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BUSCALOGO_HOME", home)
	_, raiz, _ := ed25519.GenerateKey(nil)
	_, dono, _ := ed25519.GenerateKey(nil)
	antes := ledger.PolicyRoots
	t.Cleanup(func() { ledger.PolicyRoots = antes })
	ledger.PolicyRoots = base64.StdEncoding.EncodeToString(raiz.Public().(ed25519.PublicKey))

	const dominios = 8
	dir := t.TempDir()
	st, err := store.OpenBadger(dir)
	if err != nil {
		t.Fatal(err)
	}
	regras := ledger.Policy{Seq: 1 << 40, Issuer: raiz.Public().(ed25519.PublicKey), IssuerURLs: []string{"http://127.0.0.1:1"}, Accepted: map[string][]byte{}}
	semRegras := ledger.NewEngine(st, nil)
	for i := range dominios {
		ev := &ledger.DomainEvent{Type: ledger.TypeRegister, Domain: fmt.Sprintf("d%d.bl", i), Records: ledger.Records{AAAA: []string{"200::1"}}, Timestamp: time.Now().UnixMilli()}
		if err := ev.Sign(dono); err != nil {
			t.Fatal(err)
		}
		b, _ := ev.Marshal()
		if err := semRegras.IngestHistorical(b); err != nil {
			t.Fatal(err)
		}
		regras.Accepted[ev.Domain] = ev.RequestHash()
	}
	assinada, err := ledger.SignPolicy(regras, raiz)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "data", "politica-dominios.json"), assinada, 0o600); err != nil {
		t.Fatal(err)
	}

	p := novaParada(logx.NewBuffer(16))
	l := &lento{st, make(chan struct{}, 1)}
	go ligaRegistro(l, logx.NewBuffer(16), p, nil)
	<-l.gravou
	p.para()
	if pend := p.pendentes(); len(pend) > 0 {
		t.Fatalf("pendentes: %v", pend)
	}
	st, err = store.OpenBadger(dir) // só abre se a parada fechou o registro
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if evs, err := st.ListAllEvents(); err != nil || len(evs) != dominios {
		t.Errorf("%d eventos de %d, %v", len(evs), dominios, err)
	}
	if l, _ := filepath.Glob(filepath.Join(home, "data", "registro-em-reconstrucao*")); len(l) > 0 {
		t.Error("a parada não esperou a reconstrução terminar")
	}
}
