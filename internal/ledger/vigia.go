package ledger

import (
	"sync"

	"buscalogo-agent/internal/store"
)

// vigia anota o primeiro erro do banco. Ao aplicar um evento, a falha de gravação e a recusa da
// regra voltam as duas como erro; só com isto se sabe se o registro foi mesmo refeito.
type vigia struct {
	store.Store
	mu  sync.Mutex
	err error
}

func (v *vigia) anota(err error) error {
	if err != nil {
		v.mu.Lock()
		if v.err == nil {
			v.err = err
		}
		v.mu.Unlock()
	}
	return err
}

func (v *vigia) recomeca() {
	v.mu.Lock()
	v.err = nil
	v.mu.Unlock()
}

// confirma leva ao disco o que foi gravado e devolve o erro que tiver havido desde recomeca.
func (v *vigia) confirma() error {
	if s, ok := v.Store.(interface{ Sync() error }); ok {
		_ = v.anota(s.Sync())
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.err
}

func (v *vigia) HasEventHash(hash []byte) (bool, error) {
	ok, err := v.Store.HasEventHash(hash)
	return ok, v.anota(err)
}

func (v *vigia) GetState(domain string) (*store.DomainState, error) {
	st, err := v.Store.GetState(domain)
	return st, v.anota(err)
}

func (v *vigia) GetDNS(domain string) (*store.DNSRecord, error) {
	rec, err := v.Store.GetDNS(domain)
	return rec, v.anota(err)
}

func (v *vigia) PutEvent(domain string, nonce uint64, raw []byte) error {
	return v.anota(v.Store.PutEvent(domain, nonce, raw))
}

func (v *vigia) PutEventHash(hash []byte) error { return v.anota(v.Store.PutEventHash(hash)) }

func (v *vigia) PutRejected(hash []byte, reason string) error {
	return v.anota(v.Store.PutRejected(hash, reason))
}

func (v *vigia) PutState(domain string, st *store.DomainState) error {
	return v.anota(v.Store.PutState(domain, st))
}

func (v *vigia) PutDNS(domain string, rec *store.DNSRecord) error {
	return v.anota(v.Store.PutDNS(domain, rec))
}
