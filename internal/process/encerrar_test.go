//go:build unix

package process

import (
	"errors"
	"syscall"
	"testing"
	"time"

	"buscalogo-agent/internal/logx"
)

func filho(script string) *Managed {
	return New(Options{Name: "teste", Binary: "sh", Args: []string{"-c", script}, LogSource: "teste", LogBuf: logx.NewBuffer(16)})
}

func reabre(t *testing.T) {
	t.Cleanup(func() {
		vivosMu.Lock()
		encerrando = false
		vivosMu.Unlock()
	})
}

func TestNadaComecaDepoisDeEncerrar(t *testing.T) {
	reabre(t)
	Encerrar()
	if err := filho("sleep 30").Start(); !errors.Is(err, errEncerrando) {
		t.Errorf("veio %v", err)
	}
}

// Um neto que ficou com a saída aberta não segura a parada.
func TestNetoNaoSeguraAParada(t *testing.T) {
	m := filho("setsid sleep 20 & exec sleep 30")
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	inicio := time.Now()
	_ = m.Stop()
	if d := time.Since(inicio); d > 5*time.Second {
		t.Errorf("levou %s", d)
	}
}

func TestPararDuranteOInicio(t *testing.T) {
	comecou, segue := make(chan struct{}), make(chan struct{})
	m := filho("sleep 30")
	m.opts.PreStart = func() error { close(comecou); <-segue; return nil }
	fim := make(chan error, 1)
	go func() { fim <- m.Start() }()
	<-comecou
	parou := make(chan struct{})
	inicio := time.Now()
	go func() { _ = m.Stop(); close(parou) }()
	time.Sleep(100 * time.Millisecond)
	close(segue)
	<-parou
	if err := <-fim; !errors.Is(err, errParado) {
		t.Errorf("o início não percebeu a parada: %v", err)
	}
	if d := time.Since(inicio); d > 5*time.Second {
		t.Errorf("levou %s", d)
	}
	if st := m.Status(); st.PID != 0 {
		t.Errorf("sobrou um processo: %+v", st)
	}
}

func TestForcaFimMataQuemIgnoraOPedido(t *testing.T) {
	m := filho("trap '' TERM; while :; do sleep 1; done")
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	pid := m.Status().PID
	if ForcaFim() < 1 {
		t.Error("não achou o filho")
	}
	for range 50 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("o filho continua vivo")
}
