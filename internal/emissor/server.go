// Package emissor autoriza o registro de domínios .bl e .lo.
//
// O dono assina o pedido no computador dele; o emissor confere, assina por cima e devolve.
// Ele nunca recebe chave privada de ninguém e não participa de mudanças de endereço nem de
// transferências: essas dependem só do dono.
package emissor

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"buscalogo-agent/internal/ledger"
)

//go:embed web
var web embed.FS

const (
	maxRequest = 16 << 10
	// Por endereço de origem, por hora. Consultas são baratas; pedidos gravam em disco.
	requestsPerHour = 20
	lookupsPerHour  = 1200
	maxPending      = 1000
)

// Server guarda tudo o que emitiu em eventos.jsonl (só acrescenta).
type Server struct {
	dir    string
	key    ed25519.PrivateKey
	policy *ledger.Policy
	// Closed deixa consultar nomes mas ainda não registra.
	Closed bool
	// Proxy é o computador que repassa as visitas de registro.bl; só nele o emissor confia
	// para saber quem é o visitante.
	Proxy net.IP
	// OnIssue é chamado depois de gravar cada emissão.
	OnIssue func(raw []byte)

	mu      sync.Mutex
	file    *os.File
	issued  map[string]*ledger.DomainEvent
	order   []json.RawMessage
	byOwner map[string]int
	pending int
	hits    map[string]int
	hitsAt  time.Time
}

// Open carrega as emissões anteriores. A política precisa nomear esta chave como emissor.
func Open(dir string, key ed25519.PrivateKey, policy *ledger.Policy) (*Server, error) {
	if policy == nil || !bytes.Equal(policy.Issuer, key.Public().(ed25519.PublicKey)) {
		return nil, errors.New("a política de domínios não autoriza esta chave de emissor")
	}
	f, err := os.OpenFile(filepath.Join(dir, "eventos.jsonl"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	s := &Server{dir: dir, key: key, policy: policy, file: f,
		issued: map[string]*ledger.DomainEvent{}, byOwner: map[string]int{}, hits: map[string]int{}}
	if err := s.load(); err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

func (s *Server) Close() error { return s.file.Close() }

// load lê o arquivo e descarta uma última linha incompleta (queda de energia durante a escrita:
// quem pediu não recebeu resposta). Qualquer outro erro impede o início, para não emitir de
// novo um nome que já tem dono.
func (s *Server) load() error {
	rd := bufio.NewReader(s.file)
	var good int64
	for {
		line, err := rd.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		ev, err := ledger.UnmarshalEvent(line)
		if err != nil || ev.Grant == nil || ledger.ValidateHistorical(ev) != nil {
			return fmt.Errorf("eventos.jsonl danificado perto do byte %d: restaure a cópia de segurança", good)
		}
		s.remember(ev, bytes.TrimSpace(line))
		good += int64(len(line))
	}
	if err := s.file.Truncate(good); err != nil {
		return err
	}
	_, err := s.file.Seek(good, io.SeekStart)
	return err
}

func (s *Server) remember(ev *ledger.DomainEvent, raw []byte) {
	s.issued[ev.Domain] = ev
	s.order = append(s.order, raw)
	s.byOwner[hex.EncodeToString(ev.OwnerPubkey)]++
}

// Refusal é uma recusa explicada para a pessoa.
type Refusal struct {
	Code    int
	Message string
}

func (r *Refusal) Error() string { return r.Message }

func refuse(code int, format string, args ...any) error {
	return &Refusal{code, fmt.Sprintf(format, args...)}
}

// situation: "livre", "registrado", "reservado" ou "invalido".
func (s *Server) situation(domain string, rules *Rules) string {
	if !validName(domain) {
		return "invalido"
	}
	if _, ok := s.policy.Accepted[domain]; ok || s.issued[domain] != nil {
		return "registrado"
	}
	if rules.reservedFor(domain, "") {
		return "reservado"
	}
	return "livre"
}

// Issue confere o pedido e devolve o evento autorizado. Repetir o mesmo pedido, ou pedir de
// novo um nome que já é seu, devolve a autorização original.
func (s *Server) Issue(ev *ledger.DomainEvent) (*ledger.DomainEvent, error) {
	if s.Closed {
		return nil, refuse(http.StatusServiceUnavailable, "o registro de domínios ainda não foi aberto")
	}
	ev.Grant = nil
	if ev.Type != ledger.TypeRegister || ev.Nonce != 0 || len(ev.TargetPubkey) != 0 {
		return nil, refuse(http.StatusBadRequest, "o emissor só recebe pedidos de registro")
	}
	if err := ledger.ValidateBasic(ev, time.Now().UnixMilli()); err != nil {
		return nil, refuse(http.StatusBadRequest, "pedido recusado: %v. Confira a data e a hora do computador", err)
	}
	if err := checkRecords(ev.Records); err != nil {
		return nil, err
	}
	rules, err := LoadRules(s.dir)
	if err != nil {
		return nil, fmt.Errorf("regras: %w", err)
	}
	owner := hex.EncodeToString(ev.OwnerPubkey)

	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.issued[ev.Domain]; old != nil && bytes.Equal(old.OwnerPubkey, ev.OwnerPubkey) {
		return old, nil
	}
	if s.situation(ev.Domain, rules) == "registrado" {
		return nil, refuse(http.StatusConflict, "%s já tem dono", ev.Domain)
	}
	if rules.reservedFor(ev.Domain, owner) {
		s.notePending(ev.Domain, owner)
		return nil, refuse(http.StatusForbidden, "%s é um nome reservado. O pedido foi anotado para análise", ev.Domain)
	}
	if limit := rules.limitFor(owner); s.byOwner[owner] >= limit {
		return nil, refuse(http.StatusForbidden, "você já registrou o máximo de %d domínios", limit)
	}

	out := *ev
	out.Grant = ledger.NewGrant(s.key, ev, time.Now())
	raw, err := out.Marshal()
	if err != nil {
		return nil, err
	}
	// Só responde depois de estar no disco.
	if _, err := s.file.Write(append(raw, '\n')); err != nil {
		return nil, fmt.Errorf("gravar: %w", err)
	}
	if err := s.file.Sync(); err != nil {
		return nil, fmt.Errorf("gravar: %w", err)
	}
	s.remember(&out, raw)
	if s.OnIssue != nil {
		go s.OnIssue(raw)
	}
	return &out, nil
}

var meshNet = &net.IPNet{IP: net.ParseIP("200::"), Mask: net.CIDRMask(7, 128)}

// checkRecords: só endereços da malha. Um domínio apontando para a rede local ou para a
// internet abriria caminho para ataques a quem visita.
func checkRecords(r ledger.Records) error {
	if len(r.AAAA) == 0 || len(r.AAAA) > 4 || len(r.A) > 0 {
		return refuse(http.StatusBadRequest, "informe de 1 a 4 endereços da rede BuscaLogo")
	}
	for _, a := range r.AAAA {
		if ip := net.ParseIP(a); ip == nil || !meshNet.Contains(ip) {
			return refuse(http.StatusBadRequest, "%q não é um endereço da rede BuscaLogo", a)
		}
	}
	if len(r.TXT) > 8 || r.TTL < 0 || r.TTL > 86400 {
		return refuse(http.StatusBadRequest, "registro fora dos limites")
	}
	for _, t := range r.TXT {
		if len(t) > 255 {
			return refuse(http.StatusBadRequest, "texto do registro muito longo")
		}
	}
	return nil
}

func (s *Server) notePending(domain, owner string) {
	if s.pending >= maxPending {
		return
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "pendentes.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("anotar pedido de nome reservado: %v", err)
		return
	}
	defer f.Close()
	s.pending++
	fmt.Fprintf(f, "%s %s %s\n", time.Now().Format(time.RFC3339), domain, owner)
}

// Events devolve as emissões a partir da posição from.
func (s *Server) Events(from int) []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if from < 0 || from > len(s.order) {
		from = len(s.order)
	}
	return append([]json.RawMessage{}, s.order[from:]...)
}

// allow limita cada origem. Do proxy vale o último endereço da lista, o único que ele mesmo escreveu.
func (s *Server) allow(r *http.Request, kind string, perHour int) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && s.Proxy != nil && ip.Equal(s.Proxy) {
		list := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if fwd := net.ParseIP(strings.TrimSpace(list[len(list)-1])); fwd != nil {
			host = fwd.String()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.hitsAt) > time.Hour {
		s.hits, s.hitsAt = map[string]int{}, time.Now()
	}
	s.hits[kind+host]++
	return s.hits[kind+host] <= perHour
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(web, "web")
	static := http.FileServerFS(files)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; font-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self' http://127.0.0.1:9970; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-cache")
		if r.URL.Path != "/" {
			static.ServeHTTP(w, r)
			return
		}
		page, _ := fs.ReadFile(files, "index.html")
		h.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(bytes.Replace(page, []byte("{{ABERTO}}"), []byte(map[bool]string{true: "nao", false: "sim"}[s.Closed]), 1))
	})
	mux.HandleFunc("GET /api/dominio/{dominio}", func(w http.ResponseWriter, r *http.Request) {
		if !s.allow(r, "consulta ", lookupsPerHour) {
			reply(w, http.StatusTooManyRequests, map[string]string{"erro": "muitas consultas; espere um pouco"})
			return
		}
		rules, err := LoadRules(s.dir)
		if err != nil {
			log.Printf("regras: %v", err)
			reply(w, http.StatusInternalServerError, map[string]string{"erro": "emissor com problema"})
			return
		}
		d := ledger.NormalizeDomain(r.PathValue("dominio"))
		s.mu.Lock()
		st := s.situation(d, rules)
		s.mu.Unlock()
		reply(w, http.StatusOK, map[string]any{"dominio": d, "situacao": st, "aberto": !s.Closed})
	})
	mux.HandleFunc("POST /api/pedido", func(w http.ResponseWriter, r *http.Request) {
		if !s.allow(r, "pedido ", requestsPerHour) {
			reply(w, http.StatusTooManyRequests, map[string]string{"erro": "muitos pedidos; tente de novo em uma hora"})
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
		if err != nil {
			reply(w, http.StatusRequestEntityTooLarge, map[string]string{"erro": "pedido grande demais"})
			return
		}
		ev, err := ledger.UnmarshalEvent(b)
		if err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"erro": "pedido ilegível"})
			return
		}
		out, err := s.Issue(ev)
		var no *Refusal
		switch {
		case errors.As(err, &no):
			reply(w, no.Code, map[string]string{"erro": no.Message})
		case err != nil:
			log.Printf("pedido de %s: %v", ev.Domain, err)
			reply(w, http.StatusInternalServerError, map[string]string{"erro": "emissor com problema; tente mais tarde"})
		default:
			log.Printf("emitido %s para %x", out.Domain, out.OwnerPubkey)
			reply(w, http.StatusOK, out)
		}
	})
	mux.HandleFunc("GET /api/eventos", func(w http.ResponseWriter, r *http.Request) {
		from, _ := strconv.Atoi(r.URL.Query().Get("desde"))
		reply(w, http.StatusOK, s.Events(from))
	})
	mux.HandleFunc("GET /api/politica", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(s.policy.Raw())
	})
	return mux
}
