// Package navegador ensina os navegadores a tratar .bl e .lo como sites.
//
// O navegador decide se o texto digitado é site ou pesquisa antes de consultar o DNS, por uma
// lista própria de terminações. Só o Firefox permite acrescentar terminações por configuração.
package navegador

import (
	"errors"
	"os"
	"path/filepath"
)

// São valores iniciais, não políticas: o Firefox não passa a dizer que é gerenciado por uma
// organização, e a pessoa ainda pode mudar em about:config.
const firefoxPrefs = `// BuscaLogo: .bl e .lo digitados na barra abrem o site em vez de pesquisar.
pref("browser.fixup.domainsuffixwhitelist.bl", true);
pref("browser.fixup.domainsuffixwhitelist.lo", true);
`

const firefoxFile = "buscalogo.js"

// EnableFirefox grava o ajuste (exige root/Administrador). Vale ao reabrir o Firefox.
func EnableFirefox() error {
	var errs []error
	for _, dir := range firefoxPrefDirs() {
		errs = append(errs, enableIn(dir))
	}
	return errors.Join(errs...)
}

// DisableFirefox remove só o arquivo criado por EnableFirefox.
func DisableFirefox() error {
	var errs []error
	for _, dir := range firefoxPrefDirs() {
		if err := os.Remove(filepath.Join(dir, firefoxFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func enableIn(dir string) error {
	path := filepath.Join(dir, firefoxFile)
	if b, err := os.ReadFile(path); err == nil && string(b) == firefoxPrefs {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(firefoxPrefs), 0o644); err != nil {
		return err
	}
	return os.Chmod(path, 0o644) // o umask do instalador pode ser mais fechado
}
