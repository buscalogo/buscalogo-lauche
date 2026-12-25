package sites

import (
	"context"
	"time"
)

// A vigia confere o certificado dos sites enquanto o programa está ligado: uma vez por dia, e
// logo que as regras assinadas mudam. O que é "precisar de outro" (perto de vencer, ou fora da
// raiz preferida quando as regras dizem onde pedir) quem decide é o EnsureLeaf do emissor.

const (
	esperaNormal = 24 * time.Hour
	esperaMinima = 5 * time.Minute // depois da partida e da primeira falha; dobra a cada outra
	esperaMaxima = 6 * time.Hour
)

// passoDaVigia é de quanto em quanto tempo a vigia olha o relógio e as regras. É curto também
// porque um computador suspenso não conta o tempo de um temporizador longo.
var passoDaVigia = time.Minute

// agenda diz quando é a próxima conferência.
type agenda struct {
	proxima time.Time
	falhas  int
	seq     uint64 // sequência das regras na última conferência
}

func novaAgenda(agora time.Time, seq uint64) agenda {
	return agenda{proxima: agora.Add(esperaMinima), seq: seq}
}

func (a *agenda) vencida(agora time.Time, seq uint64) bool {
	return seq != a.seq || !agora.Before(a.proxima)
}

// registra o resultado de uma conferência e devolve a espera até a próxima.
func (a *agenda) registra(agora time.Time, seq uint64, err error) time.Duration {
	if seq != a.seq {
		a.seq, a.falhas = seq, 0
	}
	espera := esperaNormal
	if err == nil {
		a.falhas = 0
	} else {
		espera = min(esperaMinima<<min(a.falhas, 10), esperaMaxima)
		a.falhas++
	}
	a.proxima = agora.Add(espera)
	return espera
}

// WatchCert liga a vigia do certificado. seq devolve a sequência das regras assinadas em vigor.
// parar a desliga e espera um pouco por uma conferência em andamento; a que não terminar a tempo
// não reabre os servidores depois do Stop, e a gravação do certificado aguenta ser interrompida.
func (m *Manager) WatchCert(seq func() uint64) (parar func()) {
	ctx, cancel := context.WithCancel(context.Background())
	fim := make(chan struct{})
	// Round(0) tira o relógio monotônico, que não anda com o computador suspenso.
	agora := func() time.Time { return time.Now().Round(0) }
	a := novaAgenda(agora(), seq())
	relogio := time.NewTicker(passoDaVigia)
	go func() {
		defer close(fim)
		defer relogio.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-relogio.C:
			}
			s := seq()
			if ctx.Err() != nil || !a.vencida(agora(), s) {
				continue
			}
			feita, err := m.checkCert()
			if !feita {
				continue // servidores parados ou HTTPS sem emissor: olha de novo no próximo passo
			}
			if espera := a.registra(agora(), s, err); err != nil {
				m.buf.Warnf("sites", "conferência do certificado: %v — nova tentativa em %s", err, espera)
			}
		}
	}()
	return func() {
		cancel()
		select {
		case <-fim:
		case <-time.After(3 * time.Second):
		}
	}
}

// checkCert pede outro certificado se o atual precisar e o põe no ar sem fechar a porta. Uma
// falha não mexe no que está sendo servido.
func (m *Manager) checkCert() (feita bool, err error) {
	m.mu.RLock()
	issuer, ligado := m.issuer, m.ligado
	m.mu.RUnlock()
	modo := m.cfg.Web.TLS.Mode
	if issuer == nil || !ligado || !m.cfg.Web.TLS.Enabled || (modo != "" && modo != "ca") {
		return false, nil
	}
	mudou, err := m.refreshCert(issuer)
	if err != nil || !mudou {
		return true, err
	}
	m.buf.Infof("sites", "certificado dos sites renovado")
	if running, _, _, _ := m.TLSStatus(); running {
		return true, nil
	}
	return true, m.restartSeLigado()
}

func (m *Manager) refreshCert(issuer CertIssuer) (mudou bool, err error) {
	m.materialMu.Lock()
	defer m.materialMu.Unlock()
	dir, err := m.certDir()
	if err != nil {
		return false, err
	}
	if err := issuer.EnsureLeaf(m.tlsDomains(), dir); err != nil {
		return false, err
	}
	certFile, keyFile, err := m.certPaths()
	if err != nil {
		return false, err
	}
	if mudou, err = m.loadCert(certFile, keyFile); err != nil {
		return false, err
	}
	m.mu.Lock()
	m.tlsMode = "ca"
	m.mu.Unlock()
	return mudou, nil
}
