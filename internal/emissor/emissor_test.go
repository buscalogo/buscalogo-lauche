package emissor

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func pubHex(k ed25519.PrivateKey) string { return hex.EncodeToString(k.Public().(ed25519.PublicKey)) }

func request(t *testing.T, owner ed25519.PrivateKey, domain string) *ledger.DomainEvent {
	t.Helper()
	ev := &ledger.DomainEvent{Type: ledger.TypeRegister, Domain: domain, Records: ledger.Records{AAAA: []string{"200::1"}}}
	if err := ev.Sign(owner); err != nil {
		t.Fatal(err)
	}
	return ev
}

type env struct {
	dir    string
	key    ed25519.PrivateKey
	policy *ledger.Policy
	old    *ledger.DomainEvent
	srv    *Server
	url    string
}

func setup(t *testing.T) *env {
	t.Helper()
	root := key(t)
	prev := ledger.PolicyRoots
	t.Cleanup(func() { ledger.PolicyRoots = prev })
	ledger.PolicyRoots = base64.StdEncoding.EncodeToString(root.Public().(ed25519.PublicKey))

	e := &env{dir: t.TempDir(), key: key(t), old: request(t, key(t), "antigo.bl")}
	var h http.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(ts.Close)
	e.url = ts.URL
	raw, err := ledger.SignPolicy(ledger.Policy{Seq: 1, Issuer: e.key.Public().(ed25519.PublicKey),
		IssuerURLs: []string{"http://127.0.0.1:1", ts.URL}, // o primeiro está fora do ar
		Accepted:   map[string][]byte{"antigo.bl": e.old.RequestHash()}}, root)
	if err != nil {
		t.Fatal(err)
	}
	if e.policy, err = ledger.OpenPolicy(raw); err != nil {
		t.Fatal(err)
	}
	if e.srv, err = Open(e.dir, e.key, e.policy); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.srv.Close() })
	h = e.srv.Handler()
	return e
}

func refused(err error, code int) bool {
	var r *Refusal
	return errors.As(err, &r) && r.Code == code
}

func TestRegistroDePontaAPonta(t *testing.T) {
	e := setup(t)
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	newNode := func() *ledger.Engine {
		st, err := store.Open("badger", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		eng := ledger.NewEngine(st, nil)
		if _, err := eng.OfferPolicy(e.policy.Raw()); err != nil {
			t.Fatal(err)
		}
		eng.SetGranter(RequestGrant)
		return eng
	}
	ana, beto := newNode(), newNode()
	recs := ledger.Records{AAAA: []string{"200::a"}}
	anaKey := key(t)
	if _, err := ana.SignAndApply(anaKey, ledger.TypeRegister, "padaria.bl", recs, nil); err != nil {
		t.Fatal(err)
	}
	// Beto ainda não sincronizou e tenta o mesmo nome: o emissor recusa.
	if _, err := beto.SignAndApply(key(t), ledger.TypeRegister, "padaria.bl", recs, nil); !refused(err, http.StatusConflict) {
		t.Errorf("segundo dono: %v", err)
	}
	if _, err := beto.SignAndApply(key(t), ledger.TypeRegister, "antigo.bl", recs, nil); !refused(err, http.StatusConflict) {
		t.Errorf("nome da lista: %v", err)
	}
	evs, _ := ana.ExportAllEvents()
	if n, _, _, errs := beto.IngestHistoricalBatch(evs); n != 1 {
		t.Fatal(n, errs)
	}
	if d, _ := beto.Store().GetDNS("padaria.bl"); d == nil || d.AAAA[0] != "200::a" {
		t.Error("o registro não chegou ao outro nó")
	}
	// Ana reinstalou e perdeu o registro local: pedir de novo recupera o original.
	if _, err := newNode().SignAndApply(anaKey, ledger.TypeRegister, "padaria.bl", recs, nil); err != nil {
		t.Errorf("pedir de novo o próprio nome: %v", err)
	}
	if n := len(e.srv.Events(0)); n != 1 {
		t.Errorf("emitidos = %d", n)
	}
	if s, err := Lookup(e.policy, "livre.bl"); s != "livre" || err != nil {
		t.Error(s, err)
	}
}

func TestRecusas(t *testing.T) {
	e := setup(t)
	owner := key(t)
	mod := func(fn func(*ledger.DomainEvent)) *ledger.DomainEvent {
		ev := &ledger.DomainEvent{Type: ledger.TypeRegister, Domain: "nome.bl", Records: ledger.Records{AAAA: []string{"200::1"}}}
		fn(ev)
		_ = ev.Sign(owner)
		return ev
	}
	tampered := request(t, owner, "nome.bl")
	tampered.Records.AAAA = []string{"200::bad"}
	cases := map[string]struct {
		ev   *ledger.DomainEvent
		code int
	}{
		"alterado depois de assinado": {tampered, 400},
		"data falsa":                  {mod(func(ev *ledger.DomainEvent) { ev.Timestamp = time.Now().Add(-time.Hour).UnixMilli() }), 400},
		"endereço da rede local":      {mod(func(ev *ledger.DomainEvent) { ev.Records.AAAA = []string{"fd00::1"} }), 400},
		"endereço da internet":        {mod(func(ev *ledger.DomainEvent) { ev.Records.AAAA = []string{"2001:4860::8888"} }), 400},
		"ipv4":                        {mod(func(ev *ledger.DomainEvent) { ev.Records.A = []string{"10.0.0.1"} }), 400},
		"sem endereço":                {mod(func(ev *ledger.DomainEvent) { ev.Records.AAAA = nil }), 400},
		"nome inválido":               {mod(func(ev *ledger.DomainEvent) { ev.Domain = "a_b.bl" }), 400},
		"outra terminação":            {mod(func(ev *ledger.DomainEvent) { ev.Domain = "nome.com" }), 400},
		"mudança de endereço":         {mod(func(ev *ledger.DomainEvent) { ev.Type = ledger.TypeUpdate }), 400},
		"reservado":                   {mod(func(ev *ledger.DomainEvent) { ev.Domain = "itau.lo" }), 403},
	}
	for name, c := range cases {
		if _, err := e.srv.Issue(c.ev); !refused(err, c.code) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "pendentes.txt")); !strings.Contains(string(b), "itau.lo "+pubHex(owner)) {
		t.Errorf("pedido reservado não anotado: %q", b)
	}

	// Liberado só para a chave indicada, sem reiniciar.
	r, _ := LoadRules(e.dir)
	r.Released["itau.lo"] = pubHex(owner)
	_ = r.Save(e.dir)
	if _, err := e.srv.Issue(request(t, key(t), "itau.lo")); !refused(err, 403) {
		t.Errorf("liberado para outra chave: %v", err)
	}
	if _, err := e.srv.Issue(request(t, owner, "itau.lo")); err != nil {
		t.Error(err)
	}
	for i := 1; i < DefaultLimit; i++ {
		if _, err := e.srv.Issue(request(t, owner, fmt.Sprintf("site%d.bl", i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.srv.Issue(request(t, owner, "demais.bl")); !refused(err, 403) {
		t.Errorf("acima do limite: %v", err)
	}
	// O limite também vale depois de reiniciar, e uma linha cortada não impede o início.
	_, _ = e.srv.file.WriteString(`{"type":1,"dom`)
	_ = e.srv.Close()
	s2, err := Open(e.dir, e.key, e.policy)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.Issue(request(t, owner, "demais.bl")); !refused(err, 403) || len(s2.Events(0)) != DefaultLimit {
		t.Errorf("após reiniciar: %v, %d emitidos", err, len(s2.Events(0)))
	}
	if _, err := s2.Issue(request(t, key(t), "depois.bl")); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "eventos.jsonl")); bytes.Count(b, []byte("\n")) != DefaultLimit+1 {
		t.Errorf("arquivo de eventos inconsistente")
	}
	if _, err := Open(t.TempDir(), key(t), e.policy); err == nil {
		t.Error("iniciou com chave não autorizada pela política")
	}
}
