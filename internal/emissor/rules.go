package emissor

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"buscalogo-agent/internal/ledger"
)

// DefaultLimit é quantos domínios cada chave pode registrar sem pedir liberação.
const DefaultLimit = 5

//go:embed reservados.txt
var defaultReserved string

// Rules é o que o responsável pelo emissor ajusta (arquivo regras.json, editado pelos comandos).
type Rules struct {
	Limit    int               `json:"limite_por_chave"`
	Limits   map[string]int    `json:"limites"`    // chave (hex) → limite próprio
	Reserved []string          `json:"reservados"` // nomes sem a terminação: valem em .bl e .lo
	Released map[string]string `json:"liberados"`  // domínio → chave (hex) autorizada
}

func rulesPath(dir string) string { return filepath.Join(dir, "regras.json") }

// LoadRules lê as regras; na primeira vez cria o arquivo com as padrão.
func LoadRules(dir string) (*Rules, error) {
	r := &Rules{Limit: DefaultLimit}
	b, err := os.ReadFile(rulesPath(dir))
	switch {
	case errors.Is(err, os.ErrNotExist):
		for _, line := range strings.Split(defaultReserved, "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				r.Reserved = append(r.Reserved, line)
			}
		}
		if err := r.Save(dir); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, r); err != nil {
			return nil, err
		}
	}
	if r.Limits == nil {
		r.Limits = map[string]int{}
	}
	if r.Released == nil {
		r.Released = map[string]string{}
	}
	return r, nil
}

func (r *Rules) Save(dir string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := rulesPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, rulesPath(dir))
}

func (r *Rules) limitFor(owner string) int {
	if n, ok := r.Limits[owner]; ok {
		return n
	}
	return r.Limit
}

// reservedFor diz se owner não pode registrar domain por ser um nome reservado.
func (r *Rules) reservedFor(domain, owner string) bool {
	if r.Released[domain] != "" {
		return !strings.EqualFold(r.Released[domain], owner)
	}
	name := strings.TrimSuffix(domain, filepath.Ext(domain))
	for _, n := range r.Reserved {
		if strings.EqualFold(name, n) {
			return true
		}
	}
	return false
}

func validName(domain string) bool { return ledger.ValidDomain(domain) }
