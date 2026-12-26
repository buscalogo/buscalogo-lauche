//go:build !windows

package guarda

import (
	"os"
	"syscall"
)

// mantemDono deixa o arquivo novo com o dono do anterior. Só importa quando o programa roda como
// root na pasta de outra pessoa: sem isto ela não leria mais o próprio arquivo.
func mantemDono(anterior, novo string) {
	fi, err := os.Stat(anterior)
	if err != nil {
		return
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		_ = os.Lchown(novo, int(st.Uid), int(st.Gid)) // não segue um atalho posto no lugar
	}
}
