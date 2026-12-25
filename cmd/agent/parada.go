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

// parada reúne o que precisa ser fechado quando o programa sai. Cada serviço se inscreve antes de
// começar, então um pedido de parada no meio da partida fecha o que já tiver começado.
type parada struct {
	buf   *logx.Buffer
	prazo time.Duration

	uma      sync.Once
	mu       sync.Mutex
	comecou  bool
	passos   []passo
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
		limite := time.After(p.prazo)
		p.mu.Lock()
		p.comecou = true
		for _, s := range p.passos {
			p.roda(s)
		}
		p.mu.Unlock()
		for len(p.pendentes()) > 0 {
			select {
			case <-p.terminou:
			case <-limite:
				msg := "encerramento forçado: sem resposta de " + strings.Join(p.pendentes(), ", ")
				log.Print(msg)
				p.buf.Errorf("agent", "%s", msg)
				process.ForcaFim()
				return
			}
		}
		process.ForcaFim()
		p.buf.Infof("agent", "encerrado")
	})
}
