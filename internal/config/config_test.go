package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDualStackAPIListen(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", "[::]:9970"},
		{"0.0.0.0:9970", "[::]:9970"},
		{"127.0.0.1:9970", "[::]:9970"},
		{"[::]:9970", "[::]:9970"},
		{":9988", "[::]:9988"},
		{"192.0.2.1:9970", "192.0.2.1:9970"},
	}
	for _, tc := range cases {
		got := DualStackAPIListen(tc.in)
		if got != tc.want {
			t.Fatalf("DualStackAPIListen(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestMergeJSON(t *testing.T) {
	c := Default()
	if c.Web.Port != 80 {
		t.Fatalf("default web port: %d", c.Web.Port)
	}
	if len(c.Sites) != 1 {
		t.Fatalf("default sites: %d", len(c.Sites))
	}

	if err := c.MergeJSON([]byte(`{"node":{"name":"Teste"}}`)); err != nil {
		t.Fatalf("MergeJSON: %v", err)
	}
	if c.Web.Port != 80 {
		t.Fatalf("web port perdido: %d", c.Web.Port)
	}
	if len(c.Sites) != 1 {
		t.Fatalf("sites perdido: %d", len(c.Sites))
	}
	if c.Node.Name != "Teste" {
		t.Fatalf("node name não atualizado: %s", c.Node.Name)
	}
}

func TestMergeJSONAfterLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	orig := Default()
	orig.path = p
	if err := orig.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := loadAtPath(p)
	if err != nil {
		t.Fatalf("loadAtPath: %v", err)
	}
	if len(loaded.Sites) != 1 {
		t.Fatalf("loaded sites: %d", len(loaded.Sites))
	}
	if err := loaded.MergeJSON([]byte(`{"node":{"name":"Teste"}}`)); err != nil {
		t.Fatalf("MergeJSON: %v", err)
	}
	if loaded.Web.Port != 80 {
		t.Fatalf("web port perdido: %d", loaded.Web.Port)
	}
	if len(loaded.Sites) != 1 {
		t.Fatalf("sites perdido: %d", len(loaded.Sites))
	}
	_ = os.Remove(p)
}

func TestMergeJSONP2P(t *testing.T) {
	c := Default()
	c.P2P.Enabled = BoolPtr(false)
	if err := c.MergeJSON([]byte(`{"p2p":{"enabled":true,"signaling_urls":["ws://localhost:3001"],"max_results_per_query":25}}`)); err != nil {
		t.Fatalf("MergeJSON p2p: %v", err)
	}
	if !c.P2PEnabled() {
		t.Fatal("p2p.enabled não aplicado")
	}
	if len(c.P2P.SignalingURLs) != 1 || c.P2P.SignalingURLs[0] != "ws://localhost:3001" {
		t.Fatalf("signaling_urls: %v", c.P2P.SignalingURLs)
	}
	if c.P2P.MaxResultsPerQuery != 25 {
		t.Fatalf("max_results_per_query: %d", c.P2P.MaxResultsPerQuery)
	}
}

func TestSnapshotIncludesP2P(t *testing.T) {
	c := Default()
	c.P2P.SignalingURLs = []string{"wss://api.buscalogo.com", "ws://localhost:3001"}
	snap := c.Snapshot()
	if !snap.P2P.EnabledOrDefault() {
		t.Fatal("snapshot p2p.enabled missing")
	}
	if len(snap.P2P.SignalingURLs) != 2 {
		t.Fatalf("snapshot signaling_urls: %v", snap.P2P.SignalingURLs)
	}
}

func TestP2PYAMLRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := Default()
	c.path = filepath.Join(dir, "config.yaml")
	c.P2P.SignalingURLs = []string{"wss://api.buscalogo.com"}
	yamlText, err := c.P2PYAML()
	if err != nil {
		t.Fatalf("P2PYAML: %v", err)
	}
	c.P2P.Enabled = BoolPtr(false)
	c.P2P.SignalingURLs = nil
	if err := c.ApplyP2PYAML(yamlText); err != nil {
		t.Fatalf("ApplyP2PYAML: %v", err)
	}
	if !c.P2PEnabled() {
		t.Fatal("p2p.enabled not restored from yaml")
	}
	if len(c.P2P.SignalingURLs) != 1 {
		t.Fatalf("signaling_urls: %v", c.P2P.SignalingURLs)
	}
}

func TestResetP2P(t *testing.T) {
	dir := t.TempDir()
	c := Default()
	c.path = filepath.Join(dir, "config.yaml")
	c.P2P.Enabled = BoolPtr(false)
	c.P2P.SignalingURLs = []string{"ws://custom:9999"}
	c.P2P.MaxResultsPerQuery = 10
	if err := c.ResetP2P(); err != nil {
		t.Fatalf("ResetP2P: %v", err)
	}
	def := DefaultP2P()
	if c.P2PEnabled() != def.EnabledOrDefault() {
		t.Fatalf("enabled: %v", c.P2PEnabled())
	}
	if len(c.P2P.SignalingURLs) != 1 || c.P2P.SignalingURLs[0] != def.SignalingURLs[0] {
		t.Fatalf("urls: %v", c.P2P.SignalingURLs)
	}
	if c.P2P.MaxResultsPerQuery != def.MaxResultsPerQuery {
		t.Fatalf("max: %d", c.P2P.MaxResultsPerQuery)
	}
}

func TestP2PEnabledDefaultWhenOmittedInYAML(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	cfg := `node:
  name: Test
p2p:
  signaling_urls:
    - wss://api.buscalogo.com
  max_results_per_query: 50
`
	if err := os.WriteFile(p, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadAtPath(p)
	if err != nil {
		t.Fatalf("loadAtPath: %v", err)
	}
	if !loaded.P2PEnabled() {
		t.Fatal("p2p deve estar habilitado por padrão quando enabled omitido no yaml")
	}
}

func TestDefaultP2PEnabledOnFreshInstall(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	loaded, err := loadAtPath(p)
	if err != nil {
		t.Fatalf("loadAtPath: %v", err)
	}
	if !loaded.P2PEnabled() {
		t.Fatal("instalação nova deve ter P2P habilitado")
	}
	if len(loaded.P2P.SignalingURLs) != 1 {
		t.Fatalf("signaling urls: %v", loaded.P2P.SignalingURLs)
	}
}

func TestApplyDNSClientDefaults(t *testing.T) {
	c := Default()
	c.Scraper.Enabled = true
	c.CouchDB.Enabled = true
	c.DNS.ExternalListen = true
	if err := c.ApplyDNSClientDefaults(); err != nil {
		t.Fatal(err)
	}
	if c.Scraper.Enabled || c.CouchDB.Enabled || c.P2PEnabled() {
		t.Errorf("perfil dns não pode contribuir: scraper=%v couch=%v p2p=%v", c.Scraper.Enabled, c.CouchDB.Enabled, c.P2PEnabled())
	}
	if !c.Yggdrasil.Enabled || !c.DNS.Enabled || !c.RegistryEnabled() {
		t.Errorf("perfil dns precisa de mesh + DNS + ledger: ygg=%v dns=%v ledger=%v", c.Yggdrasil.Enabled, c.DNS.Enabled, c.RegistryEnabled())
	}
	if c.DNS.ExternalListen || c.Web.ExternalListen || c.Web.TLS.Enabled {
		t.Errorf("perfil dns não pode expor nada na malha")
	}
	if c.API.Listen != "127.0.0.1:9970" {
		t.Errorf("painel deve ficar em loopback, veio %q", c.API.Listen)
	}
}

// O painel salva a config mudando uma parte dela; as outras não podem voltar ao padrão.
func TestSalvarPreservaRegistroECertificados(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	c := Default()
	c.Registry = Registry{Enabled: BoolPtr(false), Engine: "sqlite", Path: "/dados/registro", GossipTopic: "t", ListenPort: 4555,
		BootstrapPeers: []string{"200::1"}, StaticPeers: []string{"200::2"}, BootstrapURL: "http://x", PeerStaleAfter: "1m", PeerOfflineAfter: "2h", PeerPruneAfter: "3h", PeerExchangeInterval: "4s"}
	c.CA = CA{IssueURL: "http://ca", RenewBefore: "48h", GenerateIfMissing: true}
	registro, ca := c.Registry, c.CA
	confere := func(onde string, d Data) {
		t.Helper()
		if !reflect.DeepEqual(d.Registry, registro) || !reflect.DeepEqual(d.CA, ca) {
			t.Errorf("%s: %+v %+v", onde, d.Registry, d.CA)
		}
	}
	confere("cópia", c.Snapshot())
	if err := c.MergeJSON([]byte(`{"node":{"name":"novo"}}`)); err != nil {
		t.Fatal(err)
	}
	confere("salvar uma parte", c.Data)
	inteira, _ := json.Marshal(c.PublicSnapshot())
	if err := c.MergeJSON(inteira); err != nil {
		t.Fatal(err)
	}
	confere("salvar inteira", c.Data)
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	lida, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	confere("no disco", lida.Data)
}

// A cópia não divide listas com a config: mexer nela, ou uma gravação recusada, não muda nada.
func TestCopiaDaConfigEIndependente(t *testing.T) {
	var c Config
	var enche func(v reflect.Value)
	enche = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				enche(v.Field(i))
			}
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 4))
			enche(v.Index(0))
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			enche(v.Elem())
		case reflect.String:
			v.SetString("a")
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Int, reflect.Int64:
			v.SetInt(7)
		}
	}
	enche(reflect.ValueOf(&c.Data).Elem())
	antes, _ := json.Marshal(c.Data)
	copia := c.Snapshot()
	if b, _ := json.Marshal(copia); string(b) != string(antes) {
		t.Errorf("a cópia perdeu campos:\n%s\n%s", antes, b)
	}
	var muda func(v reflect.Value)
	muda = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				muda(v.Field(i))
			}
		case reflect.Slice:
			for i := range v.Len() {
				muda(v.Index(i))
			}
		case reflect.Pointer:
			muda(v.Elem())
		case reflect.String:
			v.SetString("b")
		case reflect.Bool:
			v.SetBool(false)
		}
	}
	muda(reflect.ValueOf(&copia).Elem())
	if agora, _ := json.Marshal(c.Data); string(agora) != string(antes) {
		t.Errorf("mexer na cópia mudou a config:\n%s\n%s", antes, agora)
	}
}
