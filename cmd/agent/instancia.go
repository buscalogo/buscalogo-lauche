package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"buscalogo-agent/internal/api"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/singleinstance"
)

const (
	esperaNormal     = 15 * time.Second // uma cópia que está saindo
	esperaAtualizada = 40 * time.Second // depois de atualizar, a anterior com certeza vai sair
	esperaPorta      = 5 * time.Second  // porta ocupada por algo que não é o BuscaLogo
)

// soltaTrava mantém a trava viva: sem esta referência o arquivo seria fechado pelo coletor de lixo.
// Ninguém a chama; o sistema solta a trava quando o processo termina, de qualquer jeito.
var soltaTrava func()

var errParadaPedida = errors.New("parada pedida")

func erroJaAberto(painel string) error {
	return fmt.Errorf("o BuscaLogo já está aberto neste computador (painel em %s); esta segunda cópia não foi iniciada", painel)
}

// painelDe devolve o endereço local do painel, mesmo quando a API escuta em todas as interfaces.
func painelDe(listen string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return "http://127.0.0.1:9970"
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// respondeBuscaLogo diz se há um BuscaLogo funcionando nesse endereço.
func respondeBuscaLogo(painel string) bool {
	c := http.Client{Timeout: time.Second}
	r, err := c.Get(painel + "/api/version")
	if err != nil {
		return false
	}
	defer r.Body.Close()
	var v struct{ Version, Channel string }
	return r.StatusCode == http.StatusOK && json.NewDecoder(r.Body).Decode(&v) == nil && v.Version != "" && v.Channel != ""
}

// ocupa garante que só este processo usa a pasta de dados e reserva a porta da API, antes de
// qualquer serviço começar: a limpeza de processos antigos de uma segunda cópia derrubaria os
// serviços da primeira. Se houver outra cópia funcionando, recusa na hora; se ela estiver saindo
// ou começando, espera um pouco. Sem poder usar a trava ou a porta por outro motivo, avisa e segue.
func ocupa(home string, cfg *config.Config, buf *logx.Buffer, posAtualizacao bool, stop <-chan struct{}) (net.Listener, error) {
	painel := painelDe(cfg.API.Listen)
	espera := esperaNormal
	if posAtualizacao {
		espera = esperaAtualizada
	}
	limite := time.Now().Add(espera)
	pausa := func() error {
		select {
		case <-stop:
			return errParadaPedida
		case <-time.After(300 * time.Millisecond):
			return nil
		}
	}
	for avisou := false; ; {
		solta, err := singleinstance.Lock(home)
		if err == nil {
			soltaTrava = solta
			break
		}
		if !errors.Is(err, singleinstance.ErrInUse) {
			buf.Warnf("agent", "trava de instância indisponível: %v", err)
			break
		}
		vencido := time.Now().After(limite)
		if (vencido || !posAtualizacao) && respondeBuscaLogo(painel) {
			return nil, erroJaAberto(painel)
		}
		if vencido {
			return nil, fmt.Errorf("outra cópia do BuscaLogo usa a pasta %s e não terminou em %s; feche-a, ou reinicie o computador, e abra de novo", home, espera)
		}
		if !avisou {
			buf.Infof("agent", "esperando outra cópia do BuscaLogo terminar")
			avisou = true
		}
		if err := pausa(); err != nil {
			return nil, err
		}
	}

	// A trava não alcança versões até a 0.1.33, nem cópias com outra pasta de dados.
	fimPorta := time.Now().Add(esperaPorta)
	for {
		ln, err := api.Listen(cfg)
		if err == nil {
			return ln, nil
		}
		aberto := respondeBuscaLogo(painel)
		if aberto && (!posAtualizacao || time.Now().After(limite)) {
			return nil, erroJaAberto(painel)
		}
		if !aberto && time.Now().After(fimPorta) {
			buf.Errorf("agent", "o painel não vai abrir: outro programa ocupa %s (%v)", cfg.API.Listen, err)
			return nil, nil
		}
		if err := pausa(); err != nil {
			return nil, err
		}
	}
}
