//go:build linux

package selfupdate

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	packageName = "pacote.deb"
	helperName  = "atualizador"

	linuxInstallDir = "/opt/buscalogo-dns"
	linuxUnit       = "buscalogo-dns.service"
	linuxUnitFile   = "/lib/systemd/system/" + linuxUnit
	linuxData       = "/var/lib/buscalogo-dns"
)

func installedNormally() bool {
	exe, err := os.Executable()
	if err != nil || filepath.Dir(exe) != linuxInstallDir || os.Geteuid() != 0 {
		return false
	}
	_, err = os.Stat("/run/systemd/system")
	return err == nil
}

func cleanupLeftovers(dir string) { _ = os.Remove(filepath.Join(dir, helperName)) }

// launchHelper usa uma unidade própria: filho deste serviço morreria junto quando o pacote o reinicia.
func launchHelper(j Job) error {
	helper, jobFile, err := prepareHelper(j)
	if err != nil {
		return err
	}
	return run("systemd-run", "--unit=buscalogo-dns-atualizacao", "--collect", "--quiet", helper, "-apply-update", jobFile)
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=l", "BUSCALOGO_HOME="+linuxData)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w (%s)", filepath.Base(name), err, strings.TrimSpace(string(out)))
	}
	return nil
}

type linuxSystem struct{}

func newSystem() system { return linuxSystem{} }

func (linuxSystem) backup(dir string) error {
	if err := copyDir(linuxInstallDir, filepath.Join(dir, "opt"), nil); err != nil {
		return err
	}
	return copyFile(linuxUnitFile, filepath.Join(dir, linuxUnit))
}

func (linuxSystem) install(pkg string) error {
	// Espera outra instalação em andamento (atualizações do próprio sistema) em vez de falhar.
	return run("apt-get", "install", "-y", "--no-install-recommends", "-o", "DPkg::Lock::Timeout=600",
		"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold", pkg)
}

func (linuxSystem) restore(dir string) error {
	_ = run("systemctl", "stop", linuxUnit)
	if err := copyDir(filepath.Join(dir, "opt"), linuxInstallDir, nil); err != nil {
		return err
	}
	if err := copyFile(filepath.Join(dir, linuxUnit), linuxUnitFile); err != nil {
		return err
	}
	if err := run(filepath.Join(linuxInstallDir, "buscalogo-dnsd"), "-system-setup", "-update"); err != nil {
		log.Printf("reconfigurar o sistema: %v", err)
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	return run("systemctl", "restart", linuxUnit)
}
