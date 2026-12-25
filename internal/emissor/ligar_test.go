package emissor

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/store"
)

func key(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// falso imita os endereços do emissor que o programa usa. Ele só assina o que chega e guarda:
// as regras de quem pode registrar o quê são do servidor, que não faz parte deste repositório.
type falso struct {
	policy *ledger.Policy

	mu       sync.Mutex
	emitidos map[string]*ledger.DomainEvent
	ordem    []json.RawMessage
	desde    []string // o "desde" de cada leitura de emissões
}

func setup(t *testing.T) *falso {
	t.Helper()
	root, issuer := key(t), key(t)
	prev := ledger.PolicyRoots
	t.Cleanup(func() { ledger.PolicyRoots = prev })
	ledger.PolicyRoots = base64.StdEncoding.EncodeToString(root.Public().(ed25519.PublicKey))

	f := &falso{emitidos: map[string]*ledger.DomainEvent{}}
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/pedido", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ev, err := ledger.UnmarshalEvent(b)
		if err != nil || r.Header.Get("Content-Type") != "application/json" || ev.Type != ledger.TypeRegister ||
			ev.Grant != nil || ledger.ValidateBasic(ev, time.Now().UnixMilli()) != nil {
			t.Errorf("pedido mal formado (%v): %s", err, b)
			reply(w, http.StatusBadRequest, map[string]string{"erro": "pedido ilegível"})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if old := f.emitidos[ev.Domain]; old != nil {
			if !bytes.Equal(old.OwnerPubkey, ev.OwnerPubkey) {
				reply(w, http.StatusConflict, map[string]string{"erro": ev.Domain + " já tem dono"})
				return
			}
			reply(w, http.StatusOK, old)
			return
		}
		ev.Grant = ledger.NewGrant(issuer, ev, time.Now())
		raw, _ := ev.Marshal()
		f.emitidos[ev.Domain] = ev
		f.ordem = append(f.ordem, raw)
		reply(w, http.StatusOK, ev)
	})
	mux.HandleFunc("GET /api/eventos", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.desde = append(f.desde, r.URL.Query().Get("desde"))
		from, err := strconv.Atoi(r.URL.Query().Get("desde"))
		if err != nil || from < 0 || from > len(f.ordem) {
			from = len(f.ordem)
		}
		reply(w, http.StatusOK, append([]json.RawMessage{}, f.ordem[from:]...))
	})
	mux.HandleFunc("GET /api/dominio/{dominio}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		st := "livre"
		if f.emitidos[r.PathValue("dominio")] != nil {
			st = "registrado"
		}
		reply(w, http.StatusOK, map[string]string{"situacao": st})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	raw, err := ledger.SignPolicy(ledger.Policy{Seq: 1, Issuer: issuer.Public().(ed25519.PublicKey),
		IssuerURLs: []string{"http://127.0.0.1:1", ts.URL + "/"}}, root) // o primeiro está fora do ar
	if err != nil {
		t.Fatal(err)
	}
	if f.policy, err = ledger.OpenPolicy(raw); err != nil {
		t.Fatal(err)
	}
	return f
}

// node é um programa que segue a política e pede a autorização ao emissor.
func node(t *testing.T, p *ledger.Policy) (*ledger.Engine, store.Store) {
	t.Helper()
	st, err := store.Open("badger", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng := ledger.NewEngine(st, nil)
	if _, err := eng.OfferPolicy(p.Raw()); err != nil {
		t.Fatal(err)
	}
	eng.SetGranter(RequestGrant)
	return eng, st
}

func TestRegistroChegaDiretoDoEmissor(t *testing.T) {
	e := setup(t)
	a, _ := node(t, e.policy)
	ev, err := a.SignAndApply(key(t), ledger.TypeRegister, "novo.bl", ledger.Records{AAAA: []string{"200::7"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, st := node(t, e.policy)
	// Cópia que passou por um registry antigo: sem a autorização, é recusada.
	old := *ev
	old.Grant = nil
	raw, _ := old.Marshal()
	b.IngestHistoricalBatch([][]byte{raw})
	if d, _ := st.GetDNS("novo.bl"); d != nil {
		t.Fatal("aceitou registro sem autorização")
	}
	n, err := pull(b, 0)
	if d, _ := st.GetDNS("novo.bl"); err != nil || n != 1 || d == nil || d.AAAA[0] != "200::7" {
		t.Fatalf("n=%d err=%v dns=%+v", n, err, d)
	}
	if n, err = pull(b, n); n != 1 || err != nil {
		t.Fatalf("segunda leitura: %d %v", n, err)
	}
	if len(e.desde) != 2 || e.desde[0] != "0" || e.desde[1] != "1" {
		t.Errorf("posições pedidas: %q", e.desde)
	}
}

func TestPedidoEConsultaAoEmissor(t *testing.T) {
	e := setup(t)
	ana, _ := node(t, e.policy)
	beto, _ := node(t, e.policy)
	recs := ledger.Records{AAAA: []string{"200::a"}}
	anaKey := key(t)
	first, err := ana.SignAndApply(anaKey, ledger.TypeRegister, "padaria.bl", recs, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Beto ainda não sincronizou e tenta o mesmo nome: a recusa do emissor chega inteira.
	_, err = beto.SignAndApply(key(t), ledger.TypeRegister, "padaria.bl", recs, nil)
	var no *Refusal
	if !errors.As(err, &no) || no.Code != http.StatusConflict || no.Message != "padaria.bl já tem dono" {
		t.Errorf("segundo dono: %v", err)
	}
	// Ana reinstalou e perdeu o registro local: pedir de novo recupera o original.
	again, _ := node(t, e.policy)
	second, err := again.SignAndApply(anaKey, ledger.TypeRegister, "padaria.bl", ledger.Records{AAAA: []string{"200::b"}}, nil)
	if err != nil {
		t.Fatalf("pedir de novo o próprio nome: %v", err)
	}
	if second.Timestamp != first.Timestamp || second.Records.AAAA[0] != "200::a" {
		t.Errorf("não voltou o pedido original: %+v", second)
	}
	for nome, want := range map[string]string{"livre.bl": "livre", "padaria.bl": "registrado"} {
		if s, err := Lookup(e.policy, nome); s != want || err != nil {
			t.Errorf("%s: %q %v", nome, s, err)
		}
	}
}

func TestRespostaDeOutroPedidoEEmissorForaDoAr(t *testing.T) {
	other := &ledger.DomainEvent{Type: ledger.TypeRegister, Domain: "outro.bl"}
	if err := other.Sign(key(t)); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		other.Grant = ledger.NewGrant(key(t), other, time.Now())
		_ = json.NewEncoder(w).Encode(other)
	}))
	t.Cleanup(ts.Close)
	ev := &ledger.DomainEvent{Type: ledger.TypeRegister, Domain: "meu.bl"}
	if err := ev.Sign(key(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := RequestGrant(&ledger.Policy{IssuerURLs: []string{ts.URL}}, ev); err == nil || ev.Domain != "meu.bl" {
		t.Errorf("aceitou a resposta de outro pedido: %v", err)
	}
	_, err := RequestGrant(&ledger.Policy{IssuerURLs: []string{"http://127.0.0.1:1"}}, ev)
	var no *Refusal
	if err == nil || errors.As(err, &no) || errors.Unwrap(err) == nil ||
		err.Error() != "o registro de domínios está fora do ar; tente mais tarde" {
		t.Errorf("emissor fora do ar: %v", err)
	}
}
