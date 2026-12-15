package store

import (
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
	if _, err := OpenBadger(dir); err == nil {
		t.Fatal("abriu um registro em uso")
	}
	lockWait = 20 * time.Second
	go func() { time.Sleep(time.Second); _ = old.Close() }()
	st, err := OpenBadger(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
}
