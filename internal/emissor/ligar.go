package emissor

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/paths"
)

var errNoPolicy = errors.New("sem política de domínios")

// Connect faz o ledger seguir a política de domínios e pedir autorização ao emissor nos
// registros novos. Sem política assinada, nada muda.
func Connect(eng *ledger.Engine) error {
	eng.SetGranter(RequestGrant)
	data, err := paths.Data()
	if err != nil {
		return err
	}
	err = eng.LoadPolicy(filepath.Join(data, "politica-dominios.json"))
	go follow(eng) // mesmo se falhou: a política vale, e a rede traz os registros novos
	return err
}

// follow busca os registros novos direto no emissor. Registries de antes da política repassam o
// registro sem a autorização, e os outros computadores o recusariam.
func follow(eng *ledger.Engine) {
	for next := 0; ; {
		wait := time.Minute // a malha pode ainda não ter subido
		if n, err := pull(eng, next); err == nil {
			next, wait = n, 10*time.Minute
		}
		time.Sleep(wait)
	}
}

// pull aplica as emissões a partir da posição from e devolve a posição seguinte.
func pull(eng *ledger.Engine, from int) (int, error) {
	p := eng.Policy()
	if p == nil {
		return from, errNoPolicy
	}
	var list []json.RawMessage
	if err := call(p, fmt.Sprintf("/api/eventos?desde=%d", from), nil, &list); err != nil {
		return from, err
	}
	raws := make([][]byte, len(list))
	for i, e := range list {
		raws[i] = e
	}
	eng.IngestHistoricalBatch(raws) // cada evento é conferido; o que já existe é ignorado
	return from + len(list), nil
}
