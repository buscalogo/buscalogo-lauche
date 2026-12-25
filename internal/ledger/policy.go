package ledger

import (
	"bytes"
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"buscalogo-agent/internal/guarda"
)

// Como a posse de um domínio é decidida
//
// O dono assina o pedido (REGISTER) e o emissor assina por cima, com a data dele: o Grant.
// Quem diz qual é o emissor é a política, assinada pela chave principal, que fica fora da
// rede. A política também lista os registros aceitos de antes dela, então trocar de emissor
// é publicar outra política com a lista atualizada.
//
// UPDATE e TRANSFER continuam dependendo só do dono. Sem política, vale a regra antiga.

// PolicyRoots são as chaves públicas principais (base64, separadas por vírgula).
var PolicyRoots = "yccpU8b69rSIT1q7rmaqnIgtt77x8hdWTqkSXnFieC8="

//go:embed politica.json
var embeddedPolicy []byte

const (
	policyContext = "buscalogo dominios politica v1\n"
	grantContext  = "buscalogo dominios emissao v1\n"
)

// ErrNotIssued: registro sem a assinatura do emissor.
var ErrNotIssued = errors.New("registro sem autorização do emissor de domínios")

// Policy é a palavra final sobre quem emite e o que já estava registrado.
type Policy struct {
	Seq        uint64            `json:"seq"`
	Date       string            `json:"date"`
	Issuer     []byte            `json:"issuer"`
	IssuerURLs []string          `json:"issuer_urls"`
	CAURLs     []string          `json:"ca_urls,omitempty"` // onde pedir os certificados
	Accepted   map[string][]byte `json:"accepted"`          // domínio → RequestHash do REGISTER aceito

	raw []byte
}

// Raw é o arquivo assinado, para repassar a outros nós.
func (p *Policy) Raw() []byte { return p.raw }

// Grant é a assinatura do emissor sobre um REGISTER.
type Grant struct {
	Issuer    []byte `json:"issuer"`
	IssuedAt  int64  `json:"issued_at"`
	Signature []byte `json:"signature"`
}

type signedPolicy struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

// SignPolicy devolve o arquivo da política assinado pela chave principal.
func SignPolicy(p Policy, root ed25519.PrivateKey) ([]byte, error) {
	if p.Seq == 0 || len(p.Issuer) != ed25519.PublicKeySize || len(p.IssuerURLs) == 0 {
		return nil, errors.New("política precisa de sequência, emissor e endereço do emissor")
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(signedPolicy{payload, ed25519.Sign(root, append([]byte(policyContext), payload...))})
}

// OpenPolicy só devolve a política se ela for assinada por uma das chaves principais.
func OpenPolicy(raw []byte) (*Policy, error) {
	var s signedPolicy
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("política ilegível: %w", err)
	}
	ok := false
	for _, k := range strings.Split(PolicyRoots, ",") {
		pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(k))
		if err == nil && len(pub) == ed25519.PublicKeySize {
			ok = ok || ed25519.Verify(pub, append([]byte(policyContext), s.Payload...), s.Signature)
		}
	}
	if !ok {
		return nil, errors.New("assinatura da política de domínios não confere")
	}
	p := &Policy{}
	if err := json.Unmarshal(s.Payload, p); err != nil {
		return nil, fmt.Errorf("política ilegível: %w", err)
	}
	if p.Seq == 0 || len(p.Issuer) != ed25519.PublicKeySize {
		return nil, errors.New("política incompleta")
	}
	p.raw, _ = json.Marshal(s) // forma canônica: não repassa campos estranhos
	return p, nil
}

// RequestHash identifica o pedido do dono. Não inclui o Grant: o mesmo pedido é um só registro,
// com qualquer Grant que venha junto.
func (e *DomainEvent) RequestHash() []byte {
	c := *e
	c.Grant = nil
	return c.Hash()
}

func grantBytes(domain string, owner, requestHash []byte, issuedAt int64) []byte {
	var b bytes.Buffer
	b.WriteString(grantContext)
	for _, part := range [][]byte{[]byte(domain), owner, requestHash} {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(part)))
		b.Write(part)
	}
	_ = binary.Write(&b, binary.BigEndian, issuedAt)
	return b.Bytes()
}

// NewGrant assina o pedido como emissor.
func NewGrant(issuer ed25519.PrivateKey, ev *DomainEvent, issuedAt time.Time) *Grant {
	ms := issuedAt.UnixMilli()
	return &Grant{
		Issuer:    append([]byte(nil), issuer.Public().(ed25519.PublicKey)...),
		IssuedAt:  ms,
		Signature: ed25519.Sign(issuer, grantBytes(ev.Domain, ev.OwnerPubkey, ev.RequestHash(), ms)),
	}
}

// registerRank diz se o REGISTER é aceito e sua precedência: menor vence. Registros da lista
// da política vêm antes de qualquer emissão.
func (p *Policy) registerRank(ev *DomainEvent) (int64, error) {
	if p == nil {
		return ev.Timestamp, nil
	}
	if h, ok := p.Accepted[ev.Domain]; ok {
		if bytes.Equal(h, ev.RequestHash()) {
			return 0, nil
		}
		return 0, fmt.Errorf("%s já tem dono", ev.Domain)
	}
	g := ev.Grant
	if g == nil || !bytes.Equal(g.Issuer, p.Issuer) || g.IssuedAt <= 0 ||
		g.IssuedAt > time.Now().UnixMilli()+MaxClockSkewMs ||
		len(g.Signature) != ed25519.SignatureSize ||
		!ed25519.Verify(p.Issuer, grantBytes(ev.Domain, ev.OwnerPubkey, ev.RequestHash(), g.IssuedAt), g.Signature) {
		return 0, ErrNotIssued
	}
	return g.IssuedAt, nil
}

// Policy devolve a política em vigor (nil = regra antiga).
func (e *Engine) Policy() *Policy {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.policy
}

// LoadPolicy aplica a política embutida no programa e a última recebida, guardada em file.
// Deve ser chamado antes de abrir a rede.
func (e *Engine) LoadPolicy(file string) error {
	e.mu.Lock()
	e.policyFile = file
	e.mu.Unlock()
	var saved []byte
	if file != "" {
		saved, _ = os.ReadFile(file)
	}
	// A salva primeiro: se ela já é a mais nova, a embutida não causa nova conferência.
	for _, raw := range [][]byte{saved, embeddedPolicy} {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		if _, err := e.OfferPolicy(raw); err != nil && e.buf != nil {
			e.buf.Warnf("ledger", "política de domínios ignorada: %v", err)
		}
	}
	// Sem nenhuma política para aplicar, a reconstrução interrompida termina pela regra antiga.
	if e.Policy() == nil {
		if raws := e.interrompidos(); len(raws) > 0 {
			e.IngestHistoricalBatch(raws)
			_ = os.Remove(e.copiaDosEventos())
		}
	}
	return nil
}

// copiaDosEventos é onde os eventos ficam a salvo enquanto o ledger é refeito ("" = sem cópia).
func (e *Engine) copiaDosEventos() string {
	if e.policyFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(e.policyFile), "registro-em-reconstrucao.json")
}

// interrompidos devolve os eventos de uma reconstrução que o programa não chegou a terminar.
func (e *Engine) interrompidos() (raws [][]byte) {
	b, err := os.ReadFile(e.copiaDosEventos())
	if err != nil {
		return nil
	}
	if err := json.Unmarshal(b, &raws); err != nil && e.buf != nil {
		e.buf.Warnf("ledger", "cópia dos eventos ilegível: %v", err)
	}
	return raws
}

// OfferPolicy recebe uma política de qualquer origem. Só troca se for assinada e mais nova.
func (e *Engine) OfferPolicy(raw []byte) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.policy != nil && bytes.Equal(raw, e.policy.raw) {
		return false, nil
	}
	p, err := OpenPolicy(raw)
	if err != nil {
		return false, err
	}
	if e.policy != nil && p.Seq <= e.policy.Seq {
		return false, nil
	}
	if err := e.enforceLocked(p); err != nil {
		return false, err
	}
	if e.policyFile != "" {
		tmp := e.policyFile + ".tmp"
		if err := os.WriteFile(tmp, p.raw, 0o644); err != nil {
			return true, err
		}
		if err := os.Rename(tmp, e.policyFile); err != nil {
			return true, err
		}
	}
	return true, nil
}

// enforceLocked passa a valer p. Se algum registro atual não passa na regra nova, o ledger é
// refeito a partir dos eventos guardados; o que faltar volta na próxima sincronização. Eles ficam
// copiados em um arquivo até o fim: se o programa for morto no meio, o próximo início recomeça.
func (e *Engine) enforceLocked(p *Policy) error {
	raws, err := e.store.ListAllEvents()
	if err != nil {
		return err
	}
	antes := e.policy
	e.policy = p
	resto := e.interrompidos()
	if len(resto) == 0 && e.conformsLocked(raws) {
		return nil
	}
	raws = append(raws, resto...)
	copia := e.copiaDosEventos()
	if copia != "" {
		b, err := json.Marshal(raws)
		if err == nil {
			err = guarda.Grava(copia, b)
		}
		if err != nil {
			e.policy = antes
			return fmt.Errorf("guardar os eventos antes de refazer o registro: %w", err)
		}
	}
	if err := e.store.Reset(); err != nil {
		return err
	}
	var evs []*DomainEvent
	for _, raw := range raws {
		if ev, err := UnmarshalEvent(raw); err == nil && ValidateHistorical(ev) == nil {
			evs = append(evs, ev)
		}
	}
	sortEvents(evs)
	dropped := map[string]bool{}
	for _, ev := range evs {
		if err := e.applyHistoricalLocked(ev); err != nil && ev.Type == TypeRegister {
			dropped[ev.Domain] = true
		}
	}
	if e.buf != nil {
		e.buf.Infof("ledger", "política de domínios %d em vigor: %d registros conferidos, %d recusados", p.Seq, len(evs), len(dropped))
	}
	if path, err := e.store.WriteHostsFile(); err == nil && e.onHostsWrite != nil {
		e.onHostsWrite(path)
	}
	if copia != "" {
		_ = os.Remove(copia)
	}
	return nil
}

// conformsLocked evita refazer o ledger a cada início: confere se o estado atual já é
// exatamente o que a política manda.
func (e *Engine) conformsLocked(raws [][]byte) bool {
	for _, raw := range raws {
		ev, err := UnmarshalEvent(raw)
		if err != nil {
			return false
		}
		if ev.Type != TypeRegister {
			continue
		}
		rank, err := e.policy.registerRank(ev)
		if err != nil {
			return false
		}
		st, err := e.store.GetState(ev.Domain)
		if err != nil || st == nil || st.RegisterTS != rank || !bytes.Equal(st.RegisterHash, ev.RequestHash()) {
			return false
		}
	}
	return true
}
