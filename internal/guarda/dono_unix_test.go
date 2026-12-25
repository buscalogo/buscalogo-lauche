//go:build !windows

package guarda

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Precisa de root (ou de "unshare --map-auto --map-root-user"); sem isso é pulado.
func TestGravaMantemODono(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a")
	if err := os.WriteFile(p, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(p, 1000, 1000); err != nil || os.Geteuid() != 0 {
		t.Skip("sem permissão para trocar o dono")
	}
	if err := Grava(p, []byte("2")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st := fi.Sys().(*syscall.Stat_t); st.Uid != 1000 || fi.Mode().Perm() != 0o600 {
		t.Errorf("dono %d, modo %o", st.Uid, fi.Mode().Perm())
	}
}
