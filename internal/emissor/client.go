package emissor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"buscalogo-agent/internal/ledger"
)

var client = &http.Client{Timeout: 20 * time.Second}

// call tenta os endereços da política em ordem. Uma resposta do emissor, mesmo negativa, encerra.
// Não precisa de HTTPS: a malha já cifra, e o que vale é a assinatura, conferida pelo ledger.
func call(p *ledger.Policy, path string, body []byte, out any) error {
	var last error
	for _, base := range p.IssuerURLs {
		var resp *http.Response
		var err error
		if body == nil {
			resp, err = client.Get(strings.TrimRight(base, "/") + path)
		} else {
			resp, err = client.Post(strings.TrimRight(base, "/")+path, "application/json", bytes.NewReader(body))
		}
		if err != nil {
			last = err
			continue
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20)) // a lista de emissões cresce com a rede
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			var e struct {
				Message string `json:"erro"`
			}
			if json.Unmarshal(b, &e) == nil && e.Message != "" {
				return &Refusal{resp.StatusCode, e.Message}
			}
			last = fmt.Errorf("emissor respondeu %s", resp.Status)
			continue
		}
		return json.Unmarshal(b, out)
	}
	if last == nil {
		last = errors.New("política sem endereço do emissor")
	}
	return &offline{last}
}

// offline mostra uma frase simples; a causa técnica fica em Unwrap, para o log.
type offline struct{ cause error }

func (o *offline) Error() string { return "o registro de domínios está fora do ar; tente mais tarde" }
func (o *offline) Unwrap() error { return o.cause }

// RequestGrant pede a autorização para um REGISTER já assinado pelo dono. Se o nome já era dele
// por um pedido anterior que não chegou a ser aplicado aqui, ev passa a ser aquele pedido.
func RequestGrant(p *ledger.Policy, ev *ledger.DomainEvent) (*ledger.Grant, error) {
	body, err := ev.Marshal()
	if err != nil {
		return nil, err
	}
	var got ledger.DomainEvent
	if err := call(p, "/api/pedido", body, &got); err != nil {
		return nil, err
	}
	if got.Grant == nil || got.Domain != ev.Domain || !bytes.Equal(got.OwnerPubkey, ev.OwnerPubkey) {
		return nil, errors.New("resposta inesperada do emissor")
	}
	*ev = got
	return got.Grant, nil
}

// Lookup pergunta ao emissor a situação de um nome.
func Lookup(p *ledger.Policy, domain string) (string, error) {
	var out struct {
		Situation string `json:"situacao"`
	}
	err := call(p, "/api/dominio/"+url.PathEscape(domain), nil, &out)
	return out.Situation, err
}
