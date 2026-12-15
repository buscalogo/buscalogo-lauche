//go:build windows

package process

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"buscalogo-agent/internal/logx"
)

func killProcessGroup(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

func forceKillProcessGroup(pid int) {
	killProcessGroup(pid)
}

func signalProcess(p *os.Process) {
	_ = p.Kill()
}

func setSpawnSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}

// childJob agrupa os processos filhos: quando o daemon termina — mesmo por queda ou
// taskkill — o Windows fecha o job e encerra todos. Sem isso o yggdrasil.exe ficava órfão,
// segurando o adaptador de rede e impedindo o próximo início.
var childJob = sync.OnceValues(func() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil // nunca fechado de propósito: o SO fecha quando o daemon termina
})

// bindToParent liga o processo recém-iniciado ao job do daemon.
func bindToParent(cmd *exec.Cmd) error {
	job, err := childJob()
	if err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(job, h)
}

// KillExistingByBinary no Windows não varre /proc; best-effort noop.
// Órfãos devem ser tratados via Process.Kill do Managed.
func KillExistingByBinary(_ *logx.Buffer, _, _ string) error {
	return nil
}

// KillBuscaLogoYggOrphans is a no-op on Windows.
func KillBuscaLogoYggOrphans(_ *logx.Buffer) error {
	return nil
}
