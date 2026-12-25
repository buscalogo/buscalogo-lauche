package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func comSegredos(t *testing.T) *Config {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	c := Default()
	c.API.Token = "segredo-token"
	c.CouchDB.AdminPassword = "segredo-couch"
	c.Yggdrasil.Peers = []string{"tls://a.exemplo:1?key=00aa&password=segredo-peer", "tcp://b.exemplo:2"}
	c.P2P.SignalingURLs = []string{"wss://ana:segredo-sinal@s.exemplo"}
	c.Sites = []Site{{Host: "x.bl", Type: "proxy", Upstream: "http://ana:segredo-site@127.0.0.1:3000/?v=1"}}
	return c
}

func TestConfigPublicaNaoTemSegredos(t *testing.T) {
	c := comSegredos(t)
	b, err := json.Marshal(c.PublicSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "segredo") {
		t.Errorf("a config pública entrega segredos: %s", b)
	}
	for _, quer := range []string{"key=00aa", "tcp://b.exemplo:2", "127.0.0.1:3000/?v=1"} {
		if !strings.Contains(string(b), quer) {
			t.Errorf("faltou %q: %s", quer, b)
		}
	}
	if c.Yggdrasil.Peers[0] != "tls://a.exemplo:1?key=00aa&password=segredo-peer" {
		t.Error("mascarar mudou a config de verdade")
	}
}

// O painel devolve a config inteira ao salvar: o que veio mascarado não pode virar o valor.
func TestSalvarConfigMascaradaPreservaOsSegredos(t *testing.T) {
	c := comSegredos(t)
	d := c.PublicSnapshot()
	d.Node.Name = "novo-nome"
	d.Yggdrasil.Peers = append([]string{"tcp://novo.exemplo:3"}, d.Yggdrasil.Peers...)
	b, _ := json.Marshal(d)
	if err := c.MergeJSON(b); err != nil {
		t.Fatal(err)
	}
	quer := comSegredos(t)
	if c.Node.Name != "novo-nome" || c.API.Token != quer.API.Token || c.CouchDB.AdminPassword != quer.CouchDB.AdminPassword ||
		c.P2P.SignalingURLs[0] != quer.P2P.SignalingURLs[0] || c.Sites[0].Upstream != quer.Sites[0].Upstream {
		t.Errorf("segredos perdidos ao salvar")
	}
	if len(c.Yggdrasil.Peers) != 3 || c.Yggdrasil.Peers[1] != quer.Yggdrasil.Peers[0] {
		t.Errorf("peers perdidos ao salvar")
	}
	if err := c.MergeJSON([]byte(`{"couchdb":{"admin_password":"outra"},"api":{"token":"outro"}}`)); err != nil {
		t.Fatal(err)
	}
	if c.CouchDB.AdminPassword != "outra" || c.API.Token != "outro" {
		t.Error("trocar de verdade deixou de funcionar")
	}
}

// Versões até a 0.1.33 gravavam a máscara como se fosse a senha da API.
func TestMascaraGravadaNaoValeComoSenha(t *testing.T) {
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	c.API.Token = "***"
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(); err != nil || c.API.Token != "" {
		t.Errorf("token %q, %v", c.API.Token, err)
	}
}

// Mudar o endereço e deixar a máscara no lugar da senha não pode gravar "***" como senha.
func TestMascaraSemSenhaGuardadaERecusada(t *testing.T) {
	for _, corpo := range []string{
		`{"yggdrasil":{"peers":["tls://outro.exemplo:1?key=00aa&password=***"]}}`,
		`{"p2p":{"signaling_urls":["wss://ana:***@outro.exemplo"]}}`,
		`{"sites":[{"host":"x.bl","type":"proxy","upstream":"http://ana:***@127.0.0.1:4000"}]}`,
		`{"sites":[{"host":"novo.bl","type":"proxy","upstream":"http://ana:***@127.0.0.1:3000/?v=1"}]}`,
	} {
		c := comSegredos(t)
		antes, _ := json.Marshal(c.Snapshot())
		err := c.MergeJSON([]byte(corpo))
		if err == nil || !strings.Contains(err.Error(), "senha") {
			t.Errorf("%s: %v", corpo, err)
		}
		if agora, _ := json.Marshal(c.Snapshot()); string(agora) != string(antes) {
			t.Errorf("%s: a config mudou mesmo assim", corpo)
		}
	}
	c := comSegredos(t)
	if err := c.SetP2P(P2P{SignalingURLs: []string{"wss://ana:***@s.exemplo"}}); err != nil || c.P2P.SignalingURLs[0] != "wss://ana:segredo-sinal@s.exemplo" {
		t.Errorf("a senha guardada se perdeu: %v", err)
	}
	if err := c.SetP2P(P2P{SignalingURLs: []string{"wss://ana:***@outro"}}); err == nil {
		t.Error("gravou a máscara")
	}
}
