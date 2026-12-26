package ledger

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"buscalogo-agent/internal/store"
)

type mesh struct {
	t            *testing.T
	root, issuer ed25519.PrivateKey
}

func genKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newMesh(t *testing.T) *mesh {
	m := &mesh{t: t, root: genKey(t), issuer: genKey(t)}
	old, emb := PolicyRoots, embeddedPolicy
	t.Cleanup(func() { PolicyRoots, embeddedPolicy = old, emb })
	PolicyRoots, embeddedPolicy = base64.StdEncoding.EncodeToString(m.root.Public().(ed25519.PublicKey)), nil
	return m
}

func (m *mesh) policy(seq uint64, issuer ed25519.PrivateKey, accepted ...*DomainEvent) []byte {
	m.t.Helper()
	p := Policy{Seq: seq, Issuer: issuer.Public().(ed25519.PublicKey), IssuerURLs: []string{"http://x"}, Accepted: map[string][]byte{}}
	for _, ev := range accepted {
		p.Accepted[ev.Domain] = ev.RequestHash()
	}
	raw, err := SignPolicy(p, m.root)
	if err != nil {
		m.t.Fatal(err)
	}
	return raw
}

func (m *mesh) engine(kind string) *Engine {
	m.t.Helper()
	st, err := store.Open(kind, filepath.Join(m.t.TempDir(), "reg"))
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { _ = st.Close() })
	m.t.Setenv("BUSCALOGO_HOME", m.t.TempDir())
	return NewEngine(st, nil)
}

func register(t *testing.T, owner ed25519.PrivateKey, domain, ip string, at time.Time) *DomainEvent {
	t.Helper()
	ev := &DomainEvent{Type: TypeRegister, Domain: domain, Records: Records{AAAA: []string{ip}}, Timestamp: at.UnixMilli()}
	if err := ev.Sign(owner); err != nil {
		t.Fatal(err)
	}
	return ev
}

func raw(t *testing.T, ev *DomainEvent) []byte {
	t.Helper()
	b, err := ev.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (m *mesh) wantIP(e *Engine, domain, ip string) {
	m.t.Helper()
	d, _ := e.Store().GetDNS(domain)
	got := ""
	if d != nil {
		got = d.AAAA[0]
	}
	if got != ip {
		m.t.Errorf("%s aponta para %q, esperado %q", domain, got, ip)
	}
}

func TestPoliticaDesfazTomadaRetroativa(t *testing.T) {
	for _, kind := range []string{"badger", "sqlite"} {
		t.Run(kind, func(t *testing.T) {
			m := newMesh(t)
			e := m.engine(kind)
			owner, thief := genKey(t), genKey(t)
			legit := register(t, owner, "loja.bl", "200::1", time.Now())
			forged := register(t, thief, "loja.bl", "200::bad", time.Now().AddDate(-3, 0, 0))
			if err := e.IngestHistorical(raw(t, legit)); err != nil {
				t.Fatal(err)
			}
			if err := e.IngestHistorical(raw(t, forged)); err != nil {
				t.Fatal(err)
			}
			m.wantIP(e, "loja.bl", "200::bad") // regra antiga: a data falsa vence

			if changed, err := e.OfferPolicy(m.policy(1, m.issuer, legit)); !changed || err != nil {
				t.Fatal(changed, err)
			}
			m.wantIP(e, "loja.bl", "")
			// O registro verdadeiro volta na sincronização, mesmo já tendo passado por aqui antes.
			if applied, _, _, errs := e.IngestHistoricalBatch([][]byte{raw(t, forged), raw(t, legit)}); applied != 1 {
				t.Fatal(applied, errs)
			}
			m.wantIP(e, "loja.bl", "200::1")
		})
	}
}

func TestEmissor(t *testing.T) {
	m := newMesh(t)
	e := m.engine("badger")
	owner, thief := genKey(t), genKey(t)
	old := register(t, owner, "antigo.bl", "200::1", time.Now().AddDate(0, -1, 0))
	_ = e.IngestHistorical(raw(t, old))
	if _, err := e.OfferPolicy(m.policy(1, m.issuer, old)); err != nil {
		t.Fatal(err)
	}
	m.wantIP(e, "antigo.bl", "200::1")

	now := time.Now()
	// Sem autorização, com autorização de outra chave, ou copiada de outro pedido: recusado.
	bare := register(t, thief, "nova.bl", "200::bad", now)
	if _, err := e.Apply(bare); !errors.Is(err, ErrNotIssued) {
		t.Errorf("sem autorização: %v", err)
	}
	bare.Grant = NewGrant(thief, bare, now)
	if _, err := e.Apply(bare); !errors.Is(err, ErrNotIssued) {
		t.Errorf("autorização falsa: %v", err)
	}
	good := register(t, owner, "nova.bl", "200::2", now)
	good.Grant = NewGrant(m.issuer, good, now)
	bare.Grant = good.Grant
	if _, err := e.Apply(bare); !errors.Is(err, ErrNotIssued) {
		t.Errorf("autorização copiada: %v", err)
	}
	if ok, err := e.Apply(good); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// Nem o emissor toma um domínio da lista.
	steal := register(t, thief, "antigo.bl", "200::bad", now.AddDate(-5, 0, 0))
	steal.Grant = NewGrant(m.issuer, steal, now.AddDate(-5, 0, 0))
	if err := e.IngestHistorical(raw(t, steal)); err == nil {
		t.Error("domínio da lista foi tomado")
	}
	m.wantIP(e, "antigo.bl", "200::1")

	// O dono muda o endereço sozinho; repetir o REGISTER não desfaz a mudança.
	if _, err := e.SignAndApply(owner, TypeUpdate, "nova.bl", Records{AAAA: []string{"200::3"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SignAndApply(owner, TypeUpdate, "antigo.bl", Records{AAAA: []string{"200::4"}}, nil); err != nil {
		t.Fatal(err)
	}
	again := *good
	again.Grant = NewGrant(m.issuer, good, now.Add(-time.Hour))
	_ = e.IngestHistorical(raw(t, &again))
	tagged := *old
	tagged.Grant = again.Grant
	_ = e.IngestHistorical(raw(t, &tagged))
	m.wantIP(e, "nova.bl", "200::3")
	m.wantIP(e, "antigo.bl", "200::4")

	// Troca de emissor: o que está na lista nova fica (com as mudanças); o resto do antigo cai.
	lost := register(t, thief, "depois.bl", "200::bad", now)
	lost.Grant = NewGrant(m.issuer, lost, now)
	if _, err := e.Apply(lost); err != nil {
		t.Fatal(err)
	}
	if changed, err := e.OfferPolicy(m.policy(2, genKey(t), old, good)); !changed || err != nil {
		t.Fatal(changed, err)
	}
	m.wantIP(e, "nova.bl", "200::3")
	m.wantIP(e, "antigo.bl", "200::4")
	m.wantIP(e, "depois.bl", "")
	if err := e.IngestHistorical(raw(t, lost)); !errors.Is(err, ErrNotIssued) {
		t.Errorf("emissor antigo ainda aceito: %v", err)
	}
}

func TestPoliticaRecusada(t *testing.T) {
	m := newMesh(t)
	e := m.engine("badger")
	file := filepath.Join(t.TempDir(), "politica.json")
	if err := e.LoadPolicy(file); err != nil || e.Policy() != nil {
		t.Fatal("sem política deveria valer a regra antiga")
	}
	good := m.policy(5, m.issuer)
	if ok, err := e.OfferPolicy(good); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := e.OfferPolicy(m.policy(4, m.issuer)); ok {
		t.Error("aceitou política mais antiga")
	}
	fake := &mesh{t: t, root: genKey(t), issuer: genKey(t)}
	if ok, err := e.OfferPolicy(fake.policy(9, fake.issuer)); ok || err == nil {
		t.Error("aceitou política de outra chave principal")
	}
	// Reinício: a política recebida continua valendo.
	e2 := m.engine("badger")
	_ = e2.LoadPolicy(file)
	if p := e2.Policy(); p == nil || p.Seq != 5 || !bytes.Equal(p.Raw(), e.Policy().Raw()) {
		t.Error("política não foi guardada")
	}
}

func TestSignAndApplyPedeAoEmissor(t *testing.T) {
	m := newMesh(t)
	e := m.engine("badger")
	_, _ = e.OfferPolicy(m.policy(1, m.issuer))
	owner := genKey(t)
	recs := Records{AAAA: []string{"200::1"}}
	if _, err := e.SignAndApply(owner, TypeRegister, "eu.bl", recs, nil); !errors.Is(err, ErrNotIssued) {
		t.Errorf("sem emissor: %v", err)
	}
	e.SetGranter(func(_ *Policy, ev *DomainEvent) (*Grant, error) { return NewGrant(m.issuer, ev, time.Now()), nil })
	if _, err := e.SignAndApply(owner, TypeRegister, "eu.bl", recs, nil); err != nil {
		t.Fatal(err)
	}
	m.wantIP(e, "eu.bl", "200::1")
}

// rulesWithCA assina regras que informam onde pedir os certificados.
func (m *mesh) rulesWithCA(cas ...string) []byte {
	m.t.Helper()
	signed, err := SignPolicy(Policy{Seq: 1, Issuer: m.issuer.Public().(ed25519.PublicKey), IssuerURLs: []string{"http://x"}, CAURLs: cas}, m.root)
	if err != nil {
		m.t.Fatal(err)
	}
	return signed
}

func TestPoliticaComEnderecoDosCertificados(t *testing.T) {
	m := newMesh(t)
	p, err := OpenPolicy(m.rulesWithCA("http://[200::1]:4410"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.CAURLs, []string{"http://[200::1]:4410"}) {
		t.Errorf("endereço dos certificados: %q", p.CAURLs)
	}
}

func TestPoliticaAntigaContinuaValendo(t *testing.T) {
	signed, err := os.ReadFile("politica.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := OpenPolicy(signed)
	if err != nil {
		t.Fatal(err)
	}
	if p.CAURLs != nil {
		t.Errorf("regras sem ca_urls abriram com %q", p.CAURLs)
	}
}

func TestProgramaAntigoRepassaRegrasNovas(t *testing.T) {
	m := newMesh(t)
	signed := m.rulesWithCA("http://[200::1]:4410")

	// Cópia da Policy de um programa ≤ 0.1.32, que não conhece ca_urls.
	type oldPolicy struct {
		Seq        uint64            `json:"seq"`
		Date       string            `json:"date"`
		Issuer     []byte            `json:"issuer"`
		IssuerURLs []string          `json:"issuer_urls"`
		Accepted   map[string][]byte `json:"accepted"`
	}
	// Como o programa antigo abre: confere a assinatura, lê o conteúdo e repassa o envelope,
	// sem assinar nada de novo.
	var s signedPolicy
	if err := json.Unmarshal(signed, &s); err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(m.root.Public().(ed25519.PublicKey), append([]byte(policyContext), s.Payload...), s.Signature) {
		t.Fatal("assinatura não confere no programa antigo")
	}
	var old oldPolicy
	if err := json.Unmarshal(s.Payload, &old); err != nil {
		t.Fatal(err)
	}
	if old.Seq != 1 || !slices.Equal(old.IssuerURLs, []string{"http://x"}) {
		t.Fatalf("programa antigo leu errado: %+v", old)
	}
	relayed, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}

	p, err := OpenPolicy(relayed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.CAURLs, []string{"http://[200::1]:4410"}) {
		t.Errorf("ca_urls se perdeu no repasse: %q", p.CAURLs)
	}
	if !bytes.Equal(p.Raw(), relayed) {
		t.Error("o arquivo repassado mudou")
	}
}

// queda simula o programa morto no meio de uma gravação.
type queda struct {
	store.Store
	faltam int
}

func (q *queda) PutEvent(domain string, nonce uint64, raw []byte) error {
	if q.faltam--; q.faltam < 0 {
		panic("programa morto")
	}
	return q.Store.PutEvent(domain, nonce, raw)
}

func TestReconstrucaoInterrompidaNaoPerdeEventos(t *testing.T) {
	for _, kind := range []string{"badger", "sqlite"} {
		for corte := range 4 {
			m := newMesh(t)
			e := m.engine(kind)
			owner, now := genKey(t), time.Now()
			var aceitos []*DomainEvent
			for _, d := range []string{"a.bl", "b.bl", "c.bl", "d.bl"} {
				ev := register(t, owner, d, "200::1", now)
				aceitos = append(aceitos, ev)
				if err := e.IngestHistorical(raw(t, ev)); err != nil {
					t.Fatal(err)
				}
			}
			file := filepath.Join(t.TempDir(), "politica.json")
			_ = e.LoadPolicy(file)
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("a reconstrução não foi interrompida")
					}
				}()
				_, _ = NewEngine(&queda{e.Store(), corte}, nil).comArquivo(file).OfferPolicy(m.policy(1, m.issuer, aceitos...))
			}()

			// O programa volta. As regras novas podem vir embutidas ou chegar depois, pela rede.
			embeddedPolicy = m.policy(1, m.issuer, aceitos...)
			novo := NewEngine(e.Store(), nil)
			if err := novo.LoadPolicy(file); err != nil {
				t.Fatal(err)
			}
			for _, ev := range aceitos {
				m.wantIP(novo, ev.Domain, "200::1")
			}
			if l, _ := filepath.Glob(filepath.Join(filepath.Dir(file), "*")); len(l) != 1 {
				t.Errorf("sobraram arquivos: %v", l)
			}
		}
	}
}

func (e *Engine) comArquivo(file string) *Engine { e.policyFile = file; return e }

func TestFecharEsperaAReconstrucao(t *testing.T) {
	m := newMesh(t)
	e := m.engine("badger")
	e.mu.Lock()
	fim := make(chan struct{})
	go func() { _ = e.Close(); close(fim) }()
	select {
	case <-fim:
		t.Fatal("fechou com o registro em uso")
	case <-time.After(200 * time.Millisecond):
	}
	e.mu.Unlock()
	<-fim
}

// comFalha simula o disco cheio, ou o registro fechado, a partir da enésima gravação.
type comFalha struct {
	store.Store
	faltam int
	fecha  bool
}

func (f *comFalha) PutEvent(domain string, nonce uint64, raw []byte) error {
	if f.faltam--; f.faltam < 0 {
		if !f.fecha {
			return errors.New("disco cheio")
		}
		_ = f.Store.Close()
	}
	return f.Store.PutEvent(domain, nonce, raw)
}

// Erro do banco não é recusa da regra: a cópia dos eventos fica até a reconstrução dar certo.
func TestFalhaDoBancoMantemACopia(t *testing.T) {
	const n = 8
	for _, kind := range []string{"badger", "sqlite"} {
		for _, caso := range []string{"disco cheio", "fechado no meio", "fechado antes, com política", "fechado antes, sem política"} {
			t.Run(kind+"/"+caso, func(t *testing.T) {
				m := newMesh(t)
				t.Setenv("BUSCALOGO_HOME", t.TempDir())
				dir := filepath.Join(t.TempDir(), "reg")
				abre := func() store.Store {
					st, err := store.Open(kind, dir)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = st.Close() })
					return st
				}
				st := abre()
				owner := genKey(t)
				var aceitos []*DomainEvent
				var raws [][]byte
				for i := range n {
					ev := register(t, owner, string(rune('a'+i))+".bl", "200::1", time.Now())
					aceitos, raws = append(aceitos, ev), append(raws, raw(t, ev))
				}
				if a, _, _, errs := NewEngine(st, nil).IngestHistoricalBatch(raws); a != n {
					t.Fatal(a, errs)
				}
				regras := m.policy(1, m.issuer, aceitos...)
				file := filepath.Join(t.TempDir(), "politica.json")
				copia := filepath.Join(filepath.Dir(file), "registro-em-reconstrucao.json")
				existe := func(p string) bool { _, err := os.Stat(p); return err == nil }

				if caso == "disco cheio" || caso == "fechado no meio" {
					f := &comFalha{st, 3, caso == "fechado no meio"}
					e := NewEngine(f, nil).comArquivo(file)
					if _, err := e.OfferPolicy(regras); err == nil {
						t.Error("a falha não chegou a quem pediu")
					}
					if e.Policy() == nil {
						t.Error("a regra antiga voltou a valer")
					}
					if !existe(copia) || existe(file) {
						t.Fatalf("cópia guardada=%v, política salva=%v", existe(copia), existe(file))
					}
					if caso == "disco cheio" { // com espaço de novo, a mesma política refaz o registro
						f.faltam = 1000
						if changed, err := e.OfferPolicy(regras); !changed || err != nil {
							t.Error(changed, err)
						}
						for _, ev := range aceitos {
							m.wantIP(e, ev.Domain, "200::1")
						}
						if existe(copia) {
							t.Error("a cópia sobrou")
						}
						return
					}
				} else {
					b, _ := json.Marshal(raws)
					if err := os.WriteFile(copia, b, 0o600); err != nil {
						t.Fatal(err)
					}
					if err := st.Reset(); err != nil {
						t.Fatal(err)
					}
					_ = st.Close()
					if caso == "fechado antes, com política" {
						embeddedPolicy = regras
					}
					if err := NewEngine(st, nil).LoadPolicy(file); err == nil {
						t.Error("a falha não chegou a quem pediu")
					}
					if !existe(copia) {
						t.Fatal("a cópia foi apagada")
					}
				}

				_ = st.Close()
				if caso != "fechado antes, sem política" {
					embeddedPolicy = regras
				}
				novo := NewEngine(abre(), nil)
				if err := novo.LoadPolicy(file); err != nil {
					t.Fatal(err)
				}
				if evs, _ := novo.Store().ListAllEvents(); len(evs) != n {
					t.Errorf("%d de %d eventos", len(evs), n)
				}
				if existe(copia) {
					t.Error("a cópia sobrou")
				}
			})
		}
	}
}

// Sem conseguir guardar a cópia, o registro não é refeito, mas a regra nova já vale.
func TestSemEspacoParaACopia(t *testing.T) {
	m := newMesh(t)
	e := m.engine("badger")
	ev := register(t, genKey(t), "a.bl", "200::1", time.Now())
	if err := e.IngestHistorical(raw(t, ev)); err != nil {
		t.Fatal(err)
	}
	pasta := filepath.Join(t.TempDir(), "ainda-nao-existe")
	e.policyFile = filepath.Join(pasta, "politica.json")
	regras := m.policy(1, m.issuer, ev)
	if _, err := e.OfferPolicy(regras); err == nil {
		t.Fatal("sem a cópia, o registro seria apagado sem volta")
	}
	m.wantIP(e, "a.bl", "200::1")
	if err := e.IngestHistorical(raw(t, register(t, genKey(t), "b.bl", "200::bad", time.Now()))); !errors.Is(err, ErrNotIssued) {
		t.Errorf("a regra antiga ainda vale: %v", err)
	}
	if err := os.Mkdir(pasta, 0o755); err != nil {
		t.Fatal(err)
	}
	if changed, err := e.OfferPolicy(regras); !changed || err != nil {
		t.Fatal(changed, err)
	}
	m.wantIP(e, "a.bl", "200::1")
}

func TestCopiaIlegivelNaoFicaParaSempre(t *testing.T) {
	for _, conteudo := range []string{"", "{", "[]", "null"} {
		for _, politica := range []bool{true, false} {
			m := newMesh(t)
			if politica {
				embeddedPolicy = m.policy(1, m.issuer)
			}
			file := filepath.Join(t.TempDir(), "politica.json")
			copia := filepath.Join(filepath.Dir(file), "registro-em-reconstrucao.json")
			if err := os.WriteFile(copia, []byte(conteudo), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := m.engine("badger").LoadPolicy(file); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(copia); err == nil {
				t.Errorf("%q (política=%v): a cópia ficou", conteudo, politica)
			}
		}
	}
}
