package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/version"
)

// Trocáveis no build (-ldflags -X) para testar com outra chave e outro endereço.
var (
	PublicKeys  = "5zWKu194N+xw5mVlY/j+CKYejLWQrfAH02r92OnTeeY="
	ManifestURL = "https://github.com/buscalogo/buscalogo-lauche/releases/download/dns-canal/atualizacao.json"
)

const (
	checkEvery     = 6 * time.Hour
	maxPackageSize = 300 << 20
	// installTimeout: passado isto sem o serviço reiniciar, o ajudante não fez a troca.
	installTimeout = 20 * time.Minute
)

// Status é o que o painel mostra.
type Status struct {
	Supported bool      `json:"supported"`
	Enabled   bool      `json:"enabled"`
	Version   string    `json:"version"`
	Latest    string    `json:"latest,omitempty"`
	State     string    `json:"state"` // idle, checking, downloading, installing
	LastCheck time.Time `json:"last_check,omitzero"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	Previous  string    `json:"previous,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Options liga o atualizador ao serviço.
type Options struct {
	Dir     string // só administrador grava aqui
	APIURL  string // API local, usada para conferir se a versão nova funciona
	Enabled func() bool
	Buf     *logx.Buffer
}

type Updater struct {
	o       Options
	client  http.Client
	current string
	asset   string
	launch  func(Job) error

	busy sync.Mutex // uma verificação por vez

	mu sync.Mutex
	st Status
}

// New devolve o atualizador. Fora de uma instalação normal (desenvolvimento, portátil),
// Status().Supported é falso e nada é verificado.
func New(o Options) *Updater {
	u := &Updater{o: o, current: version.Version, asset: runtime.GOOS + "_" + runtime.GOARCH, launch: launchHelper}
	u.st = Status{Supported: u.current != "dev" && installedNormally(), Version: u.current, State: "idle"}
	if u.st.Supported {
		cleanupLeftovers(o.Dir)
	}
	return u
}

func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.st
	st.Enabled = u.o.Enabled()
	// O ajudante termina depois que este serviço já subiu: o resultado vem sempre do disco.
	r := loadRecord(u.o.Dir)
	st.UpdatedAt, st.Previous = r.UpdatedAt, r.Previous
	if st.Error == "" && st.LastCheck.IsZero() {
		st.Error = r.LastError
	}
	return st
}

func (u *Updater) set(fn func(*Status)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fn(&u.st)
}

// Run verifica até ctx terminar. Os intervalos variam para os clientes não baixarem todos juntos.
func (u *Updater) Run(ctx context.Context) {
	if !u.Status().Supported {
		return
	}
	wait := 3*time.Minute + rand.N(7*time.Minute)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if u.o.Enabled() {
			if err := u.Check(ctx); err != nil {
				u.o.Buf.Warnf("atualizacao", "%v", err)
			}
		}
		wait = checkEvery + rand.N(time.Hour)
	}
}

// Check procura uma versão nova e, se houver, baixa e começa a instalar.
func (u *Updater) Check(ctx context.Context) error {
	if !u.Status().Supported {
		return errors.New("atualização automática só funciona no programa instalado")
	}
	if !u.busy.TryLock() {
		return nil
	}
	defer u.busy.Unlock()
	err := u.check(ctx)
	u.set(func(s *Status) {
		s.State, s.LastCheck, s.Error = "idle", time.Now(), ""
		if err != nil {
			s.Error = err.Error()
		}
	})
	return err
}

func (u *Updater) check(ctx context.Context) error {
	cleanupLeftovers(u.o.Dir) // a troca anterior já terminou
	u.set(func(s *Status) { s.State = "checking" })
	m, err := u.fetchManifest(ctx)
	if err != nil {
		return err
	}
	u.set(func(s *Status) { s.Latest = m.Version })
	if version.Compare(m.Version, u.current) <= 0 {
		return nil
	}
	rec := loadRecord(u.o.Dir)
	if rec.Attempts[m.Version] >= maxAttempts {
		return fmt.Errorf("a versão %s não funcionou neste computador; esperando a próxima", m.Version)
	}
	a, ok := m.Assets[u.asset]
	if !ok {
		return nil // versão sem pacote para este sistema
	}

	u.set(func(s *Status) { s.State = "downloading" })
	pkg := filepath.Join(u.o.Dir, packageName)
	if err := u.download(ctx, a, pkg); err != nil {
		return fmt.Errorf("baixar a versão %s: %w", m.Version, err)
	}

	// Conta antes de começar: se faltar energia no meio, a tentativa também vale.
	rec.Attempts[m.Version]++
	if err := rec.save(u.o.Dir); err != nil {
		return err
	}
	u.set(func(s *Status) { s.State = "installing" })
	u.o.Buf.Infof("atualizacao", "instalando %s → %s", u.current, m.Version)
	if err := u.launch(Job{Dir: u.o.Dir, Package: pkg, From: u.current, To: m.Version, APIURL: u.o.APIURL}); err != nil {
		return fmt.Errorf("iniciar a instalação: %w", err)
	}
	// Daqui em diante o normal é este processo ser encerrado pelo instalador.
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(installTimeout):
		return fmt.Errorf("a instalação da versão %s não terminou", m.Version)
	}
}

func (u *Updater) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "buscalogo-dns")
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("servidor respondeu %s", resp.Status)
	}
	return resp, nil
}

func (u *Updater) fetchManifest(ctx context.Context) (*Manifest, error) {
	keys, err := ParseKeys(PublicKeys)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	resp, err := u.get(ctx, ManifestURL)
	if err != nil {
		return nil, fmt.Errorf("procurar atualização: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("procurar atualização: %w", err)
	}
	return Open(b, keys)
}

// download só deixa o arquivo em dest se tamanho e SHA-256 forem os assinados.
func (u *Updater) download(ctx context.Context, a Asset, dest string) error {
	if a.Size <= 0 || a.Size > maxPackageSize {
		return errors.New("tamanho do pacote inválido")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	resp, err := u.get(ctx, a.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	part := dest + ".part"
	defer os.Remove(part)
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, a.Size+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != a.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		return errors.New("o arquivo baixado não confere com a assinatura")
	}
	return os.Rename(part, dest)
}
