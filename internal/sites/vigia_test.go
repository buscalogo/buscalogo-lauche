package sites

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgendaDaConferencia(t *testing.T) {
	agora := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	a := novaAgenda(agora, 1)
	if a.vencida(agora, 1) {
		t.Fatal("a primeira conferência não é imediata: a partida acabou de olhar o certificado")
	}
	if !a.vencida(agora.Add(esperaMinima), 1) {
		t.Fatal("a primeira conferência deveria vir logo: a partida pode ter falhado")
	}
	if !a.vencida(agora, 2) {
		t.Fatal("regras novas pedem conferência na hora")
	}

	// Falhas: espera crescente, com teto.
	falha := errors.New("fora do ar")
	var anterior time.Duration
	for i := range 12 {
		espera := a.registra(agora, 2, falha)
		if espera < anterior || espera > esperaMaxima || (espera == anterior && espera != esperaMaxima) {
			t.Fatalf("falha %d: espera de %s depois de %s", i+1, espera, anterior)
		}
		if a.vencida(agora.Add(espera-time.Second), 2) || !a.vencida(agora.Add(espera), 2) {
			t.Fatalf("falha %d: agenda não respeita a espera de %s", i+1, espera)
		}
		anterior = espera
	}
	if anterior != esperaMaxima {
		t.Fatalf("a espera parou em %s", anterior)
	}
	// Regras novas não esperam o fim da espera, e recomeçam a contagem.
	if !a.vencida(agora, 3) {
		t.Fatal("regras novas durante a espera")
	}
	if got := a.registra(agora, 3, falha); got != esperaMinima {
		t.Fatalf("primeira falha com as regras novas: espera de %s", got)
	}
	// Sucesso: uma vez por dia.
	if got := a.registra(agora, 3, nil); got != 24*time.Hour {
		t.Fatalf("depois do sucesso: %s", got)
	}
	if got := a.registra(agora, 3, falha); got != esperaMinima {
		t.Fatalf("falha depois de um sucesso: %s", got)
	}
}

// passoCurto acelera o relógio da vigia no teste.
func passoCurto(t *testing.T) {
	t.Helper()
	antes := passoDaVigia
	passoDaVigia = 5 * time.Millisecond
	t.Cleanup(func() { passoDaVigia = antes })
}

func TestRegrasNovasTrocamOCertificadoNoAr(t *testing.T) {
	passoCurto(t)
	e := novoEmissorLocal(t)
	m := servidorDeTeste(t, e)
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	ate(t, "servidores no ar", m.noArTeste)
	antes, err := servido(m)
	if err != nil {
		t.Fatal(err)
	}
	var seq atomic.Uint64
	seq.Store(1)
	parar := m.WatchCert(seq.Load)
	defer parar()

	vezes := e.chamadas()
	time.Sleep(50 * time.Millisecond)
	if n := e.chamadas(); n != vezes {
		t.Fatalf("conferiu %d vezes sem as regras mudarem", n-vezes)
	}
	e.mu.Lock()
	e.trocar = true // o emissor passa a exigir outra cadeia, como na troca de raiz
	e.mu.Unlock()
	seq.Store(2)
	ate(t, "certificado novo no ar", func() bool {
		got, err := servido(m)
		return err == nil && !bytes.Equal(got, antes) && bytes.Equal(got, noDisco(t, m))
	})
}

// A partida falhou (conta sem sessão, emissor fora do ar) e o site ficou com o autoassinado: a
// conferência seguinte põe o certificado bom no ar sem reiniciar o programa.
func TestConferenciaSaiDoAutoassinado(t *testing.T) {
	e := novoEmissorLocal(t)
	e.erro = errors.New("emissor fora do ar")
	m := servidorDeTeste(t, e)
	if feita, _ := m.checkCert(); feita {
		t.Fatal("servidor parado: não há o que conferir")
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	ate(t, "servidores no ar", m.noArTeste)
	if _, _, _, modo := m.TLSStatus(); modo != "self_signed" {
		t.Fatalf("modo %q", modo)
	}
	antes, err := servido(m)
	if err != nil {
		t.Fatal(err)
	}
	if feita, err := m.checkCert(); !feita || err == nil {
		t.Fatalf("feita=%v err=%v", feita, err)
	}
	if got, err := servido(m); err != nil || !bytes.Equal(got, antes) {
		t.Fatalf("a falha mexeu no que está no ar (err=%v)", err)
	}
	e.mu.Lock()
	e.erro, e.trocar = nil, true
	e.mu.Unlock()
	if feita, err := m.checkCert(); !feita || err != nil {
		t.Fatalf("feita=%v err=%v", feita, err)
	}
	if got, err := servido(m); err != nil || !bytes.Equal(got, noDisco(t, m)) {
		t.Fatalf("certificado bom fora do ar (err=%v)", err)
	}
	if _, _, _, modo := m.TLSStatus(); modo != "ca" {
		t.Fatalf("modo %q", modo)
	}
}

func TestVigiaParaNoEncerramento(t *testing.T) {
	passoCurto(t)
	e := novoEmissorLocal(t)
	m := servidorDeTeste(t, e)
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	ate(t, "servidores no ar", m.noArTeste)
	var seq atomic.Uint64
	parar := m.WatchCert(func() uint64 { return seq.Add(1) }) // regras sempre novas
	vezes := e.chamadas()
	ate(t, "conferências", func() bool { return e.chamadas() > vezes+2 })
	parar()
	parar() // chamar de novo não trava
	vezes = e.chamadas()
	time.Sleep(50 * time.Millisecond)
	if n := e.chamadas(); n != vezes {
		t.Fatalf("%d conferências depois de parar", n-vezes)
	}
}
