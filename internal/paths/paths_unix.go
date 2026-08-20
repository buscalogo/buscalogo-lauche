//go:build !windows

package paths

import (
	"os"
	"path/filepath"
	"strings"
)

// machineInstallDataDir maps packaged Linux installs to their system data home
// so a bare exec (without BUSCALOGO_HOME) does not fall back to ~/.buscalogo and
// spawn a second Yggdrasil with the same mesh identity.
func machineInstallDataDir(exe string) (string, bool) {
	dir := filepath.Clean(filepath.Dir(exe))
	switch dir {
	case "/opt/buscalogo-registry":
		return "/var/lib/buscalogo-registry", true
	case "/opt/buscalogo":
		// Server .deb marks flavor; desktop keeps ~/.buscalogo via userDataHome.
		if isAgentServerFlavorMarker() {
			return "/var/lib/buscalogo-agent", true
		}
	}
	return "", false
}

func isAgentServerFlavorMarker() bool {
	b, err := os.ReadFile(installFlavorMarker)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(b)) == "server"
}

// IsProgramFilesInstall is always false outside Windows.
func IsProgramFilesInstall() bool { return false }
