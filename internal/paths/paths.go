package paths

import (
	"os"
	"path/filepath"
	"strings"
)

const envHome = "BUSCALOGO_HOME"

// isSystemPath retorna true se o binário está em um diretório de sistema
// (ex: /usr, /opt, /bin), onde o usuário normal não tem permissão de escrita.
func isSystemPath(p string) bool {
	p = filepath.Clean(p)
	prefixes := []string{"/usr/", "/usr/local/", "/opt/", "/bin/", "/sbin/"}
	for _, prefix := range prefixes {
		if strings.HasPrefix(p, prefix) || p == strings.TrimSuffix(prefix, "/") {
			return true
		}
	}
	return false
}

func isDaemonBinary(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	return name == "buscalogo-agentd" ||
		strings.HasPrefix(name, "buscalogo-agentd") ||
		name == "buscalogo-dnsd" ||
		name == "buscalogo-registry" ||
		strings.HasPrefix(name, "buscalogo-registry")
}

func userDataHome() (string, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(userHome, ".buscalogo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func homeDir() (string, error) {
	if v := os.Getenv(envHome); v != "" {
		if err := os.MkdirAll(v, 0o755); err != nil {
			return "", err
		}
		return v, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	// MSI / Program Files → ProgramData\BuscaLogo (mesmo layout que o serviço).
	if dir, ok := machineInstallDataDir(exe); ok {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		return dir, nil
	}
	// Daemon e instalações em /opt usam ~/.buscalogo — evita paths longos
	// (ex.: unix socket do Yggdrasil) e problemas de permissão em /opt.
	if isSystemPath(exe) || isDaemonBinary(filepath.Base(exe)) {
		return userDataHome()
	}
	return filepath.Dir(exe), nil
}

// DaemonExecutable resolves buscalogo-agentd beside the current binary.
// Falls back to the current executable for legacy single-binary installs.
func DaemonExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	base := filepath.Base(exe)
	if isDaemonBinary(base) {
		return exe, nil
	}
	dir := filepath.Dir(exe)
	for _, name := range []string{"buscalogo-agentd.exe", "buscalogo-agentd"} {
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return exe, nil
}

func sub(name string) (string, error) {
	base, err := homeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func Home() (string, error)  { return homeDir() }
func Data() (string, error)  { return sub("data") }
func Bin() (string, error)   { return sub(filepath.Join("data", "bin")) }
func Cache() (string, error) { return sub(filepath.Join("data", "cache")) }
func Logs() (string, error)  { return sub(filepath.Join("data", "logs")) }

// Certs é o diretório de certificados HTTPS dos sites .bl (prep. CA).
func Certs() (string, error) { return sub(filepath.Join("data", "certs")) }

func ConfigFile() (string, error) {
	d, err := Data()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.yaml"), nil
}

func SitesHostsFile() (string, error) {
	d, err := Data()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "sites.hosts"), nil
}

func Join(first string, more ...string) string {
	return filepath.Join(append([]string{first}, more...)...)
}

// IsDebInstall retorna true quando o daemon está instalado em /opt/buscalogo (.deb Agent).
func IsDebInstall() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return false
	}
	dir := filepath.Clean(filepath.Dir(exe))
	return dir == "/opt/buscalogo" || strings.HasPrefix(dir, "/opt/buscalogo/")
}

const installFlavorMarker = "/opt/buscalogo/.install-flavor"

// IsAgentServerDebInstall retorna true quando o Agent foi instalado pelo .deb server (systemd).
func IsAgentServerDebInstall() bool {
	if !IsDebInstall() {
		return false
	}
	b, err := os.ReadFile(installFlavorMarker)
	if err != nil {
		// Fallback: unit systemd presente sem marker (instalações manuais).
		if _, err := os.Stat("/lib/systemd/system/buscalogo-agent.service"); err == nil {
			return true
		}
		return false
	}
	return strings.TrimSpace(string(b)) == "server"
}

// IsRegistryDebInstall retorna true quando o registry está em /opt/buscalogo-registry (.deb).
func IsRegistryDebInstall() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return false
	}
	dir := filepath.Clean(filepath.Dir(exe))
	return dir == "/opt/buscalogo-registry" || strings.HasPrefix(dir, "/opt/buscalogo-registry/")
}

// UpdatesDir é ~/.buscalogo/updates (cache de pacotes .deb baixados).
func UpdatesDir() (string, error) {
	return sub("updates")
}
