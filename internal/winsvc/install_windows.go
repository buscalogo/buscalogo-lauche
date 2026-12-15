//go:build windows

package winsvc

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Install cria (ou atualiza) um serviço automático que o Windows reinicia se cair.
func Install(name, display, description, exe string, args ...string) error {
	m, err := openMgr()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	cfg := mgr.Config{
		DisplayName:      display,
		Description:      description,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		ServiceStartName: "LocalSystem",
	}
	s, err := m.OpenService(name)
	if err == nil {
		cfg.BinaryPathName = windows.ComposeCommandLine(append([]string{exe}, args...))
		err = s.UpdateConfig(cfg)
	} else {
		s, err = m.CreateService(name, exe, cfg, args...)
	}
	if err != nil {
		return fmt.Errorf("serviço %s: %w", name, err)
	}
	defer s.Close()
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 2 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 60 * time.Second},
	}, 3600); err != nil {
		return fmt.Errorf("reinício automático do serviço: %w", err)
	}
	return s.SetRecoveryActionsOnNonCrashFailures(true)
}

// Start inicia o serviço e não reclama se ele já estiver rodando.
func Start(name string) error {
	if err := startNamed(name); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	return nil
}

// Remove para o serviço, espera terminar e o exclui. Serviço inexistente não é erro.
func Remove(name string) error {
	m, err := openMgr()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.Close()
	_ = stopAndWait(s)
	return s.Delete()
}

// Stop para o serviço e espera ele terminar; se não terminar, encerra o processo.
func Stop(name string) error {
	m, err := openMgr()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.Close()
	return stopAndWait(s)
}

func stopAndWait(s *mgr.Service) error {
	_, _ = s.Control(svc.Stop)
	var pid uint32
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Stopped {
			return nil
		}
		pid = st.ProcessId
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}
