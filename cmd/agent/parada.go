package main

import (
	"log"
	"strings"
	"sync"
	"time"

	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/process"
)

// prazoDeParada é o limite entre o pedido de parada e a saída do programa. As paradas correm ao
// mesmo tempo e cada uma tem o próprio limite, menor; este só vale se alguma travar.
const prazoDeParada = 10 * time.Second

// reservaFinal é a parte do prazo guardada para os últimos passos.
const reservaFinal = 3 * time.Second

// parada reúne o que precisa ser fechado quando o programa sai. Cada serviço se inscreve antes de
// começar, então um pedido de parada no meio da partida fecha o que já tiver começado.
type parada struct {
	buf   *logx.Buffer
	prazo time.Duration

	uma      sync.Once
	mu       sync.Mutex
	comecou  bool
	passos   []passo
	fechando bool // os últimos passos já começaram
	ultimos  []passo
	falta    map[string]int
	terminou chan struct{} // recebe um aviso a cada passo concluído
}

type passo struct {
	nome string
	fn   func()
}

func novaParada(buf *logx.Buffer) *parada {
	return &parada{buf: buf, prazo: prazoDeParada, falta: map[string]int{}, terminou: make(chan struct{}, 1)}
}

// aoParar inscreve um passo. Se a parada já começou, ele roda na hora.
func (p *parada) aoParar(nome string, fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.comecou {
		p.roda(passo{nome, fn})
		return
	}
	p.passos = append(p.passos, passo{nome, fn})
}

// porUltimo inscreve um passo que espera os outros terminarem: algo que eles ainda usam. Se algum
// travar, ele roda assim mesmo, com reservaFinal de sobra antes do fim do prazo.
func (p *parada) porUltimo(nome string, fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fechando {
		p.roda(passo{nome, fn})
		return
	}
	p.ultimos = append(p.ultimos, passo{nome, fn})
}

// roda executa o passo em paralelo. Quem chama segura mu.
func (p *parada) roda(s passo) {
	p.falta[s.nome]++
	go func() {
		s.fn()
		p.mu.Lock()
		if p.falta[s.nome]--; p.falta[s.nome] == 0 {
			delete(p.falta, s.nome)
		}
		p.mu.Unlock()
		select {
		case p.terminou <- struct{}{}:
		default:
		}
	}()
}

func (p *parada) pendentes() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for nome := range p.falta {
		out = append(out, nome)
	}
	return out
}

// para fecha tudo e volta quando terminar, ou no fim do prazo. Quem chamar de novo espera a
// primeira chamada acabar.
func (p *parada) para() {
	p.uma.Do(func() {
		p.buf.Infof("agent", "encerrando serviços...")
		process.Encerrar()
		fim := time.Now().Add(p.prazo)
		p.mu.Lock()
		p.comecou = true
		for _, s := range p.passos {
			p.roda(s)
		}
		p.mu.Unlock()
		p.espera(fim.Add(-min(reservaFinal, p.prazo/2)))
		p.mu.Lock()
		p.fechando = true
		for _, s := range p.ultimos {
			p.roda(s)
		}
		p.mu.Unlock()
		if !p.espera(fim) {
			msg := "encerramento forçado: sem resposta de " + strings.Join(p.pendentes(), ", ")
			log.Print(msg)
			p.buf.Errorf("agent", "%s", msg)
		}
		process.ForcaFim()
		p.buf.Infof("agent", "encerrado")
	})
}

// espera os passos em andamento, no máximo até o instante limite.
func (p *parada) espera(limite time.Time) bool {
	acabou := time.After(time.Until(limite))
	for len(p.pendentes()) > 0 {
		select {
		case <-p.terminou:
		case <-acabou:
			return false
		}
	}
	return true
}
