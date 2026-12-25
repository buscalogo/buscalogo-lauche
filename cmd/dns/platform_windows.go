//go:build windows

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"buscalogo-agent/internal/ca"
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/coredns"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/navegador"
	"buscalogo-agent/internal/openurl"
	"buscalogo-agent/internal/paths"
	"buscalogo-agent/internal/process"
	"buscalogo-agent/internal/tray"
	"buscalogo-agent/internal/version"
	"buscalogo-agent/internal/winsvc"
	"buscalogo-agent/internal/yggdrasil"
)

const (
	serviceName = "BuscaLogoDNS"
	panelURL    = "http://127.0.0.1:9970"
)

// O mesmo executável é o serviço (SYSTEM, sem janela) e o ícone da bandeja (usuário).
type platformMode struct {
	service, panel *bool
}

func platformFlags() *platformMode {
	return &platformMode{
		service: flag.Bool("service", false, "executa como serviço do Windows"),
		panel:   flag.Bool("panel", false, "abre também a janela do painel"),
	}
}

func init() { yggdrasil.EmergencyKeyDisabled = true }

func newResolver(cfg *config.Config, buf *logx.Buffer) *coredns.Service {
	return coredns.NewEmbedded(cfg, buf)
}

func (m *platformMode) run(o clientOptions) bool {
	switch {
	case *m.service:
		logToFile()
		o.noTray = true
		o.noSetup = true // o instalador já configurou; se a pessoa desativar no painel, reiniciar não desfaz
		// O Firefox pode ter sido instalado depois do BuscaLogo.
		if err := navegador.EnableFirefox(); err != nil {
			log.Printf("ajuste do Firefox: %v", err)
		}
		if err := winsvc.Run(serviceName, func(stop <-chan struct{}) error {
			runClient(o, stop)
			return nil
		}); err != nil {
			log.Fatalf("serviço: %v", err)
		}
		return true
	case o.noTray:
		return false // desenvolvimento: daemon em primeiro plano, como Administrador
	default:
		runTray(*m.panel)
		return true
	}
}

// ---- serviço ----

// cappedFile recomeça o arquivo ao passar do limite: o log do serviço nunca enche o disco.
type cappedFile struct {
	f    *os.File
	size int64
}

const maxLogSize = 2 << 20

func (c *cappedFile) Write(p []byte) (int, error) {
	if c.size+int64(len(p)) > maxLogSize {
		if err := c.f.Truncate(0); err != nil {
			return 0, err
		}
		if _, err := c.f.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
		c.size = 0
	}
	n, err := c.f.Write(p)
	c.size += int64(n)
	return n, err
}

func logToFile() {
	dir, err := paths.Logs()
	if err != nil {
		return
	}
	f, err := os.Create(filepath.Join(dir, "buscalogo-dns.log"))
	if err != nil {
		return
	}
	log.SetFlags(log.LstdFlags)
	log.SetOutput(&cappedFile{f: f}) // o pacote log já serializa as escritas
}

func hiddenRun(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w (%s)", filepath.Base(name), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// platformBeforeSetup deixa o diretório de dados acessível só a SYSTEM e Administradores.
// ProgramData permite que qualquer usuário crie arquivos, e ali ficam a chave do nó e a
// configuração lida por um serviço privilegiado.
func platformBeforeSetup() error {
	home, err := paths.Home()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strings.ToLower(home), strings.ToLower(os.Getenv("ProgramData"))+`\`) {
		return fmt.Errorf("instale em Program Files antes de configurar (dados em %s)", home)
	}
	// Um atalho (junction) plantado antes da instalação levaria as permissões para outro lugar.
	if st, err := os.Lstat(home); err == nil && st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		if err := os.Remove(home); err != nil {
			return err
		}
		if err := os.Mkdir(home, 0o755); err != nil {
			return err
		}
	}
	icacls := filepath.Join(os.Getenv("SystemRoot"), "System32", "icacls.exe")
	if err := hiddenRun(icacls, home, "/setowner", "*S-1-5-32-544", "/T", "/L", "/C", "/Q"); err != nil {
		return err
	}
	if err := hiddenRun(icacls, home, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "/Q"); err != nil {
		return err
	}
	if entries, err := os.ReadDir(home); err == nil && len(entries) > 0 {
		return hiddenRun(icacls, filepath.Join(home, "*"), "/reset", "/T", "/L", "/C", "/Q")
	}
	return nil
}

func platformAfterSetup() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := winsvc.Install(serviceName, "BuscaLogo DNS",
		"Acesso aos sites .bl e .lo da rede BuscaLogo (malha Yggdrasil e DNS local).", exe, "-service"); err != nil {
		return err
	}
	return winsvc.Start(serviceName)
}

func platformBeforeTeardown() error { return winsvc.Remove(serviceName) }

// ---- bandeja ----

// openPanel mostra o painel em janela própria do Edge (já vem no Windows), sem manter
// outro programa na memória. Sem Edge, usa o navegador padrão.
func openPanel() {
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		edge := filepath.Join(os.Getenv(env), "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(edge); err != nil {
			continue
		}
		if exec.Command(edge, "--app="+panelURL, "--window-size=960,680").Start() == nil {
			return
		}
	}
	_ = openurl.Open(panelURL)
}

// remoteState guarda o que o serviço informa pela API local; a bandeja só lê daqui.
type remoteState struct {
	client http.Client

	mu        sync.Mutex
	status    remoteStatus
	domains   int
	domainsAt time.Time
}

type remoteStatus struct {
	Version  string `json:"version"`
	DNSMode  string `json:"dns_mode"`
	Services struct {
		Yggdrasil process.Status `json:"yggdrasil"`
		CoreDNS   process.Status `json:"coredns"`
		Gossip    struct {
			Addrs []string `json:"addrs"`
		} `json:"registry_gossip"`
	} `json:"services"`
}

func (r *remoteState) getJSON(path string, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, panelURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// refresh consulta o serviço; fora do ar, tudo volta a "parado".
func (r *remoteState) refresh() remoteStatus {
	var st remoteStatus
	if err := r.getJSON("/api/status", &st); err != nil {
		st = remoteStatus{}
		st.Services.Yggdrasil.State = process.StateStopped
		st.Services.CoreDNS.State = process.StateStopped
	}
	r.mu.Lock()
	r.status = st
	r.mu.Unlock()
	return st
}

func (r *remoteState) last() remoteStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

// domainCount muda pouco: consulta de 3 em 3 s só até aparecer o primeiro, depois a cada minuto.
func (r *remoteState) domainCount() int {
	r.mu.Lock()
	n, at := r.domains, r.domainsAt
	r.mu.Unlock()
	if n > 0 && time.Since(at) < time.Minute {
		return n
	}
	var body struct {
		Domains []json.RawMessage `json:"domains"`
	}
	if err := r.getJSON("/api/registry", &body); err != nil {
		return n
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.domains, r.domainsAt = len(body.Domains), time.Now()
	return r.domains
}

func (r *remoteState) post(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, panelURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

func runTray(withPanel bool) {
	trayExe, _ := os.Executable() // antes de o instalador renomear o arquivo em uso
	if withPanel {
		openPanel()
	}
	// Um ícone por sessão: abrir de novo pelo menu Iniciar só mostra o painel.
	name, _ := windows.UTF16PtrFromString(`Local\BuscaLogoDNSTray`)
	mutex, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		return // ERROR_ALREADY_EXISTS ou sem permissão
	}
	// Liberado ao sair do processo ou ao dar lugar à versão nova.

	r := &remoteState{}
	go func() {
		// O serviço se atualiza sozinho; o ícone acompanha abrindo o programa novo.
		for time.Sleep(time.Minute); ; time.Sleep(20 * time.Second) {
			if v := r.last().Version; v != "" && v != version.Version {
				windows.CloseHandle(mutex)
				if exec.Command(trayExe).Start() == nil {
					tray.QuitDNSClient()
				}
				return
			}
		}
	}()
	tray.RunDNSClient(tray.DNSClientOptions{
		PanelURL:    panelURL,
		HomeURL:     "https://buscalogo.bl/",
		ServiceMode: true,
		OpenPanel:   openPanel,
		YggStatus:   func() process.Status { return r.refresh().Services.Yggdrasil },
		DNSStatus:   func() process.Status { return r.last().Services.CoreDNS },
		MeshAddr: func() string {
			if a := r.last().Services.Gossip.Addrs; len(a) > 0 {
				return a[0]
			}
			return ""
		},
		DNSMode:        func() string { return r.last().DNSMode },
		Domains:        r.domainCount,
		TrustOK:        ca.SystemTrustInstalled,
		InstallTrust:   func() error { return r.post("/api/ca/install-trust") },
		RestartNetwork: func() { _ = r.post("/api/system/restart-network") },
	})
}
