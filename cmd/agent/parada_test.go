package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"buscalogo-agent/internal/api"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/process"
	"buscalogo-agent/internal/singleinstance"
)

func TestParadaTemPrazo(t *testing.T) {
	p := novaParada(logx.NewBuffer(16))
	p.prazo = 300 * time.Millisecond
	fechou := make(chan string, 3)
	p.aoParar("bom", func() { fechou <- "bom" })
	p.aoParar("travado", func() { select {} })
	inicio := time.Now()
	p.para()
	if d := time.Since(inicio); d < p.prazo || d > 3*time.Second {
		t.Errorf("levou %s", d)
	}
	if n := <-fechou; n != "bom" {
		t.Error(n)
	}
	if l := p.pendentes(); !slices.Equal(l, []string{"travado"}) {
		t.Errorf("pendentes: %v", l)
	}
	// Um serviço que só começou depois do pedido também é fechado.
	p.aoParar("atrasado", func() { fechou <- "atrasado" })
	select {
	case n := <-fechou:
		if n != "atrasado" {
			t.Error(n)
		}
	case <-time.After(3 * time.Second):
		t.Error("o serviço atrasado ficou aberto")
	}
}

func TestParadaNaoEsperaSemMotivo(t *testing.T) {
	p := novaParada(logx.NewBuffer(16))
	for range 20 {
		p.aoParar("x", func() { time.Sleep(20 * time.Millisecond) })
	}
	inicio := time.Now()
	p.para()
	if d := time.Since(inicio); d > 2*time.Second || len(p.pendentes()) != 0 {
		t.Errorf("levou %s, faltando %v", d, p.pendentes())
	}
}

// portaLivre reserva um endereço local só para o teste.
func portaLivre(t *testing.T) (*config.Config, string) {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.API.Listen = ln.Addr().String()
	_ = ln.Close()
	return cfg, os.Getenv("BUSCALOGO_HOME")
}

func buscaLogoEm(t *testing.T, ln net.Listener) {
	t.Helper()
	s := &httptest.Server{Listener: ln, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.1.33","commit":"x","channel":"stable"}`))
	})}}
	s.Start()
	t.Cleanup(s.Close)
}

func TestSegundaCopiaERecusada(t *testing.T) {
	cfg, home := portaLivre(t)
	buf, nunca := logx.NewBuffer(16), make(chan struct{})
	solta, err := singleinstance.Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := api.Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	buscaLogoEm(t, ln)
	inicio := time.Now()
	if _, err := ocupa(home, cfg, buf, false, nunca); err == nil || !strings.Contains(err.Error(), "já está aberto") {
		t.Errorf("mesma pasta: %v", err)
	}
	// Versões até a 0.1.33 não usam a trava: a porta denuncia.
	solta()
	if _, err := ocupa(home, cfg, buf, false, nunca); err == nil || !strings.Contains(err.Error(), "já está aberto") {
		t.Errorf("versão antiga: %v", err)
	}
	soltaTrava()
	if d := time.Since(inicio); d > 5*time.Second {
		t.Errorf("a recusa levou %s", d)
	}
}

func TestEsperaACopiaQueEstaSaindo(t *testing.T) {
	cfg, home := portaLivre(t)
	solta, err := singleinstance.Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(700*time.Millisecond, solta)
	ln, err := ocupa(home, cfg, logx.NewBuffer(16), false, make(chan struct{}))
	if err != nil || ln == nil {
		t.Fatalf("%v %v", ln, err)
	}
	_ = ln.Close()
	// Com a trava nas mãos, uma terceira cópia não entra; e a espera obedece ao pedido de parada.
	if _, err := singleinstance.Lock(home); !errors.Is(err, singleinstance.ErrInUse) {
		t.Errorf("trava: %v", err)
	}
	stop := make(chan struct{})
	close(stop)
	if _, err := ocupa(home, cfg, logx.NewBuffer(16), false, stop); !errors.Is(err, errParadaPedida) {
		t.Errorf("parada durante a espera: %v", err)
	}
	soltaTrava()
}

// O registro ao vivo do painel não pode segurar a parada da API.
func TestAPIFechaComOPainelAberto(t *testing.T) {
	cfg, _ := portaLivre(t)
	s := api.New(cfg, logx.NewBuffer(16), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	ln, err := api.Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.SetListener(ln)
	go func() { _ = s.ListenAndServe() }()
	r, err := http.Get("http://" + cfg.API.Listen + "/api/logs/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	inicio := time.Now()
	if err := s.Shutdown(ctx); err != nil {
		t.Error(err)
	}
	if d := time.Since(inicio); d > 3*time.Second {
		t.Errorf("levou %s", d)
	}
}

// O registro só fecha depois da API e dos sites, que ainda podem estar atendendo.
func TestRegistroFechaPorUltimo(t *testing.T) {
	p := novaParada(logx.NewBuffer(16))
	var ordem []string
	p.porUltimo("registro", func() { ordem = append(ordem, "registro") })
	p.aoParar("API", func() { time.Sleep(200 * time.Millisecond); ordem = append(ordem, "API") })
	p.para()
	if fmt.Sprint(ordem) != "[API registro]" {
		t.Error(ordem)
	}
	// Um serviço travado não impede que ele seja fechado.
	p = novaParada(logx.NewBuffer(16))
	p.prazo = time.Second
	fechou := make(chan struct{})
	p.porUltimo("registro", func() { close(fechou) })
	p.aoParar("travado", func() { select {} })
	p.para()
	select {
	case <-fechou:
	default:
		t.Error("o registro ficou aberto")
	}
}

// Depois do pedido de parada nenhum programa filho começa: um que reiniciasse sozinho ficaria
// para trás. A trava vale para o processo inteiro, então o teste roda em outro.
func TestPararImpedeNovosFilhos(t *testing.T) {
	if os.Getenv("TESTE_PARADA_FILHO") == "" {
		c := exec.Command(os.Args[0], "-test.run=^TestPararImpedeNovosFilhos$")
		c.Env = append(os.Environ(), "TESTE_PARADA_FILHO=1")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	filho := func() *process.Managed {
		return process.New(process.Options{Name: "teste", Binary: os.Args[0], Args: []string{"-test.run=^$"}, LogSource: "teste", LogBuf: logx.NewBuffer(16)})
	}
	antes := filho()
	if err := antes.Start(); err != nil {
		t.Fatalf("antes da parada: %v", err)
	}
	_ = antes.Stop()
	p := novaParada(logx.NewBuffer(16))
	p.aoParar("durante", func() {
		if err := filho().Start(); err == nil {
			t.Error("um filho começou no meio da parada")
		}
	})
	p.para()
}
