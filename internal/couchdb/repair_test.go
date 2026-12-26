package couchdb

import (
	"errors"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
)

func TestUmReparoPorVez(t *testing.T) {
	s := New(config.Default(), logx.NewBuffer(8))
	s.reparoMu.Lock() // sem isto o reparo pararia processos de verdade
	if err := s.RepairAndStart(); !errors.Is(err, ErrReparando) {
		t.Error(err)
	}
}
