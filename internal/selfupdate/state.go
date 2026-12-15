package selfupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// maxAttempts é quantas vezes uma mesma versão é tentada antes de esperar a próxima.
const maxAttempts = 2

// record sobrevive à troca de versão: serviço e ajudante escrevem nele, nunca ao mesmo tempo.
type record struct {
	Attempts  map[string]int `json:"attempts,omitempty"`
	UpdatedAt time.Time      `json:"updated_at,omitempty"`
	Previous  string         `json:"previous,omitempty"`
	LastError string         `json:"last_error,omitempty"`
}

func recordPath(dir string) string { return filepath.Join(dir, "estado.json") }

func loadRecord(dir string) record {
	var r record
	if b, err := os.ReadFile(recordPath(dir)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	if r.Attempts == nil {
		r.Attempts = map[string]int{}
	}
	return r
}

func (r record) save(dir string) error { return writeJSON(recordPath(dir), r) }

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
