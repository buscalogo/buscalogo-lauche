//go:build unix

package ca

import (
	"fmt"
	"os/exec"

	"buscalogo-agent/internal/system"
)

// nssToolsPackages mapeia gerenciador de pacotes → comando que instala o certutil (NSS).
// Sem certutil não dá para gravar a rootCA no banco NSS do Chrome/Chromium/Brave/Edge.
var nssToolsPackages = []struct {
	manager string
	args    []string
}{
	{"apt-get", []string{"install", "-y", "libnss3-tools"}},
	{"dnf", []string{"install", "-y", "nss-tools"}},
	{"zypper", []string{"--non-interactive", "install", "mozilla-nss-tools"}},
	{"pacman", []string{"-S", "--noconfirm", "--needed", "nss"}},
}

// EnsureCertutil garante o certutil; se faltar, instala o pacote da distro (pede privilégio).
func EnsureCertutil(buf systemAppender) error {
	if _, err := exec.LookPath("certutil"); err == nil {
		return nil
	}
	for _, p := range nssToolsPackages {
		if !system.HasCommand(p.manager) {
			continue
		}
		logf(buf, "ca: certutil ausente — instalando com %s\n", p.manager)
		if out, err := system.RunPrivileged(buf, p.manager, p.args...); err != nil {
			return fmt.Errorf("%s %v: %w (%s)", p.manager, p.args, err, lastLine(out))
		}
		if _, err := exec.LookPath("certutil"); err != nil {
			return fmt.Errorf("pacote instalado com %s, mas certutil continua ausente", p.manager)
		}
		return nil
	}
	return fmt.Errorf("certutil ausente e nenhum gerenciador de pacotes conhecido (apt-get/dnf/zypper/pacman)")
}
