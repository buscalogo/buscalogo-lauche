//go:build windows

package singleinstance

import (
	"fmt"
	"os"
)

// Windows: best-effort lock via exclusive create; not as strong as flock but blocks casual doubles.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return func() {}, fmt.Errorf("outra instância já está usando este home (lock %s)", path)
		}
		return func() {}, err
	}
	_, _ = f.WriteString(fmt.Sprintf("%d\n", os.Getpid()))
	return func() {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
	}, nil
}
