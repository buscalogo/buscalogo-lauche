package emissor

import (
	"path/filepath"

	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/paths"
)

// Connect faz o ledger seguir a política de domínios e pedir autorização ao emissor nos
// registros novos. Sem política assinada, nada muda.
func Connect(eng *ledger.Engine) error {
	eng.SetGranter(RequestGrant)
	data, err := paths.Data()
	if err != nil {
		return err
	}
	return eng.LoadPolicy(filepath.Join(data, "politica-dominios.json"))
}
