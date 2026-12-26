package singleinstance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrInUse diz que outro processo já usa a mesma pasta de dados.
var ErrInUse = errors.New("outra instância já está usando este home")

// Lock acquires an exclusive lock under home/data/instance.lock.
// A second process in the same home fails fast (prevents dual Ygg with the same key).
// The returned unlock should be deferred; the process may also keep the lock until exit.
func Lock(home string) (unlock func(), err error) {
	if home == "" {
		return func() {}, fmt.Errorf("home vazio")
	}
	dir := filepath.Join(home, "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return func() {}, err
	}
	path := filepath.Join(dir, "instance.lock")
	return lockFile(path)
}
