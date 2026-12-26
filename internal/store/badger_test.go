package store

import (
	"bytes"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Um banco criado com as opções padrão (versões anteriores) precisa abrir no modo compacto
// sem perder eventos, e o modo compacto precisa ocupar pouco disco.
func TestBadgerCompact(t *testing.T) {
	raw := bytes.Repeat([]byte("x"), 900)
	put := func(st Store, from, to uint64) {
		t.Helper()
		for n := from; n < to; n++ {
			if err := st.PutEvent(fmt.Sprintf("site%d.bl", n), n, raw); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name  string
		first func(string) (Store, error)
	}{{"novo", OpenBadgerCompact}, {"migrado", OpenBadger}} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := c.first(dir)
			if err != nil {
				t.Fatal(err)
			}
			put(st, 0, 500)
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			st, err = OpenBadgerCompact(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			put(st, 500, 20000) // ~18 MB: força troca de tabela
			evs, err := st.ListAllEvents()
			if err != nil || len(evs) != 20000 {
				t.Fatalf("eventos: %d, err=%v", len(evs), err)
			}
			for _, ev := range evs {
				if !bytes.Equal(ev, raw) {
					t.Fatal("evento corrompido")
				}
			}
			if c.name == "novo" {
				var total int64
				_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
					if err == nil && !d.IsDir() {
						if i, err := d.Info(); err == nil {
							total += i.Size()
						}
					}
					return nil
				})
				if total > 100<<20 {
					t.Errorf("banco compacto ocupa %d MB", total>>20)
				}
			}
		})
	}
}

// Um pedido que ainda corre quando o programa fecha o registro recebe um erro, não um pânico.
func TestUsoDepoisDeFechado(t *testing.T) {
	st, err := OpenBadger(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				if _, err := st.ListDNS(); err != nil {
					return
				}
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := st.PutDNS("x.bl", &DNSRecord{}); err == nil {
		t.Error("gravou depois de fechado")
	}
	if err := st.Reset(); err == nil {
		t.Error("apagou depois de fechado")
	}
	if err := st.Close(); err != nil {
		t.Errorf("fechar de novo: %v", err)
	}
}
