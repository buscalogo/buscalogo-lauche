//go:build unix

package ca

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"buscalogo-agent/internal/system"
)

const systemTrustBasename = "buscalogo-root-ca"

type trustTarget struct {
	dir    string
	ext    string
	update []string
}

// files devolve o arquivo de cada uma das n raízes: buscalogo-root-ca, buscalogo-root-ca-2…
func (t *trustTarget) files(n int) []string {
	out := make([]string, n)
	for i := range out {
		name := systemTrustBasename
		if i > 0 {
			name = fmt.Sprintf("%s-%d", name, i+1)
		}
		out[i] = filepath.Join(t.dir, name+t.ext)
	}
	return out
}

// installedFiles lista as raízes BuscaLogo presentes no diretório de âncoras.
func (t *trustTarget) installedFiles() []string {
	matches, _ := filepath.Glob(filepath.Join(t.dir, systemTrustBasename+"*"))
	return matches
}

// hasRoots informa se todas as raízes de want estão no diretório. Sem nenhuma em want (binário
// sem raiz embutida), basta existir o primeiro arquivo.
func (t *trustTarget) hasRoots(want [][]byte) bool {
	if len(want) == 0 {
		_, err := os.Stat(t.files(1)[0])
		return err == nil
	}
	var all []byte
	for _, f := range t.installedFiles() {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		all = append(append(all, b...), '\n')
	}
	return containsRoots(all, want)
}

func detectTrustTarget() *trustTarget {
	switch {
	case dirExists("/etc/pki/ca-trust/source/anchors"):
		return &trustTarget{
			dir:    "/etc/pki/ca-trust/source/anchors",
			ext:    ".pem",
			update: []string{"update-ca-trust", "extract"},
		}
	case dirExists("/usr/local/share/ca-certificates") || dirExists("/usr/share/ca-certificates"):
		_ = os.MkdirAll("/usr/local/share/ca-certificates", 0o755)
		return &trustTarget{
			dir:    "/usr/local/share/ca-certificates",
			ext:    ".crt",
			update: []string{"update-ca-certificates"},
		}
	case dirExists("/etc/ca-certificates/trust-source/anchors"):
		return &trustTarget{
			dir:    "/etc/ca-certificates/trust-source/anchors",
			ext:    ".crt",
			update: []string{"trust", "extract-compat"},
		}
	case dirExists("/usr/share/pki/trust/anchors"):
		return &trustTarget{
			dir:    "/usr/share/pki/trust/anchors",
			ext:    ".pem",
			update: []string{"update-ca-certificates"},
		}
	default:
		return nil
	}
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// SystemTrustInstalled informa se todas as raízes embutidas estão instaladas no sistema.
func SystemTrustInstalled() bool {
	t := detectTrustTarget()
	if t == nil {
		return false
	}
	return t.hasRoots(EmbeddedRootsPEM())
}

type systemAppender interface {
	Write(p []byte) (int, error)
}

// InstallSystemTrust instala as raízes no trust store do sistema (exige privilégio), cada uma
// no próprio arquivo.
func InstallSystemTrust(buf systemAppender, rootsPEM ...[]byte) error {
	roots := splitRoots(rootsPEM...)
	if len(roots) == 0 {
		return fmt.Errorf("root PEM vazio")
	}
	t := detectTrustTarget()
	if t == nil {
		return fmt.Errorf("trust store do sistema não suportado nesta distro — baixe rootCA.pem e instale manualmente")
	}
	// Os arquivos são preparados já com o nome final, para copiar todos num comando só (cada
	// comando privilegiado pode pedir a senha).
	stage, err := os.MkdirTemp("", "buscalogo-root-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	targets := t.files(len(roots))
	cp := []string{"-f"}
	for i, target := range targets {
		tmp := filepath.Join(stage, filepath.Base(target))
		if err := os.WriteFile(tmp, roots[i], 0o644); err != nil {
			return err
		}
		cp = append(cp, tmp)
	}
	if _, err := system.RunPrivileged(buf, "cp", append(cp, t.dir)...); err != nil {
		return fmt.Errorf("instalar âncora CA: %w", err)
	}
	_, _ = system.RunPrivileged(buf, "chmod", append([]string{"644"}, targets...)...)
	if len(t.update) > 0 {
		if _, err := system.RunPrivileged(buf, t.update[0], t.update[1:]...); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(t.update, " "), err)
		}
	}
	// Snap/deb Firefox: usar CA do SO (sem depender de certutil).
	if _, err := InstallFirefoxEnterpriseRoots(buf); err != nil && buf != nil {
		_, _ = fmt.Fprintf(buf, "ca: firefox enterprise_roots (após SO): %v\n", err)
	}
	return nil
}

// UninstallSystemTrust remove todas as raízes BuscaLogo do trust store do sistema.
func UninstallSystemTrust(buf systemAppender) error {
	t := detectTrustTarget()
	if t == nil {
		return fmt.Errorf("trust store não suportado")
	}
	files := t.installedFiles()
	if len(files) == 0 {
		return nil
	}
	if _, err := system.RunPrivileged(buf, "rm", append([]string{"-f"}, files...)...); err != nil {
		return err
	}
	if len(t.update) > 0 {
		_, _ = system.RunPrivileged(buf, t.update[0], t.update[1:]...)
	}
	return nil
}

// EnsureRootFile is an alias for WriteRootFile.
func EnsureRootFile(destPath string, rootPEM []byte) error {
	return WriteRootFile(destPath, rootPEM)
}
