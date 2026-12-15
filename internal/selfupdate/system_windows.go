//go:build windows

package selfupdate

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"buscalogo-agent/internal/paths"
	"buscalogo-agent/internal/winsvc"
)

const (
	packageName = "pacote.exe"
	// Nome diferente do programa: o instalador encerra os processos buscalogo-dns.exe.
	helperName = "atualizador.exe"

	windowsService = "BuscaLogoDNS"
	windowsExe     = "buscalogo-dns.exe"
	windowsARP     = `Software\Microsoft\Windows\CurrentVersion\Uninstall\BuscaLogoDNS`
	// asideMark marca arquivos em uso que foram afastados para dar lugar aos novos.
	asideMark = ".antigo"
)

func installDir() (string, error) {
	pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(pf, "BuscaLogo DNS"), nil
}

func installedNormally() bool {
	return paths.IsProgramFilesInstall() && windows.GetCurrentProcessToken().IsElevated()
}

// cleanupLeftovers apaga o que estava em uso na troca anterior (o ícone da bandeja, por exemplo).
func cleanupLeftovers(updates string) {
	_ = os.Remove(filepath.Join(updates, helperName)) // falha, sem problema, se ainda estiver rodando
	dir, err := installDir()
	if err != nil {
		return
	}
	old, _ := filepath.Glob(filepath.Join(dir, "*"+asideMark+"*"))
	for _, f := range old {
		_ = os.Remove(f)
	}
}

func launchHelper(j Job) error {
	helper, jobFile, err := prepareHelper(j)
	if err != nil {
		return err
	}
	cmd := exec.Command(helper, "-apply-update", jobFile)
	cmd.Dir = j.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w (%s)", filepath.Base(name), err, strings.TrimSpace(string(out)))
	}
	return nil
}

type windowsSystem struct{}

func newSystem() system { return windowsSystem{} }

func (windowsSystem) backup(dir string) error {
	src, err := installDir()
	if err != nil {
		return err
	}
	return copyDir(src, dir, nil)
}

func (windowsSystem) install(pkg string) error { return run(pkg, "/S", "/ATUALIZAR") }

func (windowsSystem) restore(dir string) error {
	dst, err := installDir()
	if err != nil {
		return err
	}
	if err := winsvc.Stop(windowsService); err != nil {
		log.Printf("parar o serviço: %v", err)
	}
	// Um .exe em uso não pode ser sobrescrito, mas pode ser renomeado.
	aside := func(path string) error {
		err := os.Rename(path, fmt.Sprintf("%s%s%d", path, asideMark, time.Now().UnixNano()))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := copyDir(dir, dst, aside); err != nil {
		return err
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, windowsARP, registry.SET_VALUE|registry.WOW64_64KEY); err == nil {
		_ = k.SetStringValue("DisplayVersion", versionOf(dir))
		k.Close()
	}
	// Reinstala e inicia o serviço com a configuração da versão que voltou.
	if err := run(filepath.Join(dst, windowsExe), "-system-setup", "-update"); err != nil {
		log.Printf("reconfigurar o sistema: %v", err)
	}
	return winsvc.Start(windowsService)
}

// versionOf lê a versão da tarefa ao lado da cópia (só para a lista de programas do Windows).
func versionOf(saved string) string {
	j, err := readJob(filepath.Join(filepath.Dir(saved), "tarefa.json"))
	if err != nil {
		return ""
	}
	return j.From
}
