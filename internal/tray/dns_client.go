package tray

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/openurl"
	"buscalogo-agent/internal/process"

	"fyne.io/systray"
)

// DNSClientOptions liga a bandeja do buscalogo-dns ao processo, por callbacks:
// a bandeja só mostra estado e dispara ações, sem conhecer os serviços.
type DNSClientOptions struct {
	PanelURL string
	HomeURL  string // site de entrada da rede, ex.: https://buscalogo.bl/
	Buf      *logx.Buffer

	YggStatus func() process.Status
	DNSStatus func() process.Status
	MeshAddr  func() string // IPv6 Ygg quando o TUN está de pé ("" = fora da malha)
	Domains   func() int    // domínios .bl/.lo conhecidos pelo ledger local
	DNSMode   func() string // "system" quando o SO consulta o resolver local

	// TrustOK informa se a rootCA já é confiável (SO + navegadores).
	TrustOK func() bool
	// InstallTrust instala a rootCA (pode pedir senha de administrador).
	InstallTrust func() error
	// RestartNetwork reinicia mesh + DNS.
	RestartNetwork func()
	OnQuit         func()

	// OpenPanel abre o painel; nil = navegador padrão em PanelURL.
	OpenPanel func()
	// ServiceMode: a rede roda em um serviço do sistema e sair só fecha o ícone.
	ServiceMode bool
}

// DNSClientHeadline resume o estado em uma linha (título do menu e tooltip).
func DNSClientHeadline(yggRunning, dnsRunning bool, meshAddr, dnsMode string, domains int) (text string, connected bool) {
	switch {
	case !yggRunning:
		return "Parado — clique em Consertar", false
	case meshAddr == "":
		return "Conectando…", false
	case !dnsRunning:
		return "Com problema — clique em Consertar", false
	case dnsMode != "system":
		return "Desligado — abra a situação para ligar", false
	case domains == 0:
		return "Conectado — buscando sites…", true
	}
	return fmt.Sprintf("Funcionando — %d sites na rede", domains), true
}

// DesktopAvailable indica se há sessão gráfica para mostrar a bandeja.
// Em servidor/SSH (sem DISPLAY nem Wayland) o cliente roda sem bandeja.
func DesktopAvailable() bool {
	if runtime.GOOS != "linux" {
		return true
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

var dnsClientQuitAsked atomic.Bool

// RunDNSClient mostra a bandeja do buscalogo-dns e bloqueia até o usuário sair
// (ou até QuitDNSClient). Deve rodar na goroutine principal.
// Devolve false se a bandeja terminou sem ninguém pedir (ambiente sem suporte):
// nesse caso o processo deve continuar rodando sem bandeja.
func RunDNSClient(o DNSClientOptions) (quitAsked bool) {
	defer func() {
		if r := recover(); r != nil {
			if o.Buf != nil {
				o.Buf.Errorf("tray", "bandeja falhou (panic): %v", r)
			}
			quitAsked = dnsClientQuitAsked.Load()
		}
	}()
	t := &dnsClientTray{o: o}
	systray.Run(t.onReady, func() {
		if o.OnQuit != nil {
			o.OnQuit()
		}
	})
	return dnsClientQuitAsked.Load()
}

// QuitDNSClient fecha a bandeja (ex.: ao receber SIGTERM).
func QuitDNSClient() {
	dnsClientQuitAsked.Store(true)
	systray.Quit()
}

type dnsClientTray struct {
	o DNSClientOptions

	trustMu      sync.Mutex
	trustOK      bool
	trustChecked time.Time
	trustBusy    bool
}

func (t *dnsClientTray) onReady() {
	systray.SetIcon(iconBytes(false))
	systray.SetTitle("BuscaLogo DNS")
	systray.SetTooltip("BuscaLogo DNS — iniciando")

	mHead := systray.AddMenuItem("BuscaLogo DNS — iniciando…", "Estado da conexão com a rede BuscaLogo")
	mHead.Disable()
	if !t.o.ServiceMode {
		systray.AddSeparator()
	}
	mYgg := systray.AddMenuItem("Rede (Yggdrasil): …", "Malha que leva até os sites .bl/.lo")
	mYgg.Disable()
	mDNS := systray.AddMenuItem("DNS .bl/.lo: …", "Resolver local dos domínios da rede")
	mDNS.Disable()
	mCert := systray.AddMenuItem("Certificado: …", "rootCA BuscaLogo — HTTPS dos sites sem aviso")
	mCert.Disable()
	systray.AddSeparator()
	mHome := systray.AddMenuItem("Abrir o BuscaLogo", "Abre o buscador da rede no navegador")
	mPanel := systray.AddMenuItem("Ver situação", "Mostra se está tudo funcionando")
	systray.AddSeparator()
	mInstall := systray.AddMenuItem("Instalar certificado no sistema", "Instala a rootCA no sistema e nos navegadores (pede senha de administrador)")
	mRestart := systray.AddMenuItem("Consertar conexão", "Religa a rede BuscaLogo")
	if t.o.ServiceMode {
		// Usuário final: o resumo no topo basta; o instalador já cuidou do certificado.
		mYgg.Hide()
		mDNS.Hide()
		mCert.Hide()
		mInstall.Hide()
	}
	systray.AddSeparator()
	quitTitle, quitHint := "Sair", "Encerra o BuscaLogo DNS — os sites .bl/.lo deixam de abrir"
	if t.o.ServiceMode {
		quitTitle, quitHint = "Fechar este ícone (continua funcionando)", "Fecha só este ícone — os sites .bl/.lo continuam abrindo"
	}
	mQuit := systray.AddMenuItem(quitTitle, quitHint)

	go t.refreshLoop(mHead, mYgg, mDNS, mCert, mInstall)

	go func() {
		for {
			select {
			case <-mHome.ClickedCh:
				if t.o.HomeURL != "" {
					_ = openurl.Open(t.o.HomeURL)
				}
			case <-mPanel.ClickedCh:
				if t.o.OpenPanel != nil {
					t.o.OpenPanel()
				} else {
					_ = openurl.Open(t.o.PanelURL)
				}
			case <-mInstall.ClickedCh:
				go t.installTrust(mCert, mInstall)
			case <-mRestart.ClickedCh:
				if t.o.RestartNetwork != nil {
					t.logf("reiniciando rede pela bandeja")
					go t.o.RestartNetwork()
				}
			case <-mQuit.ClickedCh:
				t.logf("encerrando pela bandeja")
				QuitDNSClient()
				return
			}
		}
	}()
}

func (t *dnsClientTray) logf(format string, args ...any) {
	if t.o.Buf != nil {
		t.o.Buf.Infof("tray", format, args...)
	}
}

func (t *dnsClientTray) installTrust(mCert, mInstall *systray.MenuItem) {
	if t.o.InstallTrust == nil {
		return
	}
	t.trustMu.Lock()
	if t.trustBusy {
		t.trustMu.Unlock()
		return
	}
	t.trustBusy = true
	t.trustMu.Unlock()

	mInstall.Disable()
	mCert.SetTitle("Certificado: instalando…")
	t.logf("instalando certificado pela bandeja")
	err := t.o.InstallTrust()
	if err != nil && t.o.Buf != nil {
		t.o.Buf.Warnf("tray", "instalar certificado: %v", err)
	}

	t.trustMu.Lock()
	t.trustBusy = false
	t.trustChecked = time.Time{} // força nova consulta no próximo ciclo
	t.trustMu.Unlock()
	mInstall.Enable()
}

// trustState consulta a confiança da CA no máximo a cada 30s (a checagem executa certutil).
func (t *dnsClientTray) trustState() (ok, busy bool) {
	t.trustMu.Lock()
	defer t.trustMu.Unlock()
	if t.trustBusy {
		return t.trustOK, true
	}
	if t.o.TrustOK != nil && time.Since(t.trustChecked) > 30*time.Second {
		t.trustOK = t.o.TrustOK()
		t.trustChecked = time.Now()
	}
	return t.trustOK, false
}

func (t *dnsClientTray) refreshLoop(mHead, mYgg, mDNS, mCert, mInstall *systray.MenuItem) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	var lastConnected *bool
	lastHead := ""
	for {
		var ys, ds process.Status
		if t.o.YggStatus != nil {
			ys = t.o.YggStatus()
		}
		if t.o.DNSStatus != nil {
			ds = t.o.DNSStatus()
		}
		addr, mode, domains := "", "", 0
		if t.o.MeshAddr != nil {
			addr = t.o.MeshAddr()
		}
		if t.o.DNSMode != nil {
			mode = t.o.DNSMode()
		}
		if t.o.Domains != nil {
			domains = t.o.Domains()
		}

		head, connected := DNSClientHeadline(ys.State == process.StateRunning, ds.State == process.StateRunning, addr, mode, domains)
		if head != lastHead {
			mHead.SetTitle(head)
			systray.SetTooltip("BuscaLogo DNS — " + head)
			lastHead = head
		}
		mYgg.SetTitle("Rede (Yggdrasil): " + label(string(ys.State)))
		dnsLabel := label(string(ds.State))
		if ds.State == process.StateRunning && mode != "system" {
			dnsLabel += " (só local — o sistema não usa)"
		}
		mDNS.SetTitle("DNS .bl/.lo: " + dnsLabel)

		if ok, busy := t.trustState(); !busy {
			if ok {
				mCert.SetTitle("Certificado: instalado")
				mInstall.SetTitle("Reinstalar certificado no sistema")
			} else {
				mCert.SetTitle("Certificado: não instalado — HTTPS vai dar aviso")
				mInstall.SetTitle("Instalar certificado no sistema")
			}
		}

		if lastConnected == nil || *lastConnected != connected {
			systray.SetIcon(iconBytes(connected))
			lastConnected = &connected
		}
		<-tick.C
	}
}
