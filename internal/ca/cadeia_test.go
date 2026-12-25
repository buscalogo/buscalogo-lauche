package ca

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"buscalogo-agent/internal/config"
)

// emissaoDeTeste cria a chave de emissão (intermediária) assinada pela raiz.
func emissaoDeTeste(t *testing.T, raiz *Authority) *Authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{Organization: []string{"BuscaLogo"}, CommonName: "BuscaLogo Emissão"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, raiz.Cert, &key.PublicKey, raiz.Key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &Authority{Cert: cert, Key: key, PEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// cadeiaDeTeste assina um certificado de site com o emissor dado.
func cadeiaDeTeste(t *testing.T, emissor *Authority, ttl time.Duration, dominios ...string) (keyPEM, certPEM, chainPEM []byte) {
	t.Helper()
	keyPEM, csr, err := GenerateLeafKeyAndCSR(dominios)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, chainPEM, err = emissor.SignCSR(csr, dominios, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return keyPEM, certPEM, chainPEM
}

// emissorFalso faz o papel de um emissor na rede, contando os pedidos recebidos.
type emissorFalso struct {
	*httptest.Server
	pedidos atomic.Int32
}

func novoEmissorFalso(t *testing.T, emissor *Authority) *emissorFalso {
	t.Helper()
	e := &emissorFalso{}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.pedidos.Add(1)
		switch r.URL.Path {
		case "/api/ca/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"can_issue": true, "wildcard": true, "fingerprint_sha256": emissor.FingerprintSHA256()})
		case "/api/ca/root":
			_, _ = w.Write(emissor.PEM)
		case "/api/ca/issue":
			var req IssueRequest
			body, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			cert, chain, err := emissor.SignCSR([]byte(req.CSR), req.Domains, DefaultLeafTTL)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(IssueResponse{Cert: string(cert), Chain: string(chain)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.Close)
	return e
}

// helperDeTeste isola o diretório de dados e a rede (sem registry padrão da mesh).
func helperDeTeste(t *testing.T) *AgentHelper {
	t.Helper()
	t.Setenv("BUSCALOGO_HOME", t.TempDir())
	t.Setenv("BUSCALOGO_CA_ISSUERS", "")
	antes := config.DefaultRegistryYggIP
	config.DefaultRegistryYggIP = ""
	t.Cleanup(func() { config.DefaultRegistryYggIP = antes })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &AgentHelper{
		Cfg:     &config.Config{},
		SignKey: func() (ed25519.PrivateKey, error) { return key, nil },
	}
}

func gravaCadeia(t *testing.T, dir string, emissor *Authority, ttl time.Duration, dominios ...string) {
	t.Helper()
	key, cert, chain := cadeiaDeTeste(t, emissor, ttl, dominios...)
	if err := WriteLeafMaterial(dir, key, cert, chain); err != nil {
		t.Fatal(err)
	}
}

// arquivos devolve o conteúdo de tudo que está no diretório de certificados.
func arquivos(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func mesmosArquivos(t *testing.T, antes, depois map[string]string) {
	t.Helper()
	if len(antes) != len(depois) {
		t.Fatalf("%d arquivos antes, %d depois", len(antes), len(depois))
	}
	for nome, c := range antes {
		if depois[nome] != c {
			t.Fatalf("%s foi alterado", nome)
		}
	}
}

func cadeiaGravada(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ChainName))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPedeSoParaAAdministracao(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	outro := novoEmissorFalso(t, raiz)
	adm := novoEmissorFalso(t, emissaoDeTeste(t, raiz))
	h.Cfg.CA.IssueURL = outro.URL
	h.Resolve = func() []string { return []string{outro.URL} }
	if err := saveLastIssuerURL(outro.URL); err != nil {
		t.Fatal(err)
	}
	h.PolicyCA = func() []string { return []string{adm.URL} }

	if got := h.issueBases(); len(got) != 1 || got[0] != adm.URL {
		t.Fatalf("candidatos: %v", got)
	}
	dir := t.TempDir()
	if err := h.ensureLeaf([]string{"loja.bl"}, dir, [][]byte{raiz.PEM}); err != nil {
		t.Fatal(err)
	}
	if n := outro.pedidos.Load(); n != 0 {
		t.Fatalf("outro endereço recebeu %d pedidos", n)
	}
	if n := adm.pedidos.Load(); n != 1 {
		t.Fatalf("Administração recebeu %d pedidos, esperava só a emissão", n)
	}
	// Certificado bom: nada de pedir de novo.
	if err := h.ensureLeaf([]string{"loja.bl"}, dir, [][]byte{raiz.PEM}); err != nil {
		t.Fatal(err)
	}
	if n := adm.pedidos.Load(); n != 1 {
		t.Fatalf("pediu de novo (%d pedidos)", n)
	}
}

func TestTentaOsEnderecosDaAdministracaoEmOrdem(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	fora := httptest.NewServer(http.NotFoundHandler())
	fora.Close()
	adm := novoEmissorFalso(t, emissaoDeTeste(t, raiz))
	h.PolicyCA = func() []string { return []string{fora.URL, adm.URL} }
	if err := h.ensureLeaf([]string{"loja.bl"}, t.TempDir(), [][]byte{raiz.PEM}); err != nil {
		t.Fatal(err)
	}
	if adm.pedidos.Load() != 1 {
		t.Fatal("o segundo endereço não foi usado")
	}
}

func TestRenovaParaARaizNova(t *testing.T) {
	h := helperDeTeste(t)
	velha, nova := raizDeTeste(t), raizDeTeste(t)
	raizes := [][]byte{velha.PEM, nova.PEM}
	adm := novoEmissorFalso(t, emissaoDeTeste(t, nova))
	h.PolicyCA = func() []string { return []string{adm.URL} }
	dir := t.TempDir()
	gravaCadeia(t, dir, velha, DefaultLeafTTL, "loja.bl")

	if err := h.ensureLeaf([]string{"loja.bl"}, dir, raizes); err != nil {
		t.Fatal(err)
	}
	if adm.pedidos.Load() != 1 {
		t.Fatal("certificado da raiz antiga não foi renovado")
	}
	i, err := VerifyChain(cadeiaGravada(t, dir), raizes, []string{"loja.bl"}, time.Now())
	if err != nil || i != 1 {
		t.Fatalf("cadeia gravada: raiz=%d err=%v", i, err)
	}
	if n := len(splitRoots(cadeiaGravada(t, dir))); n != 2 {
		t.Fatalf("cadeia com %d certificados, esperava site + emissão", n)
	}
	// A chave de emissão não vira raiz confiável.
	if root := h.RootPEM(); strings.Contains(string(root), string(splitRoots(cadeiaGravada(t, dir))[1])) {
		t.Fatal("a intermediária entrou no cache de raízes")
	}
}

func TestAdministracaoForaDoArMantemCertificado(t *testing.T) {
	h := helperDeTeste(t)
	velha, nova := raizDeTeste(t), raizDeTeste(t)
	raizes := [][]byte{velha.PEM, nova.PEM}
	outro := novoEmissorFalso(t, velha)
	h.Cfg.CA.IssueURL = outro.URL
	adm := httptest.NewServer(http.NotFoundHandler())
	adm.Close()
	h.PolicyCA = func() []string { return []string{adm.URL} }
	dir := t.TempDir()
	gravaCadeia(t, dir, velha, DefaultLeafTTL, "loja.bl")
	antes := arquivos(t, dir)

	err := h.ensureLeaf([]string{"loja.bl"}, dir, raizes)
	if err == nil {
		t.Fatal("esperava erro")
	}
	if !errors.Is(err, ErrCertificadoAtualValido) {
		t.Fatalf("o certificado atual ainda serve e o erro deveria dizer isso: %v", err)
	}
	mesmosArquivos(t, antes, arquivos(t, dir))

	if err := h.forceEnsureLeaf([]string{"loja.bl"}, dir, raizes); err == nil {
		t.Fatal("esperava erro na renovação forçada")
	}
	mesmosArquivos(t, antes, arquivos(t, dir))

	if outro.pedidos.Load() != 0 {
		t.Fatal("voltou para a descoberta antiga")
	}
}

func TestSemCertificadoAproveitavelNaoHaOQueManter(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	adm := httptest.NewServer(http.NotFoundHandler())
	adm.Close()
	h.PolicyCA = func() []string { return []string{adm.URL} }
	for nome, prepara := range map[string]func(dir string){
		"sem arquivos": func(string) {},
		"outra raiz":   func(dir string) { gravaCadeia(t, dir, raizDeTeste(t), DefaultLeafTTL, "loja.bl") },
		"vencido": func(dir string) {
			gravaCadeia(t, dir, raiz, time.Nanosecond, "loja.bl")
			time.Sleep(1100 * time.Millisecond)
		},
	} {
		dir := t.TempDir()
		prepara(dir)
		err := h.ensureLeaf([]string{"loja.bl"}, dir, [][]byte{raiz.PEM})
		if err == nil || errors.Is(err, ErrCertificadoAtualValido) {
			t.Errorf("%s: err=%v", nome, err)
		}
	}
}

func TestRecusaCadeiaDeOutraRaiz(t *testing.T) {
	h := helperDeTeste(t)
	raiz, fora := raizDeTeste(t), raizDeTeste(t)
	adm := novoEmissorFalso(t, emissaoDeTeste(t, fora))
	h.PolicyCA = func() []string { return []string{adm.URL} }
	dir := t.TempDir()

	if err := h.ensureLeaf([]string{"loja.bl"}, dir, [][]byte{raiz.PEM}); err == nil {
		t.Fatal("aceitou cadeia de raiz desconhecida")
	}
	if got := arquivos(t, dir); len(got) != 0 {
		t.Fatalf("gravou %d arquivos", len(got))
	}
}

// Resposta que não serve (outra chave, domínio faltando) não vai para o disco.
func TestRecusaRespostaQueNaoCorrespondeAoPedido(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	_, cert, chain := cadeiaDeTeste(t, raiz, DefaultLeafTTL, "loja.bl")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(IssueResponse{Cert: string(cert), Chain: string(chain)})
	}))
	t.Cleanup(srv.Close)
	h.PolicyCA = func() []string { return []string{srv.URL} }
	for _, dominios := range [][]string{{"loja.bl"}, {"loja.bl", "outra.bl"}} {
		dir := t.TempDir()
		if err := h.ensureLeaf(dominios, dir, [][]byte{raiz.PEM}); err == nil {
			t.Fatalf("%v: aceitou", dominios)
		}
		if got := arquivos(t, dir); len(got) != 0 {
			t.Fatalf("%v: gravou %d arquivos", dominios, len(got))
		}
	}
}

// Gravação interrompida (chave nova ao lado do certificado antigo) é refeita.
func TestChaveQueNaoCombinaERefeita(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	adm := novoEmissorFalso(t, raiz)
	h.PolicyCA = func() []string { return []string{adm.URL} }
	dir := t.TempDir()
	gravaCadeia(t, dir, raiz, DefaultLeafTTL, "loja.bl")
	outraChave, _, _ := cadeiaDeTeste(t, raiz, DefaultLeafTTL, "loja.bl")
	if err := os.WriteFile(filepath.Join(dir, LeafKeyName), outraChave, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.ensureLeaf([]string{"loja.bl"}, dir, [][]byte{raiz.PEM}); err != nil {
		t.Fatal(err)
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(dir, ChainName), filepath.Join(dir, LeafKeyName)); err != nil {
		t.Fatal(err)
	}
}

func TestSemRegrasNovasNadaMuda(t *testing.T) {
	for nome, politica := range map[string]func() []string{
		"sem função":  nil,
		"sem regras":  func() []string { return nil },
		"lista vazia": func() []string { return []string{} },
	} {
		t.Run(nome, func(t *testing.T) {
			h := helperDeTeste(t)
			velha, nova := raizDeTeste(t), raizDeTeste(t)
			raizes := [][]byte{velha.PEM, nova.PEM}
			emissor := novoEmissorFalso(t, velha)
			h.Cfg.CA.IssueURL = emissor.URL
			h.PolicyCA = politica
			// Certificado da raiz antiga continua valendo.
			dir := t.TempDir()
			gravaCadeia(t, dir, velha, DefaultLeafTTL, "loja.bl")
			antes := arquivos(t, dir)
			if err := h.ensureLeaf([]string{"loja.bl"}, dir, raizes); err != nil {
				t.Fatal(err)
			}
			mesmosArquivos(t, antes, arquivos(t, dir))
			if emissor.pedidos.Load() != 0 {
				t.Fatal("pediu certificado sem precisar")
			}
			// Sem certificado: descoberta antiga (status) e depois a emissão.
			if err := h.ensureLeaf([]string{"loja.bl"}, t.TempDir(), raizes); err != nil {
				t.Fatal(err)
			}
			if n := emissor.pedidos.Load(); n != 2 {
				t.Fatalf("%d pedidos, esperava status + emissão", n)
			}
		})
	}
}

func TestVerificaCadeia(t *testing.T) {
	velha, nova, fora := raizDeTeste(t), raizDeTeste(t), raizDeTeste(t)
	raizes := [][]byte{velha.PEM, nova.PEM}
	emissao := emissaoDeTeste(t, nova)
	_, _, comEmissao := cadeiaDeTeste(t, emissao, time.Hour, "loja.bl", "outra.bl")
	_, _, direta := cadeiaDeTeste(t, velha, time.Hour, "loja.bl")
	_, _, desconhecida := cadeiaDeTeste(t, emissaoDeTeste(t, fora), time.Hour, "loja.bl")
	comRaiz := append(append([]byte{}, comEmissao...), nova.PEM...)
	estranhaComRaiz := append(append([]byte{}, desconhecida...), fora.PEM...)
	_, soFolha, _ := cadeiaDeTeste(t, emissao, time.Hour, "loja.bl")
	agora := time.Now()

	for nome, c := range map[string]struct {
		cadeia   []byte
		dominios []string
		quando   time.Time
		raiz     int // -1 = recusada
	}{
		"com intermediária":    {comEmissao, []string{"loja.bl", "outra.bl"}, agora, 1},
		"maiúsculas":           {comEmissao, []string{" LOJA.bl "}, agora, 1},
		"sem intermediária":    {direta, []string{"loja.bl"}, agora, 0},
		"raiz no fim":          {comRaiz, []string{"loja.bl"}, agora, 1},
		"raiz desconhecida":    {desconhecida, []string{"loja.bl"}, agora, -1},
		"raiz estranha no fim": {estranhaComRaiz, []string{"loja.bl"}, agora, -1},
		"falta a emissão":      {soFolha, []string{"loja.bl"}, agora, -1},
		"vencido":              {comEmissao, []string{"loja.bl"}, agora.Add(2 * time.Hour), -1},
		"outro domínio":        {comEmissao, []string{"banco.bl"}, agora, -1},
		"um dos dois falta":    {direta, []string{"loja.bl", "outra.bl"}, agora, -1},
		"sem domínios":         {comEmissao, nil, agora, -1},
		"vazia":                {nil, []string{"loja.bl"}, agora, -1},
	} {
		i, err := VerifyChain(c.cadeia, raizes, c.dominios, c.quando)
		if c.raiz < 0 {
			if err == nil {
				t.Errorf("%s: aceita (raiz %d)", nome, i)
			}
		} else if err != nil || i != c.raiz {
			t.Errorf("%s: raiz=%d err=%v", nome, i, err)
		}
	}
}

// Carrega os arquivos gravados como o servidor de sites faz e conecta um cliente que só
// confia na raiz: o handshake exige que a intermediária seja enviada.
func TestHandshakeComClienteQueSoConfiaNaRaiz(t *testing.T) {
	h := helperDeTeste(t)
	raiz := raizDeTeste(t)
	adm := novoEmissorFalso(t, emissaoDeTeste(t, raiz))
	h.PolicyCA = func() []string { return []string{adm.URL} }
	dir := t.TempDir()
	if err := h.ensureLeaf([]string{"loja.bl"}, dir, [][]byte{raiz.PEM}); err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, ChainName), filepath.Join(dir, LeafKeyName))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("oi"))
	}))
	srv.Listener.Close()
	srv.Listener = ln
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(raiz.PEM)
	cli := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "loja.bl"}}}
	resp, err := cli.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}
