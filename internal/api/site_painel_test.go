package api

import (
	"crypto/ed25519"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/dono"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/sites"
	"buscalogo-agent/internal/store"
)

func TestPainelDoSite(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	st, err := store.Open("badger", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eng := ledger.NewEngine(st, nil)
	cfg := config.Default()
	cfg.API.Listen = "127.0.0.1:9970"
	cfg.Sites = []config.Site{{Host: "pasta.ana.bl", Type: "static", Root: "/srv/segredo", Enabled: true}}
	buf := logx.NewBuffer(50)
	m := sites.New(cfg, buf)
	_ = m.LoadSites()
	s := New(cfg, buf, nil, nil, nil, nil, nil, nil, nil, m, nil, eng, nil)
	keys := dono.New(t.TempDir())
	s.SetOwnerKeys(keys)
	ana, _ := keys.Key()
	_, beto, _ := ed25519.GenerateKey(nil)
	for d, k := range map[string]ed25519.PrivateKey{"ana.bl": ana, "beto.bl": beto} {
		if _, err := eng.SignAndApply(k, ledger.TypeRegister, d, ledger.Records{AAAA: []string{"200::1"}, TXT: []string{"outra coisa"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	call := func(path, body string) (int, string) {
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "/api/site/"+path, strings.NewReader(body))
		r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1"
		r.Header.Set("Origin", "https://registro.bl")
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	want := func(path, body string, code int) string {
		t.Helper()
		c, b := call(path, body)
		if c != code {
			t.Errorf("%s %s: %d %s", path, body, c, b)
		}
		return b
	}
	want("dns", `{"dominio":"ana.bl","enderecos":["200::2"]}`, 401)
	_ = setSiteGrant("https://registro.bl", true)

	const www = `"registros":[{"nome":"www","tipo":"ALIAS","valor":"ana.bl"}]`
	want("dns", `{"dominio":"ana.bl","enderecos":["200::2"],`+www+`,"versao":0}`, 200)
	want("dns", `{"dominio":"ana.bl","enderecos":["200::3"],"versao":0}`, 409)
	want("dns", `{"dominio":"beto.bl","enderecos":["200::3"],"versao":0}`, 400)
	want("dns", `{"dominio":"ana.bl","enderecos":["192.168.0.1"],"versao":1}`, 400)
	if d, _ := st.GetDNS("ana.bl"); d.AAAA[0] != "200::2" || strings.Join(d.TXT, "|") != "outra coisa|bl1 www ALIAS ana.bl" {
		t.Errorf("DNS gravado: %+v", d)
	}

	// Proxys precisam da segunda permissão.
	want("proxy", `{"nome":"ana.bl","destino":"3000","ligado":true}`, 403)
	if b := want("estado", "", 200); strings.Contains(b, `"sites"`) || !strings.Contains(b, `"publicar":false`) {
		t.Errorf("mostrou os sites sem permissão: %s", b)
	}
	_ = setSiteGrant("https://registro.bl"+publishGrant, true)
	want("proxy", `{"nome":"loja.ana.bl","destino":"3000","ligado":false}`, 200)
	want("proxy", `{"nome":"beto.bl","destino":"3000"}`, 403)
	want("proxy", `{"nome":"pasta.ana.bl","destino":"3000"}`, 409)
	want("proxy/remover", `{"nome":"pasta.ana.bl"}`, 409)
	b := want("estado", "", 200)
	if !strings.Contains(b, `"destino":"http://127.0.0.1:3000"`) || strings.Contains(b, "segredo") {
		t.Errorf("estado: %s", b)
	}
	for _, bad := range []string{"9970", "localhost:9970", "http://127.0.0.1:5984/_all_dbs", "80", "443", "4401", "[::1]:9970", "0.0.0.0:3000", "8.8.8.8:80",
		"169.254.169.254", "meu.servidor:80", "[200::1]:80", "file:///etc/passwd", "http://a:b@127.0.0.1:3000", "127.1:9970", "2130706433:9970", "[::ffff:127.0.0.1]:9970", ""} {
		if got, err := s.proxyTarget(bad); err == nil {
			t.Errorf("destino %q aceito como %s", bad, got)
		}
	}
	for in, out := range map[string]string{"3000": "http://127.0.0.1:3000", "192.168.0.10:8080": "http://192.168.0.10:8080", "https://10.0.0.2/app/": "https://10.0.0.2:443/app"} {
		if got, err := s.proxyTarget(in); err != nil || got != out {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	want("proxy/remover", `{"nome":"loja.ana.bl"}`, 200)
	if n := len(cfg.Snapshot().Sites); n != 1 {
		t.Errorf("sites na configuração: %d", n)
	}
	// Sair encerra as duas permissões.
	want("sair", `{}`, 200)
	if g := siteGrants(); len(g) != 0 {
		t.Errorf("permissões depois de sair: %s", fmt.Sprint(g))
	}
}
