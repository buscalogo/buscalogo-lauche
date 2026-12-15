package emissor

import (
	"testing"

	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/store"
)

func TestRegistroChegaDiretoDoEmissor(t *testing.T) {
	e := setup(t)
	node := func() (*ledger.Engine, store.Store) {
		st, err := store.Open("badger", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		eng := ledger.NewEngine(st, nil)
		if _, err := eng.OfferPolicy(e.policy.Raw()); err != nil {
			t.Fatal(err)
		}
		eng.SetGranter(RequestGrant)
		return eng, st
	}
	a, _ := node()
	ev, err := a.SignAndApply(key(t), ledger.TypeRegister, "novo.bl", ledger.Records{AAAA: []string{"200::7"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, st := node()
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
}
