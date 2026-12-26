package autostart

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"buscalogo-agent/internal/logx"
)

const desktopEntryName = "buscalogo-agent.desktop"

// IsEnabled diz se a sessão da pessoa inicia o programa. Vale o primeiro arquivo encontrado, como
// na área de trabalho: o da pessoa e, sem ele, o que o pacote instala em /etc/xdg/autostart.
func IsEnabled() bool {
	path, err := desktopPath()
	if err != nil {
		return false
	}
	if b, err := os.ReadFile(path); err == nil {
		return entradaLigada(string(b))
	}
	return doSistema()
}

// doSistema diz se há uma entrada ligada para todos os usuários, que só um arquivo de mesmo nome na
// pasta da pessoa desliga.
func doSistema() bool {
	dirs := os.Getenv("XDG_CONFIG_DIRS")
	if dirs == "" {
		dirs = "/etc/xdg"
	}
	for _, d := range filepath.SplitList(dirs) {
		if b, err := os.ReadFile(filepath.Join(d, "autostart", desktopEntryName)); err == nil {
			return entradaLigada(string(b))
		}
	}
	return false
}

func entradaLigada(texto string) bool {
	grupo := ""
	for _, l := range strings.Split(texto, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			grupo = l
		}
		k, v, _ := strings.Cut(l, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if grupo == "[Desktop Entry]" && (k == "Hidden" && v == "true" || k == "X-GNOME-Autostart-enabled" && v == "false") {
			return false
		}
	}
	return true
}

// Enable liga o início com o sistema. Se o pacote já tem uma entrada, basta tirar a da pessoa, que a
// desligava; senão, cria uma na sessão da pessoa.
func Enable(buf *logx.Buffer) error {
	if doSistema() {
		return apagaDaPessoa(buf)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("caminho do executável: %w", err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return err
	}
	exeDir := filepath.Dir(exe)

	dir, err := autostartDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	iconPath := findIcon(exeDir)

	path := filepath.Join(dir, desktopEntryName)
	content := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=BuscaLogo Agent
Exec=%s
Terminal=false
Icon=%s
Comment=BuscaLogo Agent — launcher automático
X-GNOME-Autostart-enabled=true
`, exe, iconPath)

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}
	if buf != nil {
		buf.Infof("autostart", "entrada de autostart criada em %s", path)
	}
	return nil
}

// findIcon localiza o arquivo PNG do logo junto ao binário, ou usa o nome
// do ícone de sistema "buscalogo-agent" como fallback.
func findIcon(exeDir string) string {
	candidates := []string{
		filepath.Join(exeDir, "buscalogo-agent.png"),
		filepath.Join(exeDir, "..", "share", "icons", "buscalogo-agent.png"),
		"/opt/buscalogo/buscalogo-agent.png",
		"/usr/share/icons/buscalogo-agent.png",
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return "buscalogo-agent"
}

// Disable desliga o início com o sistema. A entrada do pacote é de todos os usuários: para esta
// pessoa, um arquivo de mesmo nome com Hidden=true a desliga.
func Disable(buf *logx.Buffer) error {
	if !doSistema() {
		return apagaDaPessoa(buf)
	}
	path, err := desktopPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	const desligada = "[Desktop Entry]\nType=Application\nName=BuscaLogo Agent\nHidden=true\n"
	if err := os.WriteFile(path, []byte(desligada), 0o644); err != nil {
		return err
	}
	if buf != nil {
		buf.Infof("autostart", "início com o sistema desligado em %s", path)
	}
	return nil
}

func apagaDaPessoa(buf *logx.Buffer) error {
	path, err := desktopPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if buf != nil {
		buf.Infof("autostart", "entrada de autostart da pessoa removida")
	}
	return nil
}

func autostartDir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "autostart"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "autostart"), nil
}

func desktopPath() (string, error) {
	dir, err := autostartDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, desktopEntryName), nil
}
