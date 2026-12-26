package store

import (
	"errors"
	"testing"
	"time"
)

func TestEsperaOProgramaAnterior(t *testing.T) {
	dir, prev := t.TempDir(), lockWait
	defer func() { lockWait = prev }()
	old, err := OpenBadger(dir)
	if err != nil {
		t.Fatal(err)
	}
	lockWait = 0
	// É por este erro que o programa sabe que há outro com o registro aberto.
	if _, err := OpenBadger(dir); !errors.Is(err, ErrInUse) {
		t.Fatalf("registro em uso: %v", err)
	}
	lockWait = 20 * time.Second
	go func() { time.Sleep(time.Second); _ = old.Close() }()
	st, err := OpenBadger(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
}
