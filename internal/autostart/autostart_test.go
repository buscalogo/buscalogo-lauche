//go:build !windows

package autostart

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const doPacote = "[Desktop Entry]\nType=Application\nName=BuscaLogo Agent\nExec=/bin/true\n"

// ambiente devolve a entrada da pessoa e a do pacote, em pastas temporárias.
func ambiente(t *testing.T, pacote string) (pessoa, sistema string) {
	t.Helper()
	home, etc := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	os.Unsetenv("XDG_CONFIG_HOME") // vazia não é o mesmo que ausente para o systemd
	t.Setenv("XDG_CONFIG_DIRS", etc)
	pessoa = filepath.Join(home, ".config", "autostart", desktopEntryName)
	sistema = filepath.Join(etc, "autostart", desktopEntryName)
	if pacote != "" {
		grava(t, sistema, pacote)
	}
	return pessoa, sistema
}

func grava(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// inicia pergunta ao systemd, que lê estas pastas como a área de trabalho lê.
func inicia(t *testing.T) (sim, sabe bool) {
	t.Helper()
	const g = "/usr/lib/systemd/user-generators/systemd-xdg-autostart-generator"
	if _, err := os.Stat(g); err != nil {
		return false, false
	}
	out := t.TempDir()
	if b, err := exec.Command(g, out, out, out).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	l, _ := filepath.Glob(filepath.Join(out, "app-buscalogo*"))
	return len(l) > 0, true
}

func confere(t *testing.T, quando string, quer bool) {
	t.Helper()
	if IsEnabled() != quer {
		t.Errorf("%s: IsEnabled=%v", quando, !quer)
	}
	if sim, sabe := inicia(t); sabe && sim != quer {
		t.Errorf("%s: a sessão inicia o programa: %v", quando, sim)
	}
}

func TestDesligarComAEntradaDoPacote(t *testing.T) {
	pessoa, sistema := ambiente(t, doPacote)
	confere(t, "recém-instalado", true)
	for range 2 {
		if err := Disable(nil); err != nil {
			t.Fatal(err)
		}
		confere(t, "desligado", false)
	}
	if err := Enable(nil); err != nil {
		t.Fatal(err)
	}
	confere(t, "ligado de novo", true)
	if _, err := os.Stat(pessoa); err == nil {
		t.Error("sobrou uma entrada por cima da do pacote")
	}
	if b, _ := os.ReadFile(sistema); string(b) != doPacote {
		t.Error("mexeu na entrada do pacote")
	}
}

func TestSemAEntradaDoPacote(t *testing.T) {
	pessoa, _ := ambiente(t, "")
	confere(t, "sem entrada", false)
	if err := Enable(nil); err != nil {
		t.Fatal(err)
	}
	confere(t, "ligado", true)
	if err := Disable(nil); err != nil {
		t.Fatal(err)
	}
	confere(t, "desligado", false)
	if _, err := os.Stat(pessoa); err == nil {
		t.Error("sobrou a entrada")
	}
}

// Outros programas da área de trabalho também desligam a entrada, sem apagar o arquivo.
func TestEntradaDesligadaPorOutroPrograma(t *testing.T) {
	for _, linha := range []string{"Hidden=true", "X-GNOME-Autostart-enabled = false"} {
		pessoa, _ := ambiente(t, doPacote)
		grava(t, pessoa, doPacote+linha+"\n")
		if IsEnabled() {
			t.Errorf("%s: disse que está ligado", linha)
		}
		if err := Enable(nil); err != nil {
			t.Fatal(err)
		}
		confere(t, linha+", ligado de novo", true)
	}
	// Em outro grupo do arquivo, a linha não vale.
	pessoa, _ := ambiente(t, "")
	grava(t, pessoa, doPacote+"\n[Desktop Action x]\nHidden=true\n")
	confere(t, "outro grupo", true)
}

func TestPastaDeConfiguracaoDaPessoa(t *testing.T) {
	ambiente(t, doPacote)
	outra := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", outra)
	if err := Disable(nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(outra, "autostart", desktopEntryName)); !strings.Contains(string(b), "Hidden=true") {
		t.Errorf("%q", b)
	}
	confere(t, "desligado", false)
}
