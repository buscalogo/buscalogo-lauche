//go:build linux

package couchdb

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/process"
)

// O Erlang solta o epmd do grupo de processos: parar o CouchDB precisa encerrá-lo à parte, e só o
// dele. Tudo aqui é de mentira e fica na pasta temporária.
func TestPararEncerraOEpmd(t *testing.T) {
	dorme, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sem o comando sleep")
	}
	prog, err := os.ReadFile(dorme)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	monta := func() string {
		root := t.TempDir()
		for _, d := range []string{"bin", "lib", "share", "releases", "erts-1.2/bin"} {
			if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for f, b := range map[string][]byte{"bin/couchdb": nil, "releases/start_erl.data": nil, "erts-1.2/bin/epmd": prog} {
			if err := os.WriteFile(filepath.Join(root, f), b, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}
	// Como o de verdade, ele fica solto: quem o inicia sai logo.
	liga := func(root string) int {
		out, err := exec.Command("sh", "-c", `"$0" 60 >/dev/null 2>&1 & echo $!`, root+"/bin/../erts-1.2/bin/epmd").Output()
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = exec.Command("kill", "-9", strconv.Itoa(pid)).Run() })
		return pid
	}
	vivo := func(pid int) bool {
		b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		return strings.Contains(string(b), "epmd")
	}

	nosso, alheio := monta(), monta()
	antes := bundledReleasePath
	bundledReleasePath = nosso
	t.Cleanup(func() { bundledReleasePath = antes })
	s := New(config.Default(), logx.NewBuffer(16))
	if root, err := s.ReleaseRoot(); err != nil || root != nosso {
		t.Fatalf("o teste usaria outro CouchDB: %q %v", root, err)
	}
	a, b := liga(nosso), liga(alheio)
	for i := 0; i < 50 && !(vivo(a) && vivo(b)); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !vivo(a) || !vivo(b) {
		t.Fatal("os epmd de mentira não começaram")
	}
	s.proc = process.New(process.Options{Name: "CouchDB", Binary: filepath.Join(nosso, "bin", "couchdb"), LogBuf: logx.NewBuffer(16)})
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if vivo(a) {
		t.Error("o epmd deste CouchDB continuou no ar")
	}
	if !vivo(b) {
		t.Error("encerrou o epmd de outro programa")
	}
}
