package coredns

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/process"
)

func TestEmbeddedResolver(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BUSCALOGO_HOME", home)
	hosts := filepath.Join(home, "data", "registry", "hosts")
	if err := os.MkdirAll(filepath.Dir(hosts), 0o755); err != nil {
		t.Fatal(err)
	}

	// Upstream falso: prova que só o que não é .bl/.lo sai para fora.
	up, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	upstream := &dns.Server{PacketConn: up, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		rr, _ := dns.NewRR(r.Question[0].Name + " 60 IN A 192.0.2.7")
		m.Answer = []dns.RR{rr}
		_ = w.WriteMsg(m)
	})}
	go func() { _ = upstream.ActivateAndServe() }()
	defer upstream.Shutdown()

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()

	cfg := config.Default()
	cfg.DNS.Mode, cfg.DNS.Listen, cfg.DNS.Port = "local", "127.0.0.1", port
	cfg.DNS.Upstream = []string{up.LocalAddr().String()}
	s := NewEmbedded(cfg, logx.NewBuffer(64))
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	ask := func(network, name string, qtype uint16) *dns.Msg {
		t.Helper()
		m := new(dns.Msg)
		m.SetQuestion(dns.Fqdn(name), qtype)
		c := &dns.Client{Net: network, Timeout: 3 * time.Second}
		r, _, err := c.Exchange(m, s.embedded.addr())
		if err != nil {
			t.Fatalf("%s %s: %v", network, name, err)
		}
		return r
	}

	if r := ask("udp", "buscalogo.bl", dns.TypeAAAA); r.Rcode != dns.RcodeServerFailure {
		t.Errorf("ledger vazio: rcode %s, esperado SERVFAIL", dns.RcodeToString[r.Rcode])
	}

	if err := os.WriteFile(hosts, []byte("# ledger\n200::1 buscalogo.bl\n200::2 Monitor.lo # nota\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteCorefile(); err != nil { // é o que o ledger chama ao sincronizar
		t.Fatal(err)
	}

	for _, network := range []string{"udp", "tcp"} {
		r := ask(network, "BuscaLogo.BL", dns.TypeAAAA)
		if len(r.Answer) != 1 || !r.Answer[0].(*dns.AAAA).AAAA.Equal(net.ParseIP("200::1")) {
			t.Errorf("%s buscalogo.bl: %v", network, r.Answer)
		}
	}
	if r := ask("udp", "monitor.lo", dns.TypeAAAA); len(r.Answer) != 1 {
		t.Errorf("monitor.lo: %v", r.Answer)
	}
	// Existe, mas só tem IPv6: NOERROR vazio (NXDOMAIN faria o sistema desistir do AAAA).
	if r := ask("udp", "buscalogo.bl", dns.TypeA); r.Rcode != dns.RcodeSuccess || len(r.Answer) != 0 {
		t.Errorf("A de buscalogo.bl: rcode %d, %v", r.Rcode, r.Answer)
	}
	if r := ask("udp", "naoexiste.bl", dns.TypeAAAA); r.Rcode != dns.RcodeNameError || len(r.Ns) != 1 {
		t.Errorf("naoexiste.bl: rcode %d ns=%v", r.Rcode, r.Ns)
	}
	if r := ask("udp", "example.com", dns.TypeA); len(r.Answer) != 1 {
		t.Errorf("encaminhamento: %v", r.Answer)
	}

	if err := s.Restart(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	ask("udp", "buscalogo.bl", dns.TypeAAAA)
	_ = s.Stop()
	if st := s.Status().State; st != process.StateStopped {
		t.Errorf("estado após Stop: %s", st)
	}
}
