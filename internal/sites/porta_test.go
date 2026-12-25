package sites

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"buscalogo-agent/internal/ca"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
)

// emissorLocal assina na hora com uma raiz de teste, demorando um pouco como a rede.
type emissorLocal struct {
	t    *testing.T
	raiz *ca.Authority

	disco sync.Mutex // um pedido por vez, como o ca.AgentHelper

	mu     sync.Mutex
	trocar bool  // o próximo EnsureLeaf emite outro certificado
	erro   error // EnsureLeaf falha
	vezes  int   // chamadas de EnsureLeaf
}

func novoEmissorLocal(t *testing.T) *emissorLocal {
	t.Helper()
	raiz, err := ca.GenerateRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &emissorLocal{t: t, raiz: raiz}
}

func (e *emissorLocal) RootPEM() []byte             { return e.raiz.PEM }
func (e *emissorLocal) EnsureRoot() ([]byte, error) { return e.raiz.PEM, nil }

func (e *emissorLocal) EnsureLeaf(dominios []string, dir string) error {
	e.mu.Lock()
	e.vezes++
	erro, trocar := e.erro, e.trocar
	e.trocar = false
	e.mu.Unlock()
	if erro != nil {
		return erro
	}
	if _, err := os.Stat(filepath.Join(dir, ca.ChainName)); err == nil && !trocar {
		return nil
	}
	return e.ForceEnsureLeaf(dominios, dir)
}

func (e *emissorLocal) ForceEnsureLeaf(dominios []string, dir string) error {
	key, csr, err := ca.GenerateLeafKeyAndCSR(dominios)
	if err != nil {
		return err
	}
	cert, chain, err := e.raiz.SignCSR(csr, dominios, time.Hour)
	if err != nil {
		return err
	}
	e.disco.Lock()
	defer e.disco.Unlock()
	time.Sleep(2 * time.Millisecond)
	return ca.WriteLeafMaterial(dir, key, cert, chain)
}

func (e *emissorLocal) chamadas() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.vezes
}

func portaLivre(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// servidorDeTeste monta um Manager que atende só em 127.0.0.1, em portas livres.
func servidorDeTeste(t *testing.T, issuer CertIssuer) *Manager {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	cfg := &config.Config{}
	cfg.Web.Listen = "127.0.0.1"
	cfg.Web.Port = portaLivre(t)
	cfg.Web.TLS.Enabled = true
	cfg.Web.TLS.Port = portaLivre(t)
	cfg.Web.TLS.CertDir = t.TempDir()
	m := New(cfg, logx.NewBuffer(256))
	m.SetCertIssuer(issuer)
	t.Cleanup(func() { _ = m.Stop() })
	return m
}

func ate(t *testing.T, oque string, ok func() bool) {
	t.Helper()
	for limite := time.Now().Add(5 * time.Second); time.Now().Before(limite); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("não aconteceu em 5 s: %s", oque)
}

func (m *Manager) noArTeste() bool {
	web, _, _, _ := m.WebStatus()
	tlsNoAr, _, _, _ := m.TLSStatus()
	return web && tlsNoAr
}

// servido devolve o certificado que a porta HTTPS entrega agora.
func servido(m *Manager) ([]byte, error) {
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp",
		fmt.Sprintf("127.0.0.1:%d", m.cfg.Web.TLS.Port), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.ConnectionState().PeerCertificates[0].Raw, nil
}

func noDisco(t *testing.T, m *Manager) []byte {
	t.Helper()
	dir := m.cfg.Web.TLS.CertDir
	par, err := tls.LoadX509KeyPair(filepath.Join(dir, ca.ChainName), filepath.Join(dir, ca.LeafKeyName))
	if err != nil {
		t.Fatal(err)
	}
	return par.Certificate[0]
}

// Renovações e reinícios quase simultâneos deixavam um servidor preso na porta com o certificado
// antigo, fora do alcance do Stop; o seguinte ia para a 8443, ou nenhum ficava na 443.
func TestRenovacoesSimultaneasNaoPerdemAPorta(t *testing.T) {
	m := servidorDeTeste(t, novoEmissorLocal(t))
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	for rodada := range 25 {
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Go(func() {
				var err error
				if i%3 == 2 {
					err = m.Restart()
				} else {
					err = m.RenewTLSCert()
				}
				if err != nil {
					t.Errorf("rodada %d: %v", rodada, err)
				}
			})
		}
		wg.Wait()
	}
	for limite := time.Now().Add(5 * time.Second); !m.noArTeste() && time.Now().Before(limite); {
		time.Sleep(5 * time.Millisecond)
	}
	if _, porta, msg, _ := m.TLSStatus(); porta != m.cfg.Web.TLS.Port || msg != "" {
		t.Errorf("HTTPS na porta %d (erro %q), esperava %d", porta, msg, m.cfg.Web.TLS.Port)
	}
	got, err := servido(m)
	if err != nil {
		t.Fatalf("a porta HTTPS não atende: %v", err)
	}
	if !bytes.Equal(got, noDisco(t, m)) {
		t.Error("a porta HTTPS entrega um certificado que não é o do disco")
	}

	if !m.noArTeste() {
		t.Error("os servidores não voltaram ao ar")
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // uma partida atrasada não pode reabrir nada
	for _, porta := range []int{m.cfg.Web.Port, m.cfg.Web.TLS.Port} {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", porta), time.Second)
		if err == nil {
			c.Close()
			t.Errorf("a porta %d continua aberta depois do Stop: servidor perdido", porta)
		}
	}
}

// Stop enquanto o certificado ainda está sendo pedido: a partida pendente desiste.
func TestStopAlcancaPartidaPendente(t *testing.T) {
	for range 20 {
		m := servidorDeTeste(t, novoEmissorLocal(t))
		if err := m.Start(); err != nil {
			t.Fatal(err)
		}
		if err := m.Stop(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		if _, err := servido(m); err == nil {
			t.Fatal("o HTTPS abriu depois do Stop")
		}
		// Uma renovação que termina depois do Stop também não reabre a porta.
		if err := m.RenewTLSCert(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		if _, err := servido(m); err == nil {
			t.Fatal("a renovação reabriu o HTTPS depois do Stop")
		}
	}
}

// Renovar troca o certificado sem fechar a porta: conexões abertas seguem valendo.
func TestRenovarNaoFechaAPorta(t *testing.T) {
	m := servidorDeTeste(t, novoEmissorLocal(t))
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	ate(t, "servidores no ar", m.noArTeste)
	antes, err := servido(m)
	if err != nil {
		t.Fatal(err)
	}
	fim, falhas := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-fim:
				close(falhas)
				return
			default:
				if _, err := servido(m); err != nil {
					select {
					case falhas <- err:
					default:
					}
				}
			}
		}
	}()
	for range 5 {
		if err := m.RenewTLSCert(); err != nil {
			t.Fatal(err)
		}
	}
	close(fim)
	for err := range falhas {
		t.Errorf("a porta falhou durante a renovação: %v", err)
	}
	depois, err := servido(m)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(antes, depois) || !bytes.Equal(depois, noDisco(t, m)) {
		t.Error("o certificado novo não está sendo servido")
	}
}
