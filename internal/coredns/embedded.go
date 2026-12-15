package coredns

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/process"
)

const (
	embeddedTTL   = 30 // segundos: mudança de endereço no ledger aparece rápido
	bindRetryWait = 5 * time.Second
)

// NewEmbedded cria o serviço de DNS dentro do próprio processo, sem o binário do CoreDNS
// (~75 MB). Responde .bl/.lo a partir do ledger e encaminha o resto aos upstreams — tudo
// o que o cliente leve precisa. A interface é a mesma do serviço com CoreDNS.
func NewEmbedded(cfg *config.Config, buf *logx.Buffer) *Service {
	return &Service{cfg: cfg, buf: buf, embedded: &embeddedResolver{cfg: cfg, buf: buf}}
}

type embeddedResolver struct {
	cfg *config.Config
	buf *logx.Buffer

	hosts atomic.Pointer[map[string][]net.IP]

	mu        sync.Mutex
	stop      chan struct{} // nil = parado
	done      chan struct{}
	state     process.State
	startedAt time.Time
	restarts  int64
}

func (r *embeddedResolver) addr() string {
	if r.cfg.DNS.Mode == "system" {
		return "127.0.0.1:53"
	}
	return net.JoinHostPort(r.cfg.DNS.Listen, fmt.Sprint(r.cfg.DNS.Port))
}

// reload relê os domínios do ledger (bl.hosts).
func (r *embeddedResolver) reload() error {
	path, err := MergeHostsFiles()
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hosts := map[string][]net.IP{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ip := net.ParseIP(fields[0])
		if ip == nil {
			continue
		}
		for _, name := range fields[1:] {
			key := dns.CanonicalName(name)
			hosts[key] = append(hosts[key], ip)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	r.hosts.Store(&hosts)
	return nil
}

func (r *embeddedResolver) start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil {
		return nil
	}
	if err := r.reload(); err != nil {
		return err
	}
	stop, done, first := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	r.stop, r.done = stop, done
	r.setState(process.StateStarting)
	go r.run(r.addr(), stop, done, first)
	return <-first
}

// run mantém o resolver no ar: se a porta estiver ocupada ou o socket cair, tenta de novo
// até alguém chamar halt. O resultado da primeira tentativa vai para first.
func (r *embeddedResolver) run(addr string, stop, done chan struct{}, first chan<- error) {
	defer close(done)
	for {
		failed, shutdown, err := r.serve(addr)
		if first != nil {
			first <- err
			first = nil
		}
		if err == nil {
			r.setState(process.StateRunning)
			r.buf.Infof("coredns", "resolver .bl/.lo em %s", addr)
			select {
			case <-stop:
				shutdown()
				r.setState(process.StateStopped)
				return
			case err = <-failed:
				shutdown()
			}
		}
		r.setState(process.StateCrashed)
		r.buf.Errorf("coredns", "resolver em %s: %v — nova tentativa em %s", addr, err, bindRetryWait)
		select {
		case <-stop:
			r.setState(process.StateStopped)
			return
		case <-time.After(bindRetryWait):
			atomic.AddInt64(&r.restarts, 1)
		}
	}
}

func (r *embeddedResolver) serve(addr string) (<-chan error, func(), error) {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	failed := make(chan error, 2)
	h := dns.HandlerFunc(r.handle)
	udp := &dns.Server{PacketConn: pc, Handler: h}
	tcp := &dns.Server{Listener: ln, Handler: h}
	go func() { failed <- udp.ActivateAndServe() }()
	go func() { failed <- tcp.ActivateAndServe() }()
	return failed, func() {
		_ = udp.Shutdown()
		_ = tcp.Shutdown()
		_ = pc.Close()
		_ = ln.Close()
	}, nil
}

func (r *embeddedResolver) halt() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop == nil {
		return
	}
	close(r.stop)
	<-r.done
	r.stop, r.done = nil, nil
}

func (r *embeddedResolver) setState(s process.State) {
	statusMu.Lock()
	defer statusMu.Unlock()
	r.state = s
	if s == process.StateRunning {
		r.startedAt = time.Now()
	}
}

// statusMu protege state/startedAt sem disputar mu, que fica presa durante halt.
var statusMu sync.Mutex

func (r *embeddedResolver) status() process.Status {
	statusMu.Lock()
	defer statusMu.Unlock()
	st := process.Status{Name: "DNS", State: r.state, RestartCount: atomic.LoadInt64(&r.restarts)}
	if st.State == "" {
		st.State = process.StateStopped
	}
	if st.State == process.StateRunning {
		st.PID = os.Getpid()
		st.Uptime = int64(time.Since(r.startedAt).Seconds())
	}
	return st
}

func (r *embeddedResolver) isOurs(name string) bool {
	for _, tld := range append([]string{"bl", "lo"}, r.cfg.DNS.SearchDomains...) {
		tld = strings.Trim(strings.TrimSpace(tld), ".")
		if tld != "" && dns.IsSubDomain(dns.CanonicalName(tld), name) {
			return true
		}
	}
	return false
}

func (r *embeddedResolver) handle(w dns.ResponseWriter, req *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(req)
	m.RecursionAvailable = true
	if len(req.Question) != 1 {
		m.Rcode = dns.RcodeFormatError
		_ = w.WriteMsg(m)
		return
	}
	q := req.Question[0]
	name := dns.CanonicalName(q.Name)
	hosts := map[string][]net.IP{}
	if p := r.hosts.Load(); p != nil {
		hosts = *p
	}

	ips, known := hosts[name]
	if !known && !r.isOurs(name) {
		_, isTCP := w.RemoteAddr().(*net.TCPAddr)
		_ = w.WriteMsg(r.forward(req, isTCP))
		return
	}

	m.Authoritative = true
	hdr := dns.RR_Header{Name: q.Name, Rrtype: q.Qtype, Class: dns.ClassINET, Ttl: embeddedTTL}
	for _, ip := range ips {
		v4 := ip.To4()
		switch {
		case q.Qtype == dns.TypeA && v4 != nil:
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: v4})
		case q.Qtype == dns.TypeAAAA && v4 == nil:
			m.Answer = append(m.Answer, &dns.AAAA{Hdr: hdr, AAAA: ip})
		}
	}
	switch {
	case !known && len(hosts) == 0:
		// Ledger ainda não sincronizou: "falha temporária" em vez de "não existe", para o
		// sistema não guardar a resposta negativa.
		m.Rcode = dns.RcodeServerFailure
	case len(m.Answer) == 0:
		if !known {
			m.Rcode = dns.RcodeNameError
		}
		labels := dns.SplitDomainName(name)
		zone := "."
		if len(labels) > 0 {
			zone = dns.Fqdn(labels[len(labels)-1])
		}
		m.Ns = []dns.RR{&dns.SOA{
			Hdr: dns.RR_Header{Name: zone, Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 5},
			Ns:  "ns.buscalogo.bl.", Mbox: "admin.buscalogo.bl.",
			Serial: 1, Refresh: 60, Retry: 60, Expire: 3600, Minttl: 5,
		}}
	}
	_ = w.WriteMsg(m)
}

func (r *embeddedResolver) forward(req *dns.Msg, tcp bool) *dns.Msg {
	network := "udp"
	if tcp {
		network = "tcp"
	}
	for _, up := range r.cfg.DNS.Upstream {
		if _, _, err := net.SplitHostPort(up); err != nil {
			up = net.JoinHostPort(strings.Trim(up, "[]"), "53")
		}
		c := &dns.Client{Net: network, Timeout: 3 * time.Second}
		if resp, _, err := c.Exchange(req, up); err == nil && resp != nil {
			return resp
		}
	}
	m := new(dns.Msg)
	m.SetRcode(req, dns.RcodeServerFailure)
	return m
}
