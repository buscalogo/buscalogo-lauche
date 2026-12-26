package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dgraph-io/badger/v4"
)

// ErrInUse diz que outro programa não soltou o registro de domínios a tempo.
var ErrInUse = errors.New("registro de domínios em uso por outro programa")

// lockWait é quanto esperar o programa anterior terminar.
var lockWait = 90 * time.Second

// badgerStore conta com mu para fechar só quando ninguém está lendo ou gravando: o Badger entra
// em pânico se for fechado no meio de uma leitura.
type badgerStore struct {
	db      *badger.DB
	mu      sync.RWMutex
	fechado bool
}

func (s *badgerStore) usa(fn func() error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.fechado {
		return badger.ErrDBClosed
	}
	return fn()
}

func (s *badgerStore) view(fn func(*badger.Txn) error) error {
	return s.usa(func() error { return s.db.View(fn) })
}

func (s *badgerStore) update(fn func(*badger.Txn) error) error {
	return s.usa(func() error { return s.db.Update(fn) })
}

// OpenBadger abre (ou cria) o registro em path.
func OpenBadger(path string) (Store, error) {
	return openBadger(badger.DefaultOptions(path))
}

// OpenBadgerCompact abre o registro para quem só consulta a rede. O padrão do Badger reserva
// um arquivo de 2 GB (no NTFS, espaço de verdade) e 64 MB de memória por tabela; o ledger
// inteiro cabe em poucos MB.
func OpenBadgerCompact(path string) (Store, error) {
	return openBadger(badger.DefaultOptions(path).
		WithValueLogFileSize(8 << 20).
		WithMemTableSize(4 << 20).
		WithValueThreshold(64 << 10).
		WithNumMemtables(2).
		WithBlockCacheSize(4 << 20).
		WithIndexCacheSize(2 << 20).
		WithNumCompactors(2))
}

func openBadger(opts badger.Options) (Store, error) {
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return nil, err
	}
	opts = opts.WithLogger(nil)
	db, err := badger.Open(opts)
	// Ao atualizar ou reabrir, o programa anterior pode levar quase um minuto para soltar o
	// registro. Desistir deixaria este rodando sem domínios até o próximo reinício.
	for end := time.Now().Add(lockWait); err != nil && strings.Contains(err.Error(), "directory lock") && time.Now().Before(end); {
		time.Sleep(500 * time.Millisecond)
		db, err = badger.Open(opts)
	}
	if err != nil && strings.Contains(err.Error(), "directory lock") {
		return nil, fmt.Errorf("%w: %v", ErrInUse, err)
	}
	if err != nil {
		return nil, err
	}
	return &badgerStore{db: db}, nil
}

// Sync leva ao disco o que já foi gravado; sem isto, uma queda de energia pode desfazer o final.
func (s *badgerStore) Sync() error { return s.usa(s.db.Sync) }

func (s *badgerStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fechado {
		return nil
	}
	s.fechado = true
	return s.db.Close()
}

func (s *badgerStore) PutEvent(domain string, nonce uint64, raw []byte) error {
	return s.update(func(txn *badger.Txn) error {
		return txn.Set([]byte(eventKey(domain, nonce)), raw)
	})
}

func (s *badgerStore) GetEvent(domain string, nonce uint64) ([]byte, error) {
	var out []byte
	err := s.view(func(txn *badger.Txn) error {
		item, err := txn.Get([]byte(eventKey(domain, nonce)))
		if err == badger.ErrKeyNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		return item.Value(func(v []byte) error {
			out = append([]byte(nil), v...)
			return nil
		})
	})
	return out, err
}

func (s *badgerStore) HasEventHash(hash []byte) (bool, error) {
	hex := fmt.Sprintf("%x", hash)
	found := false
	err := s.view(func(txn *badger.Txn) error {
		_, err := txn.Get([]byte(hashKey(hex)))
		if err == badger.ErrKeyNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	return found, err
}

func (s *badgerStore) PutEventHash(hash []byte) error {
	hex := fmt.Sprintf("%x", hash)
	return s.update(func(txn *badger.Txn) error {
		return txn.Set([]byte(hashKey(hex)), []byte{1})
	})
}

func (s *badgerStore) PutRejected(hash []byte, reason string) error {
	hex := fmt.Sprintf("%x", hash)
	return s.update(func(txn *badger.Txn) error {
		return txn.Set([]byte(rejectedKey(hex)), []byte(reason))
	})
}

func (s *badgerStore) GetDNS(domain string) (*DNSRecord, error) {
	var rec *DNSRecord
	err := s.view(func(txn *badger.Txn) error {
		item, err := txn.Get([]byte(dnsKey(domain)))
		if err == badger.ErrKeyNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		return item.Value(func(v []byte) error {
			var r DNSRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			rec = &r
			return nil
		})
	})
	return rec, err
}

func (s *badgerStore) PutDNS(domain string, rec *DNSRecord) error {
	if rec == nil {
		return fmt.Errorf("dns record nil")
	}
	rec.Domain = domain
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.update(func(txn *badger.Txn) error {
		return txn.Set([]byte(dnsKey(domain)), raw)
	})
}

func (s *badgerStore) DeleteDNS(domain string) error {
	return s.update(func(txn *badger.Txn) error {
		return txn.Delete([]byte(dnsKey(domain)))
	})
}

func (s *badgerStore) ListDNS() ([]*DNSRecord, error) {
	var out []*DNSRecord
	err := s.view(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.DefaultIteratorOptions)
		defer it.Close()
		prefix := []byte("dns/")
		for it.Seek(prefix); it.ValidForPrefix(prefix); it.Next() {
			item := it.Item()
			err := item.Value(func(v []byte) error {
				var r DNSRecord
				if err := json.Unmarshal(v, &r); err != nil {
					return err
				}
				out = append(out, &r)
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func (s *badgerStore) GetState(domain string) (*DomainState, error) {
	var st *DomainState
	err := s.view(func(txn *badger.Txn) error {
		item, err := txn.Get([]byte(stateKey(domain)))
		if err == badger.ErrKeyNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		return item.Value(func(v []byte) error {
			var x DomainState
			if err := json.Unmarshal(v, &x); err != nil {
				return err
			}
			st = &x
			return nil
		})
	})
	return st, err
}

func (s *badgerStore) PutState(domain string, st *DomainState) error {
	if st == nil {
		return fmt.Errorf("state nil")
	}
	st.Domain = domain
	if st.UpdatedAt == 0 {
		st.UpdatedAt = time.Now().UnixMilli()
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.update(func(txn *badger.Txn) error {
		return txn.Set([]byte(stateKey(domain)), raw)
	})
}

func (s *badgerStore) DeleteState(domain string) error {
	return s.update(func(txn *badger.Txn) error {
		return txn.Delete([]byte(stateKey(domain)))
	})
}

func (s *badgerStore) Reset() error {
	return s.usa(func() error {
		return s.db.DropPrefix([]byte("events/"), []byte("state/"), []byte("dns/"), []byte("meta/"))
	})
}

func (s *badgerStore) ListAllEvents() ([][]byte, error) {
	var out [][]byte
	err := s.view(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.DefaultIteratorOptions)
		defer it.Close()
		prefix := []byte("events/")
		for it.Seek(prefix); it.ValidForPrefix(prefix); it.Next() {
			item := it.Item()
			err := item.Value(func(v []byte) error {
				out = append(out, append([]byte(nil), v...))
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func (s *badgerStore) WriteHostsFile() (string, error) {
	recs, err := s.ListDNS()
	if err != nil {
		return "", err
	}
	return writeHosts(recs)
}
