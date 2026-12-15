//go:build !windows

package dns

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/paths"
	"buscalogo-agent/internal/system"
)

// Detect coleta informações (somente leitura) sobre o resolvedor do host.
func Detect(cfg *config.Config) SystemInfo {
	info := SystemInfo{
		Platform:        "linux",
		CurrentMode:     cfg.DNS.Mode,
		SetcapAvailable: system.HasCommand("setcap"),
		AdminAvailable:  system.IsRoot() || system.HasCommand("setcap"),
		Port53Listeners: []string{},
	}

	if isActive("systemd-resolved") {
		info.HasSystemdResolved = true
	}
	if isActive("NetworkManager") {
		info.HasNetworkManager = true
	}

	mode, stub := resolvConfMode()
	info.ResolvConfMode = mode
	info.ResolvedStubActive = stub

	listeners, loopFree := scanPort53()
	info.Port53Listeners = listeners
	info.Port53LoopbackFree = loopFree

	if rc, _ := os.ReadFile("/etc/resolv.conf"); bytes.Contains(rc, []byte("nameserver 127.0.0.1")) {
		info.UsesBuscaLogoDNS = true
	}
	if _, err := os.Stat("/etc/systemd/resolved.conf.d/99-buscalogo.conf"); err == nil {
		info.UsesBuscaLogoDNS = true
	}
	return info
}

func isActive(unit string) bool {
	out, err := exec.Command("systemctl", "is-active", "--quiet", unit).CombinedOutput()
	_ = out
	return err == nil
}

func resolvConfMode() (mode string, stubActive bool) {
	target, err := os.Readlink("/etc/resolv.conf")
	if err == nil {
		if strings.Contains(target, "systemd") || strings.Contains(target, "run/systemd") {
			return "stub", true
		}
		return "symlink", false
	}
	return "foreign", false
}

func scanPort53() (listeners []string, loopbackFree bool) {
	out, err := exec.Command("ss", "-H", "-tuln").CombinedOutput()
	if err != nil {
		return nil, true
	}
	loopbackFree = true
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		for _, f := range fields {
			if hasPort(f, 53) {
				listeners = append(listeners, f)
				if strings.HasPrefix(f, "127.0.0.1:53") {
					loopbackFree = false
				}
			}
		}
	}
	if listeners == nil {
		listeners = []string{}
	}
	return listeners, loopbackFree
}

func hasPort(addr string, port int) bool {
	return strings.HasSuffix(addr, fmt.Sprintf(":%d", port)) || strings.HasSuffix(addr, fmt.Sprintf(":%d%%lo", port))
}

// EnsureSystemIntegration — no Linux o drop-in/resolv já é persistente; no-op.
func (m *Manager) EnsureSystemIntegration() {}

// EnableSystem aplica o Modo B: capability + bind :53 + integração com o resolvedor.
func (m *Manager) EnableSystem() error {
	info := Detect(m.cfg)
	if !info.SetcapAvailable {
		return fmt.Errorf("setcap indisponível neste sistema; não é possível habilitar DNS em :53 sem root permanente")
	}

	binary, err := m.coredns.BinaryPath()
	if err != nil {
		return err
	}

	var logbuf bytes.Buffer
	w := ioMulti(&logbuf, m.buf)
	if !system.HasCapContains(binary, "cap_net_bind_service") {
		if err := system.SetCapNetBindService(w, binary); err != nil {
			return err
		}
		m.buf.Infof("dns", "capability concedida ao coredns")
	} else {
		m.buf.Infof("dns", "coredns já possui cap_net_bind_service")
	}

	m.cfg.DNS.Mode = "system"
	m.cfg.DNS.Port = 53
	if err := m.cfg.Save(); err != nil {
		return err
	}

	if err := m.coredns.Restart(); err != nil {
		return fmt.Errorf("reiniciar coredns em :53: %w", err)
	}

	if err := m.integrateResolver(w, info); err != nil {
		m.buf.Errorf("dns", "integração do resolvedor falhou (coredns já está em :53): %v", err)
		return err
	}
	m.buf.Infof("dns", "Modo B ativo: coredns em 127.0.0.1:53 + resolvedor integrado")
	return nil
}

// SetupSystem prepara o Modo B a partir de um instalador rodando como root: concede a
// capability ao CoreDNS, grava dns.mode=system e aponta o resolvedor do SO para 127.0.0.1.
// Não inicia o CoreDNS — quem sobe é o serviço, logo depois.
func (m *Manager) SetupSystem() error {
	info := Detect(m.cfg)
	var logbuf bytes.Buffer
	w := ioMulti(&logbuf, m.buf)
	if binary, err := m.coredns.BinaryPath(); err != nil {
		return err
	} else if !system.HasCapContains(binary, "cap_net_bind_service") {
		if err := system.SetCapNetBindService(w, binary); err != nil {
			// O serviço systemd dá a capability por AmbientCapabilities; segue sem o setcap.
			m.buf.Warnf("dns", "setcap no coredns: %v", err)
		}
	}
	m.cfg.DNS.Mode = "system"
	m.cfg.DNS.Port = 53
	if err := m.cfg.Save(); err != nil {
		return err
	}
	return m.integrateResolver(w, info)
}

// TeardownSystem desfaz a integração com o resolvedor do SO (desinstalação).
func (m *Manager) TeardownSystem() error {
	var logbuf bytes.Buffer
	return m.revertResolver(ioMulti(&logbuf, m.buf))
}

// DisableSystem reverte para o Modo A.
func (m *Manager) DisableSystem() error {
	var logbuf bytes.Buffer
	w := ioMulti(&logbuf, m.buf)

	if err := m.revertResolver(w); err != nil {
		m.buf.Warnf("dns", "reversão parcial do resolvedor: %v", err)
	}

	binary, err := m.coredns.BinaryPath()
	if err == nil {
		if err := system.ClearCap(w, binary); err != nil {
			m.buf.Warnf("dns", "limpar capability: %v", err)
		}
	}

	m.cfg.DNS.Mode = "local"
	m.cfg.DNS.Port = 5333
	if err := m.cfg.Save(); err != nil {
		return err
	}
	if err := m.coredns.Restart(); err != nil {
		return fmt.Errorf("reiniciar coredns em :5333: %w", err)
	}
	m.buf.Infof("dns", "Modo A ativo: coredns em 127.0.0.1:5333")
	return nil
}

func (m *Manager) integrateResolver(w interface{ Write([]byte) (int, error) }, info SystemInfo) error {
	tlds := m.cfg.DNS.SearchDomains
	if len(tlds) == 0 {
		tlds = ledger.DefaultSearchDomains()
	}
	var domains []string
	for _, t := range tlds {
		t = strings.TrimPrefix(t, ".")
		domains = append(domains, "~"+t)
	}

	// Só usa drop-in do systemd-resolved quando ele realmente gerencia o DNS
	// (resolv.conf é symlink para o stub 127.0.0.53). Nesse caso não tocamos
	// no resolv.conf — as aplicações já consultam o systemd-resolved via stub.
	if info.HasSystemdResolved && info.ResolvedStubActive {
		if err := m.writeResolvedDropin(domains, w); err != nil {
			return fmt.Errorf("drop-in systemd-resolved: %w", err)
		}
		// "resolvectl reload" não existe em todas as versões do systemd; reiniciar o
		// serviço é o jeito portátil de aplicar o drop-in. Sem isso nada muda: é erro.
		if _, err := system.RunPrivileged(w, "systemctl", "restart", "systemd-resolved"); err != nil {
			return fmt.Errorf("reiniciar systemd-resolved: %w", err)
		}
		m.buf.Infof("dns", "systemd-resolved configurado via drop-in (resolv.conf preservado)")
		return nil
	}

	// Sem systemd-resolved gerenciando o DNS: modifica /etc/resolv.conf
	// adicionando 127.0.0.1 como primeiro nameserver.
	return m.replaceResolvConf(w)
}

func (m *Manager) writeResolvedDropin(domains []string, w interface{ Write([]byte) (int, error) }) error {
	confDir := "/etc/systemd/resolved.conf.d"
	confPath := filepath.Join(confDir, "99-buscalogo.conf")

	// Só os TLDs da rede (domínios de roteamento ~bl ~lo) vão para o CoreDNS local.
	// O resto continua nos DNS de cada interface (DHCP/Wi-Fi), intocados: se o BuscaLogo
	// parar, a internet normal segue funcionando. Não listar outros servidores aqui —
	// se o resolved trocasse para um deles, .bl/.lo deixariam de resolver.
	content := "# BuscaLogo — domínios .bl/.lo resolvidos pelo CoreDNS local (127.0.0.1:53)\n" +
		"[Resolve]\n" +
		"DNS=127.0.0.1\n" +
		"Domains=" + strings.Join(domains, " ") + "\n"

	tmp, err := os.CreateTemp("", "bl-resolved-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := system.RunPrivileged(w, "mkdir", "-p", confDir); err != nil {
		return err
	}
	if _, err := system.RunPrivileged(w, "cp", tmp.Name(), confPath); err != nil {
		return err
	}
	// O arquivo temporário nasce 0600; o systemd-resolved roda como usuário próprio e
	// ignora em silêncio um drop-in que não consegue ler.
	if _, err := system.RunPrivileged(w, "chmod", "644", confPath); err != nil {
		return err
	}
	m.buf.Infof("dns", "drop-in systemd-resolved: %s → 127.0.0.1", strings.Join(domains, " "))
	return nil
}

// currentResolvedDNS consulta os servidores DNS atuais do systemd-resolved.
func (m *Manager) currentResolvedDNS() []string {
	out, err := exec.Command("resolvectl", "dns").CombinedOutput()
	if err != nil {
		return nil
	}
	// Saída típica: "Global: 1.1.1.1 8.8.8.8\nLink 2 (eth0): 192.168.1.1\n..."
	// Só a primeira linha interessa; as demais são de cada interface.
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	_, after, ok := strings.Cut(line, ":")
	if !ok {
		return nil
	}
	var servers []string
	for _, s := range strings.Fields(after) {
		s = strings.TrimSpace(s)
		if s != "" {
			servers = append(servers, s)
		}
	}
	return servers
}

func (m *Manager) removeResolvedDropin(w interface{ Write([]byte) (int, error) }) error {
	confPath := "/etc/systemd/resolved.conf.d/99-buscalogo.conf"
	if _, err := os.Stat(confPath); err == nil {
		if _, err := system.RunPrivileged(w, "rm", "-f", confPath); err != nil {
			return err
		}
		m.buf.Infof("dns", "drop-in persistente do systemd-resolved removido")
	}
	return nil
}

func (m *Manager) replaceResolvConf(w interface{ Write([]byte) (int, error) }) error {
	backupDir, err := paths.Data()
	if err != nil {
		return err
	}
	backupPath := filepath.Join(backupDir, "resolv.conf.backup")

	current, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return fmt.Errorf("ler /etc/resolv.conf: %w", err)
	}

	// Se já tem BuscaLogo, restaura o backup primeiro (se existir) para readicionar.
	if bytes.Contains(current, []byte("BuscaLogo Agent")) {
		if backupData, err := os.ReadFile(backupPath); err == nil {
			current = backupData
			m.buf.Infof("dns", "restaurado backup antes de readicionar 127.0.0.1")
		} else {
			m.buf.Infof("dns", "/etc/resolv.conf já configurado com BuscaLogo (sem backup)")
			// Ainda assim tenta preservar o que tem — já está com 127.0.0.1.
			return nil
		}
	}

	// Salva backup do conteúdo ORIGINAL apenas na primeira vez (se ainda não salvou).
	if _, err := os.Stat(backupPath); err != nil {
		if err := os.WriteFile(backupPath, current, 0o644); err != nil {
			return fmt.Errorf("salvar backup: %w", err)
		}
		m.buf.Infof("dns", "backup de /etc/resolv.conf em %s", backupPath)
	}

	// Salva os nameservers originais como fallback para o drop-in do resolved.
	nameservers := extractNameservers(string(current))
	m.saveOriginalDNS(nameservers)

	// Prepend nameserver 127.0.0.1 mantendo TODAS as linhas originais.
	newContent := "# BuscaLogo Agent — CoreDNS em 127.0.0.1:53 (primeiro)\n" +
		"nameserver 127.0.0.1\n" +
		"options edns0 trust-ad\n"
	for _, line := range strings.Split(string(current), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "nameserver 127.0.0.1" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		newContent += line + "\n"
	}

	tmp, err := os.CreateTemp("", "bl-resolv-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(newContent); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := system.RunPrivileged(w, "cp", tmp.Name(), "/etc/resolv.conf"); err != nil {
		return fmt.Errorf("aplicar novo resolv.conf: %w", err)
	}
	m.buf.Infof("dns", "/etc/resolv.conf: 127.0.0.1 adicionado como primeiro DNS, originais preservados como fallback")
	return nil
}

func (m *Manager) revertResolver(w interface{ Write([]byte) (int, error) }) error {
	// Remove drop-in persistente do systemd-resolved (se existir).
	if err := m.removeResolvedDropin(w); err != nil {
		m.buf.Warnf("dns", "remover drop-in persistente: %v", err)
	}

	_, stubActive := resolvConfMode()
	if isActive("systemd-resolved") && stubActive {
		// systemd-resolved gerencia o DNS: só recarregar para reverter ao config original.
		if _, err := system.RunPrivileged(w, "resolvectl", "revert", "lo"); err != nil {
			m.buf.Warnf("dns", "resolvectl revert: %v", err)
		}
		if _, err := system.RunPrivileged(w, "systemctl", "restart", "systemd-resolved"); err != nil {
			m.buf.Warnf("dns", "reiniciar systemd-resolved: %v", err)
		}
		m.buf.Infof("dns", "systemd-resolved restaurado (drop-in removido)")
		return nil
	}

	// Sem systemd-resolved gerenciando: restaura /etc/resolv.conf do backup.
	backupDir, err := paths.Data()
	if err != nil {
		return err
	}
	backupPath := filepath.Join(backupDir, "resolv.conf.backup")
	if _, err := os.Stat(backupPath); err == nil {
		if _, err := system.RunPrivileged(w, "cp", backupPath, "/etc/resolv.conf"); err != nil {
			return fmt.Errorf("restaurar resolv.conf: %w", err)
		}
		os.Remove(backupPath)
		m.buf.Infof("dns", "/etc/resolv.conf restaurado do backup")
		return nil
	}

	return fmt.Errorf("sem systemd-resolved gerenciando e sem backup de /etc/resolv.conf — DNS pode precisar de reparo manual")
}

// saveOriginalDNS salva os servidores DNS originais num arquivo (uma vez apenas).
func (m *Manager) saveOriginalDNS(servers []string) {
	if len(servers) == 0 {
		return
	}
	dir, err := paths.Data()
	if err != nil {
		return
	}
	path := filepath.Join(dir, "dns_original.servers")
	if _, err := os.Stat(path); err == nil {
		return // já salvou antes
	}
	content := strings.Join(servers, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		m.buf.Warnf("dns", "falha ao salvar DNS originais: %v", err)
	}
	m.buf.Infof("dns", "DNS originais salvos em %s", path)
}

// loadOriginalDNS carrega os servidores DNS originais do arquivo de backup.
func (m *Manager) loadOriginalDNS() []string {
	dir, err := paths.Data()
	if err != nil {
		return nil
	}
	path := filepath.Join(dir, "dns_original.servers")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var servers []string
	for _, s := range strings.Fields(string(data)) {
		s = strings.TrimSpace(s)
		if s != "" {
			servers = append(servers, s)
		}
	}
	return servers
}

// extractNameservers extrai endereços de nameserver de um conteúdo de resolv.conf.
func extractNameservers(content string) []string {
	var servers []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "nameserver ") {
			ns := strings.TrimSpace(strings.TrimPrefix(line, "nameserver "))
			if ns != "" && ns != "127.0.0.1" {
				servers = append(servers, ns)
			}
		}
	}
	return servers
}
