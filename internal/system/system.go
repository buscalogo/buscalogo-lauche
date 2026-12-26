package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// HasCommand verifica se um binário existe no PATH.
func HasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// hasDisplay detecta se há uma sessão gráfica para pkexec.
func hasDisplay() bool {
	if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return true
	}
	if t := os.Getenv("XDG_SESSION_TYPE"); t == "x11" || t == "wayland" {
		return true
	}
	return false
}

// RunPrivileged executa um comando exigindo privilégio.
// Tenta na ordem: root direto, sudo (CLI) e pkexec (GUI).
// Em servidores sem gráfico (headless), prefere sudo para evitar o erro de terminal.
// O comando tem um timeout de 60s para evitar travamento em prompts de senha pendurados.
func RunPrivileged(buf appender, name string, args ...string) ([]byte, error) {
	return RunPrivilegedFor(buf, 60*time.Second, name, args...)
}

// RunPrivilegedFor é RunPrivileged com outro prazo, que conta também o tempo de escrever a senha.
// Passado o prazo, o comando que já virou root continua, porque não podemos encerrá-lo: quem
// chamou recebe um erro mesmo que ele termine bem.
func RunPrivilegedFor(buf appender, limit time.Duration, name string, args ...string) ([]byte, error) {
	display := strings.Join(append([]string{name}, args...), " ")

	if IsRoot() {
		if buf != nil {
			fmt.Fprintf(buf, "[system] # %s\n", display)
		}
		return runWithTimeout(limit, name, args...)
	}

	// Headless: sudo primeiro; GUI: pkexec primeiro (menos intrusivo).
	if hasDisplay() {
		if HasCommand("pkexec") {
			if buf != nil {
				fmt.Fprintf(buf, "[system] pkexec %s\n", display)
			}
			full := append([]string{name}, args...)
			out, err := runWithTimeout(limit, "pkexec", full...)
			// 127 = pkexec não conseguiu autenticar (sem agente polkit nesta sessão, ex.: processo
			// iniciado fora da sessão gráfica). Tenta sudo sem senha antes de desistir.
			// 126 = o usuário fechou o diálogo: respeita a recusa, sem alternativa.
			if exitCode(err) == 127 && HasCommand("sudo") {
				if buf != nil {
					fmt.Fprintf(buf, "[system] pkexec sem agente — sudo -n %s\n", display)
				}
				sudoArgs := append([]string{"-n", "--", name}, args...)
				if out2, err2 := runWithTimeout(limit, "sudo", sudoArgs...); err2 == nil {
					return out2, nil
				}
			}
			return out, err
		}
	}
	if HasCommand("sudo") {
		if buf != nil {
			fmt.Fprintf(buf, "[system] sudo %s\n", display)
		}
		full := append([]string{"--", name}, args...)
		return runWithTimeout(limit, "sudo", full...)
	}
	if !hasDisplay() && HasCommand("pkexec") {
		if buf != nil {
			fmt.Fprintf(buf, "[system] pkexec %s\n", display)
		}
		full := append([]string{name}, args...)
		return runWithTimeout(limit, "pkexec", full...)
	}
	return nil, errors.New("nenhum método de elevação disponível (pkexec/sudo); rode o agente como root")
}

// runWithTimeout executa um comando com um prazo.
// Previne que um prompt de senha pendurado bloqueie indefinidamente.
func runWithTimeout(limit time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var out strings.Builder
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return []byte(out.String()), err
}

type appender interface {
	Write(p []byte) (int, error)
}

// exitCode devolve o código de saída do comando (-1 se não for erro de saída).
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}
