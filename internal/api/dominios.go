package api

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"

	"buscalogo-agent/internal/dono"
	"buscalogo-agent/internal/emissor"
	"buscalogo-agent/internal/ledger"
)

// "Meus domínios" do cliente leve: a chave do dono mora no serviço e nunca vai para a rede.

// SetOwnerKeys liga o registro de domínios sem conta (cliente só-DNS).
func (s *Server) SetOwnerKeys(k *dono.Store) { s.owner = k }

// writeUserErr mostra a explicação do emissor ou do ledger sem jargão técnico.
func writeUserErr(w http.ResponseWriter, err error) {
	var no *emissor.Refusal
	if errors.As(err, &no) {
		writeErr(w, no.Code, "%s", no.Message)
		return
	}
	if cause := errors.Unwrap(err); cause != nil {
		log.Printf("registro de domínios: %v: %v", err, cause)
	}
	writeErr(w, http.StatusBadGateway, "%v", err)
}

// ownerKey devolve a chave que assina os domínios: a do cliente leve ou a da conta do Agent.
func (s *Server) ownerKey() (ed25519.PrivateKey, error) {
	if s.owner != nil {
		return s.owner.Key()
	}
	if s.account != nil {
		return s.account.SigningKey()
	}
	return nil, errors.New("este programa não registra domínios")
}

// ownerPublic devolve a chave pública, ou nil se a pessoa ainda não tem cadastro ativo.
func (s *Server) ownerPublic() (ed25519.PublicKey, error) {
	if s.owner != nil {
		return s.owner.Public()
	}
	if s.account != nil {
		if k, err := s.account.SigningKey(); err == nil {
			return k.Public().(ed25519.PublicKey), nil
		}
	}
	return nil, nil
}

func (s *Server) ownDomains(pub ed25519.PublicKey) ([]map[string]any, error) {
	out := []map[string]any{}
	if pub == nil {
		return out, nil
	}
	list, err := s.ledger.Store().ListDNS()
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if bytes.Equal(d.Owner, pub) {
			out = append(out, map[string]any{"dominio": d.Domain, "enderecos": d.AAAA})
		}
	}
	return out, nil
}

func (s *Server) ownsAny(pub ed25519.PublicKey) (bool, error) {
	l, err := s.ownDomains(pub)
	return len(l) > 0, err
}

func (s *Server) handleOwnerList(w http.ResponseWriter, _ *http.Request) {
	if s.owner == nil || s.ledger == nil {
		writeErr(w, http.StatusServiceUnavailable, "indisponível")
		return
	}
	pub, err := s.owner.Public()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	list, err := s.ownDomains(pub)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	self := ""
	if s.ygg != nil {
		self = s.ygg.SelfAddress()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ativo": s.ledger.Policy() != nil, "chave": hex.EncodeToString(pub), "dominios": list, "meu_endereco": self,
	})
}

type ownerBody struct {
	Domain  string `json:"dominio"`
	Address string `json:"endereco"`
	Key     string `json:"chave"`
	Code    string `json:"codigo"`
}

// ownerAction lê o pedido e confere o que é comum às ações.
func (s *Server) ownerAction(fn func(w http.ResponseWriter, b ownerBody)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.owner == nil || s.ledger == nil {
			writeErr(w, http.StatusServiceUnavailable, "indisponível")
			return
		}
		var b ownerBody
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "pedido ilegível")
			return
		}
		b.Domain = ledger.NormalizeDomain(b.Domain)
		fn(w, b)
	}
}

func (s *Server) addressOrSelf(a string) (string, error) {
	if a = strings.TrimSpace(a); a == "" && s.ygg != nil {
		a = s.ygg.SelfAddress()
	}
	ip := net.ParseIP(a)
	if ip == nil || ip.To4() != nil || ip.To16()[0]&0xfe != 0x02 {
		return "", errors.New("informe um endereço da rede BuscaLogo (começa com 2 ou 3, como 200:…)")
	}
	return ip.String(), nil
}

func (s *Server) ownerRegister(w http.ResponseWriter, b ownerBody) {
	if s.ledger.Policy() == nil {
		writeErr(w, http.StatusServiceUnavailable, "o registro de domínios ainda não foi aberto")
		return
	}
	if !ledger.ValidDomain(b.Domain) {
		writeErr(w, http.StatusBadRequest, "nome inválido: use só letras sem acento, números e hífen")
		return
	}
	addr, err := s.addressOrSelf(b.Address)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	key, err := s.ownerKey()
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "%v", err)
		return
	}
	if _, err := s.ledger.SignAndApply(key, ledger.TypeRegister, b.Domain, ledger.Records{AAAA: []string{addr}}, nil); err != nil {
		writeUserErr(w, err)
		return
	}
	// O emissor devolve o registro original a quem já foi dono; depois de uma transferência ele
	// não vale mais.
	if d, err := s.ledger.Store().GetDNS(b.Domain); err != nil || d == nil || !bytes.Equal(d.Owner, key.Public().(ed25519.PublicKey)) {
		writeErr(w, http.StatusConflict, "%s já tem dono", b.Domain)
		return
	}
	s.ownerDone(w)
}

func (s *Server) ownerUpdate(w http.ResponseWriter, b ownerBody) {
	addr, err := s.addressOrSelf(b.Address)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	recs := ledger.Records{AAAA: []string{addr}}
	if d, err := s.ledger.Store().GetDNS(b.Domain); err == nil && d != nil {
		recs.TXT, recs.TTL = d.TXT, d.TTL
	}
	s.ownerSign(w, ledger.TypeUpdate, b.Domain, recs, nil)
}

func (s *Server) ownerTransfer(w http.ResponseWriter, b ownerBody) {
	to, err := hex.DecodeString(strings.TrimSpace(b.Key))
	if err != nil || len(to) != ed25519.PublicKeySize {
		writeErr(w, http.StatusBadRequest, "a chave de quem vai receber tem 64 letras e números")
		return
	}
	s.ownerSign(w, ledger.TypeTransfer, b.Domain, ledger.Records{}, to)
}

func (s *Server) ownerSign(w http.ResponseWriter, typ byte, domain string, recs ledger.Records, target []byte) {
	key, err := s.ownerKey()
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "%v", err)
		return
	}
	if _, err := s.ledger.SignAndApply(key, typ, domain, recs, target); err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	s.ownerDone(w)
}

func (s *Server) ownerDone(w http.ResponseWriter) {
	if s.p2pdomain != nil {
		s.p2pdomain.ForceSync()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) ownerCode(w http.ResponseWriter, _ ownerBody) {
	code, err := s.owner.RecoveryCode()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"codigo": code})
}

func (s *Server) ownerRecover(w http.ResponseWriter, b ownerBody) {
	if _, err := s.owner.Recover(b.Code, s.ownsAny); err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOwnerLookup(w http.ResponseWriter, r *http.Request) {
	if s.ledger == nil || s.ledger.Policy() == nil {
		writeErr(w, http.StatusServiceUnavailable, "o registro de domínios ainda não foi aberto")
		return
	}
	d := ledger.NormalizeDomain(r.URL.Query().Get("nome"))
	if !ledger.ValidDomain(d) {
		writeJSON(w, http.StatusOK, map[string]string{"dominio": d, "situacao": "invalido"})
		return
	}
	st, err := emissor.Lookup(s.ledger.Policy(), d)
	if err != nil {
		writeUserErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"dominio": d, "situacao": st})
}

// handleRegistryEvent recebe um evento já assinado (o emissor entrega aqui o que autorizou).
// Não exige senha: o ledger só aceita o que tiver as assinaturas certas, como na sincronização.
func (s *Server) handleRegistryEvent(w http.ResponseWriter, r *http.Request) {
	if s.ledger == nil || s.ledger.Policy() == nil {
		writeErr(w, http.StatusServiceUnavailable, "registry sem política de domínios")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "evento grande demais")
		return
	}
	if err := s.ledger.IngestHistorical(raw); err != nil {
		writeErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	s.ownerDone(w)
}
