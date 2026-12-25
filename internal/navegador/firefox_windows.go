//go:build windows

package navegador

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// firefoxPrefDirs lista as instalações em Program Files. As feitas só para um usuário ficam de
// fora: a pasta é dele, e o serviço (SYSTEM) não deve escrever onde outra conta controla.
var firefoxPrefDirs = func() []string {
	roots := []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")}
	var found []string
	for _, r := range roots {
		if r != "" {
			found = append(found, filepath.Join(r, "Mozilla Firefox"))
		}
	}
	const base = `SOFTWARE\Mozilla\Mozilla Firefox`
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, base, registry.READ|view)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, n := range names {
			m, err := registry.OpenKey(registry.LOCAL_MACHINE, base+`\`+n+`\Main`, registry.READ|view)
			if err != nil {
				continue
			}
			if dir, _, err := m.GetStringValue("Install Directory"); err == nil {
				found = append(found, filepath.Clean(dir))
			}
			m.Close()
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, dir := range found {
		low := strings.ToLower(dir)
		inside := false
		for _, r := range roots {
			inside = inside || r != "" && strings.HasPrefix(low, strings.ToLower(r)+`\`)
		}
		if !inside || seen[low] {
			continue
		}
		seen[low] = true
		if _, err := os.Stat(filepath.Join(dir, "firefox.exe")); err == nil {
			out = append(out, filepath.Join(dir, "defaults", "pref"))
		}
	}
	return out
}
