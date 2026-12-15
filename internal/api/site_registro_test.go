package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/dono"
	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/store"
)

func TestSiteDeRegistro(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	st, err := store.Open("badger", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Default()
	cfg.API.Listen = "127.0.0.1:9970"
	s := New(cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, ledger.NewEngine(st, nil), nil)
	s.SetProfile(ProfileDNS)
	s.SetOwnerKeys(dono.New(t.TempDir()))
	call := func(method, path, origin, body string, mod ...string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host, r.RemoteAddr = "127.0.0.1:9970", "127.0.0.1:1234"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if len(mod) > 0 {
			r.RemoteAddr = mod[0]
		}
		if len(mod) > 1 {
			r.Header.Set("X-Forwarded-For", mod[1])
		}
		w := httptest.NewRecorder()
		s.srv.Handler.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	const site, local = "https://registro.bl", "http://127.0.0.1:9970"
	want := func(name string, code int, got int, body string) {
		t.Helper()
		if code != got {
			t.Errorf("%s: %d %s", name, got, body)
		}
	}
	for _, o := range []string{"", "https://mau.bl", "http://registro.bl", "https://registro.bl.mau.bl", "null", local} {
		c, b := call("GET", "/api/site/estado", o, "")
		want("estado de "+o, 403, c, b)
	}
	c, b := call("GET", "/api/site/estado", site, "", "[200::9]:1")
	want("pedido da rede", 403, c, b)
	c, b = call("GET", "/api/site/estado", site, "", "127.0.0.1:1", "200::9")
	want("pedido repassado", 403, c, b)
	c, b = call("GET", "/api/site/estado", site, "")
	if c != 200 || strings.Contains(b, "chave") || !strings.Contains(b, `"autorizado":false`) {
		t.Errorf("antes de autorizar: %d %s", c, b)
	}
	c, b = call("POST", "/api/site/registrar", site, `{"dominio":"x1.bl"}`)
	want("registrar sem autorização", 401, c, b)
	for _, o := range []string{site, "https://mau.bl", "", "http://127.0.0.1:3000"} {
		c, b = call("POST", "/api/site/autorizar", o, `{"site":"https://registro.bl"}`)
		want("site se autorizando: "+o, 403, c, b)
	}
	c, b = call("POST", "/api/site/autorizar", local, `{"site":"https://mau.bl"}`)
	want("autorizar outro site", 400, c, b)
	c, b = call("POST", "/api/site/autorizar", local, `{"site":"https://registro.bl"}`)
	want("autorizar", 200, c, b)
	c, b = call("GET", "/api/site/estado", site, "")
	if c != 200 || !strings.Contains(b, `"cadastro_ativo":true`) {
		t.Errorf("depois de autorizar: %d %s", c, b)
	}
	c, b = call("GET", "/api/site/estado", "https://register.bl", "")
	if strings.Contains(b, "cadastro_ativo") {
		t.Errorf("a autorização valeu para outro site: %s", b)
	}
	for _, p := range []string{"codigo", "transferir", "recuperar", "registrar"} {
		c, b = call("POST", "/api/dominios/"+p, site, `{}`)
		want("ação só do aplicativo: "+p, 403, c, b)
	}
	c, b = call("POST", "/api/site/sair", site, "")
	want("sair", 200, c, b)
	c, b = call("POST", "/api/site/endereco", site, `{"dominio":"x1.bl"}`)
	want("depois de sair", 401, c, b)
}
