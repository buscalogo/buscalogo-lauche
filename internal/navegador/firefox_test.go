package navegador

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFirefoxLigaEDesliga(t *testing.T) {
	prev := firefoxPrefDirs
	t.Cleanup(func() { firefoxPrefDirs = prev })
	dir := filepath.Join(t.TempDir(), "defaults", "pref")
	firefoxPrefDirs = func() []string { return []string{dir} }

	if err := DisableFirefox(); err != nil {
		t.Fatalf("remover sem nada instalado: %v", err)
	}
	for range 2 {
		if err := EnableFirefox(); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "channel-prefs.js")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, firefoxFile)); string(b) != firefoxPrefs {
		t.Fatalf("conteúdo: %q", b)
	}
	if err := DisableFirefox(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, firefoxFile)); !os.IsNotExist(err) {
		t.Fatal("o ajuste continuou lá")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("removeu arquivo que não é nosso")
	}
}
