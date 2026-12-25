package ca

import (
	"errors"
	"strings"
)

// TrustState resume onde a rootCA da malha já é confiável nesta máquina.
type TrustState struct {
	System   bool `json:"system"`   // trust store do SO (curl, apps nativos, Firefox via enterprise_roots)
	Browsers bool `json:"browsers"` // NSS do usuário (Chrome/Chromium/Brave/Edge)
	Apps     bool `json:"apps"`     // IDEs/CLIs (Node, VS Code, Cursor…)
}

// Complete indica que os sites .bl/.lo abrem em HTTPS sem aviso em qualquer aplicativo.
func (t TrustState) Complete() bool { return t.System && t.Browsers }

// CurrentTrustState consulta o estado atual (executa certutil — não chamar em laço apertado).
func CurrentTrustState() TrustState {
	return TrustState{
		System:   SystemTrustInstalled(),
		Browsers: BrowserTrustInstalled(),
		Apps:     AppTrustInstalled(),
	}
}

// InstallEverywhere instala as raízes no SO, nos navegadores (NSS) e nos apps do usuário.
// Com installDeps, instala antes o certutil da distro se faltar. Cada etapa é independente:
// uma falha não impede as outras, e o erro devolvido junta o que não deu certo.
func InstallEverywhere(buf systemAppender, rootsPEM [][]byte, installDeps bool) (TrustState, error) {
	if len(rootsPEM) == 0 {
		return CurrentTrustState(), errors.New("rootCA indisponível")
	}
	var errs []error
	if installDeps {
		if err := EnsureCertutil(buf); err != nil {
			errs = append(errs, err)
		}
	}
	if !SystemTrustInstalled() {
		if err := InstallSystemTrust(buf, rootsPEM...); err != nil {
			errs = append(errs, err)
		}
	}
	if _, err := InstallUserTrust(buf, rootsPEM...); err != nil {
		errs = append(errs, err)
	}
	return CurrentTrustState(), errors.Join(errs...)
}

func lastLine(out []byte) string {
	s := strings.TrimSpace(string(out))
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
