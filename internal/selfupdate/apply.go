package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Job é a tarefa entregue ao ajudante.
type Job struct {
	Dir     string `json:"dir"`
	Package string `json:"package"`
	From    string `json:"from"`
	To      string `json:"to"`
	APIURL  string `json:"api_url"`
}

// system é o que muda entre Windows e Linux.
type system interface {
	backup(dir string) error
	install(pkg string) error
	restore(dir string) error
}

// health resume se o cliente está prestando serviço.
type health struct {
	version   string
	running   bool // malha e DNS de pé
	connected bool // na rede BuscaLogo
	resolves  bool // o sistema resolve um site da rede
}

// covers: a versão nova precisa fazer tudo o que a anterior fazia no momento da troca. Quem
// estava sem internet ou com o DNS desligado não reprova a atualização por isso.
func (h health) covers(before health) bool {
	return (h.running || !before.running) && (h.connected || !before.connected) && (h.resolves || !before.resolves)
}

type applier struct {
	sys    system
	probe  func() health
	limit  time.Duration // prazo para a versão nova funcionar
	settle time.Duration // tempo que ela precisa continuar funcionando
	poll   time.Duration
}

// Apply instala o pacote, confere e, se não funcionar, volta à versão anterior.
// Roda no ajudante, fora do serviço.
func Apply(jobFile string) error {
	j, err := readJob(jobFile)
	if err != nil {
		return err
	}
	if f, err := os.Create(filepath.Join(j.Dir, "atualizacao.log")); err == nil {
		defer f.Close()
		log.SetOutput(io.MultiWriter(f, os.Stderr))
		log.SetFlags(log.LstdFlags)
	}
	a := applier{
		sys:    newSystem(),
		probe:  func() health { return probeAPI(j.APIURL) },
		limit:  3 * time.Minute,
		settle: 15 * time.Second,
		poll:   time.Second,
	}
	return a.apply(j)
}

func (a applier) apply(j Job) error {
	before := a.probe()
	log.Printf("atualizando %s → %s (antes: %+v)", j.From, j.To, before)
	saved := filepath.Join(j.Dir, "anterior")
	finish := func(failure error) error {
		rec := loadRecord(j.Dir)
		if failure == nil {
			rec = record{Attempts: map[string]int{}, UpdatedAt: time.Now(), Previous: j.From}
		} else {
			rec.LastError = failure.Error()
		}
		_ = os.RemoveAll(saved)
		_ = os.Remove(j.Package)
		if err := rec.save(j.Dir); err != nil {
			log.Printf("gravar estado: %v", err)
		}
		return failure
	}

	_ = os.RemoveAll(saved)
	if err := a.sys.backup(saved); err != nil {
		// Nada foi trocado ainda: a versão atual segue rodando.
		return finish(fmt.Errorf("guardar a versão atual: %w", err))
	}
	err := a.sys.install(j.Package)
	if err == nil {
		err = a.wait(j.To, before)
	}
	if err == nil {
		log.Printf("versão %s funcionando", j.To)
		return finish(nil)
	}

	log.Printf("versão %s reprovada: %v — voltando para %s", j.To, err, j.From)
	failure := fmt.Errorf("a versão %s não funcionou e a %s foi mantida", j.To, j.From)
	for i := 1; ; i++ {
		rerr := a.sys.restore(saved)
		if rerr == nil {
			break
		}
		log.Printf("voltar para %s (tentativa %d): %v", j.From, i, rerr)
		if i == 3 {
			// Mantém a cópia em "anterior" para recuperação manual.
			return fmt.Errorf("%w; a volta também falhou: %v", failure, rerr)
		}
		time.Sleep(5 * a.poll)
	}
	if err := a.wait(j.From, before); err != nil {
		log.Printf("versão %s restaurada, mas ainda sem resposta completa: %v", j.From, err)
	}
	return finish(failure)
}

// wait espera a versão responder tão bem quanto antes e continuar assim por settle.
func (a applier) wait(version string, before health) error {
	var since time.Time
	var h health
	for deadline := time.Now().Add(a.limit); time.Now().Before(deadline); time.Sleep(a.poll) {
		h = a.probe()
		if h.version != version || !h.covers(before) {
			since = time.Time{}
			continue
		}
		if since.IsZero() {
			since = time.Now()
		}
		if time.Since(since) >= a.settle {
			return nil
		}
	}
	return fmt.Errorf("sem resposta completa em %s (estado: %+v)", a.limit, h)
}

func probeAPI(base string) health {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/status", nil)
	if err != nil {
		return health{}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return health{}
	}
	defer resp.Body.Close()
	var st struct {
		Version  string `json:"version"`
		Services struct {
			Yggdrasil struct {
				State string `json:"state"`
			} `json:"yggdrasil"`
			CoreDNS struct {
				State string `json:"state"`
			} `json:"coredns"`
			Gossip struct {
				Addrs []string `json:"addrs"`
			} `json:"registry_gossip"`
		} `json:"services"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return health{}
	}
	ips, _ := net.DefaultResolver.LookupHost(ctx, "buscalogo.bl")
	return health{
		version:   st.Version,
		running:   st.Services.Yggdrasil.State == "running" && st.Services.CoreDNS.State == "running",
		connected: len(st.Services.Gossip.Addrs) > 0,
		resolves:  len(ips) > 0,
	}
}

func readJob(path string) (j Job, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return j, err
	}
	return j, json.Unmarshal(b, &j)
}

// prepareHelper copia este executável para Dir (o original será trocado) e grava a tarefa.
func prepareHelper(j Job) (helper, jobFile string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	helper = filepath.Join(j.Dir, helperName)
	if err := copyFile(exe, helper); err != nil {
		return "", "", err
	}
	jobFile = filepath.Join(j.Dir, "tarefa.json")
	return helper, jobFile, writeJSON(jobFile, j)
}

// copyFile grava ao lado e renomeia, para nunca deixar um arquivo pela metade no destino.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	tmp := dst + ".novo"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, st.Mode().Perm())
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// copyDir copia os arquivos (sem subpastas) de src para dst; before roda antes de cada destino.
func copyDir(src, dst string, before func(path string) error) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		to := filepath.Join(dst, e.Name())
		if before != nil {
			if err := before(to); err != nil {
				return err
			}
		}
		if err := copyFile(filepath.Join(src, e.Name()), to); err != nil {
			return err
		}
	}
	return nil
}
