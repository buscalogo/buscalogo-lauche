package selfupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"buscalogo-agent/internal/logx"
)

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestOpenRecusaAssinaturaErrada(t *testing.T) {
	pub, priv := newKey(t)
	other, _ := newKey(t)
	file, err := Sign(Manifest{Version: "1.0.0"}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := Open(file, []ed25519.PublicKey{other, pub}); err != nil || m.Version != "1.0.0" {
		t.Fatalf("assinatura válida recusada: %v", err)
	}
	if _, err := Open(file, []ed25519.PublicKey{other}); err == nil {
		t.Error("aceitou assinatura de outra chave")
	}
	var env envelope
	_ = json.Unmarshal(file, &env)
	env.Payload = []byte(strings.Replace(string(env.Payload), "1.0.0", "9.0.0", 1))
	forged, _ := json.Marshal(env)
	if _, err := Open(forged, []ed25519.PublicKey{pub}); err == nil {
		t.Error("aceitou conteúdo alterado")
	}
	// Mesma chave assinando os bytes sem o contexto não vale.
	env.Signature = ed25519.Sign(priv, env.Payload)
	forged, _ = json.Marshal(env)
	if _, err := Open(forged, []ed25519.PublicKey{pub}); err == nil {
		t.Error("aceitou assinatura sem contexto")
	}
}

func TestCheck(t *testing.T) {
	pub, priv := newKey(t)
	oldKeys, oldURL := PublicKeys, ManifestURL
	defer func() { PublicKeys, ManifestURL = oldKeys, oldURL }()
	PublicKeys = base64.StdEncoding.EncodeToString(pub)
	good := []byte("pacote bom")
	sum := sha256.Sum256(good)

	cases := []struct {
		name, version string
		body          string
		attempts      int
		launched      bool
		errHas        string
	}{
		{"versão nova", "1.1.0", "pacote bom", 0, true, ""},
		{"mesma versão", "1.0.0", "pacote bom", 0, false, ""},
		{"versão antiga não volta", "0.9.0", "pacote bom", 0, false, ""},
		{"pacote adulterado", "1.1.0", "pacote mau", 0, false, "não confere"},
		{"pacote maior", "1.1.0", "pacote bom e mais", 0, false, "não confere"},
		{"já falhou duas vezes", "1.1.0", "pacote bom", 2, false, "esperando a próxima"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mux := http.NewServeMux()
			srv := httptest.NewServer(mux)
			defer srv.Close()
			file, _ := Sign(Manifest{Version: c.version, Assets: map[string]Asset{
				"teste": {URL: srv.URL + "/p", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(good))},
			}}, priv)
			mux.HandleFunc("/m", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(file) })
			mux.HandleFunc("/p", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(c.body)) })
			ManifestURL = srv.URL + "/m"

			dir := t.TempDir()
			_ = record{Attempts: map[string]int{"1.1.0": c.attempts}}.save(dir)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			launched := false
			u := &Updater{
				o:       Options{Dir: dir, Enabled: func() bool { return true }, Buf: logx.NewBuffer(16)},
				current: "1.0.0", asset: "teste", st: Status{Supported: true},
				launch: func(j Job) error {
					launched = true
					if b, _ := os.ReadFile(j.Package); string(b) != string(good) {
						t.Errorf("pacote entregue: %q", b)
					}
					cancel() // o instalador encerra o serviço
					return nil
				},
			}
			err := u.Check(ctx)
			if launched != c.launched {
				t.Errorf("instalou=%v, esperado %v (err=%v)", launched, c.launched, err)
			}
			if c.errHas == "" && err != nil || c.errHas != "" && (err == nil || !strings.Contains(err.Error(), c.errHas)) {
				t.Errorf("erro = %v, esperado conter %q", err, c.errHas)
			}
			if c.launched && loadRecord(dir).Attempts["1.1.0"] != 1 {
				t.Error("tentativa não registrada antes de instalar")
			}
			if _, err := os.Stat(filepath.Join(dir, packageName)); !c.launched && err == nil {
				t.Error("pacote recusado ficou no disco")
			}
		})
	}
}

type fakeSystem struct {
	running    health
	newHealth  health
	installErr error
	restores   int
	failFirst  bool
}

func (f *fakeSystem) backup(dir string) error { return os.MkdirAll(dir, 0o755) }
func (f *fakeSystem) install(string) error {
	f.running = f.newHealth
	return f.installErr
}
func (f *fakeSystem) restore(string) error {
	f.restores++
	if f.failFirst && f.restores == 1 {
		return errors.New("arquivo em uso")
	}
	f.running = health{"1.0.0", true, true, true}
	return nil
}

func TestApply(t *testing.T) {
	full := func(v string) health { return health{v, true, true, true} }
	cases := []struct {
		name       string
		before     health
		after      health
		installErr error
		failFirst  bool
		ok         bool
	}{
		{"funciona", full("1.0.0"), full("1.1.0"), nil, false, true},
		{"não sobe", full("1.0.0"), health{}, nil, false, false},
		{"sobe mas não resolve", full("1.0.0"), health{"1.1.0", true, true, false}, nil, false, false},
		{"instalador falha", full("1.0.0"), full("1.0.0"), errors.New("código 4"), false, false},
		{"volta na segunda tentativa", full("1.0.0"), health{}, nil, true, false},
		{"estava sem internet", health{"1.0.0", true, false, false}, health{"1.1.0", true, false, false}, nil, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			_ = record{Attempts: map[string]int{"1.1.0": 1}}.save(dir)
			f := &fakeSystem{running: c.before, newHealth: c.after, installErr: c.installErr, failFirst: c.failFirst}
			a := applier{sys: f, probe: func() health { return f.running }, limit: 60 * time.Millisecond, settle: 10 * time.Millisecond, poll: time.Millisecond}
			err := a.apply(Job{Dir: dir, Package: filepath.Join(dir, "p"), From: "1.0.0", To: "1.1.0"})
			if (err == nil) != c.ok {
				t.Fatalf("err = %v", err)
			}
			rec := loadRecord(dir)
			if c.ok {
				if f.restores != 0 || rec.Previous != "1.0.0" || rec.UpdatedAt.IsZero() || len(rec.Attempts) != 0 {
					t.Errorf("estado após sucesso: restores=%d %+v", f.restores, rec)
				}
				return
			}
			if f.running.version != "1.0.0" || !f.running.resolves {
				t.Errorf("não voltou para a versão anterior: %+v", f.running)
			}
			if rec.Attempts["1.1.0"] != 1 || rec.LastError == "" {
				t.Errorf("estado após falha: %+v", rec)
			}
		})
	}
}
