package account

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/guarda"
	"buscalogo-agent/internal/logx"
	"buscalogo-agent/internal/paths"
)

// ErrContaExiste recusa criar uma conta por cima da que já está neste computador.
var ErrContaExiste = errors.New("este computador já tem uma conta, e os domínios dela só podem ser mudados com a chave que está aqui; entre com essa conta ou restaure o backup dela")

// ErrChaveServe recusa a troca de quem perdeu a chave quando ela está aqui e funciona.
var ErrChaveServe = errors.New("a chave da conta deste computador está funcionando; entre com essa conta ou restaure o backup dela")

// ErrChaveDanificada recusa entrar quando o arquivo da chave existe, mas não serve.
var ErrChaveDanificada = errors.New("a chave desta conta está danificada ou ilegível neste computador; restaure o backup da conta (arquivo salvo com “Baixar backup + chave”)")

// ErrSemChave recusa entrar quando a chave da conta sumiu do computador.
var ErrSemChave = errors.New("a chave desta conta não está neste computador, e sem ela não dá para entrar nem cuidar dos domínios; restaure o backup da conta (arquivo salvo com “Baixar backup + chave”)")

const (
	usersDB    = "buscalogo_main"
	configDB   = "buscalogo_config"
	serverDoc  = "server_config"
	exportVer  = "2.0"
	exportVer1 = "1.0"
	bcryptCost = 10
	cookieName = "bl_account_session"
)

// CreatedBy é a autoria embutida nos scrapes (compatível com bl-scraper-server + chave).
type CreatedBy struct {
	ServerID    string `json:"serverId"`
	UserID      string `json:"userId"`
	DisplayName string `json:"displayName"`
	PublicKey   string `json:"publicKey,omitempty"`
}

// PublicUser é o perfil sem segredos.
type PublicUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	PublicKey   string `json:"publicKey"`
	CreatedAt   string `json:"createdAt"`
}

type userDoc struct {
	ID           string `json:"_id"`
	Rev          string `json:"_rev,omitempty"`
	DocType      string `json:"doc_type"`
	UserID       string `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	PasswordHash string `json:"password_hash"`
	PublicKey    string `json:"public_key"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`

	// doArquivo: o banco respondeu, mas a cópia em arquivo é mais nova, ou só ela existe.
	doArquivo bool
}

// maisNovo compara a data da última mudança; uma data que não se lê é a mais antiga.
func (d *userDoc) maisNovo(que *userDoc) bool {
	a, _ := time.Parse(time.RFC3339, d.UpdatedAt)
	b, _ := time.Parse(time.RFC3339, que.UpdatedAt)
	return a.After(b)
}

type serverConfigDoc struct {
	ID       string `json:"_id"`
	Rev      string `json:"_rev,omitempty"`
	DocType  string `json:"doc_type"`
	ServerID string `json:"server_id"`
}

// Backup é o JSON de export (v2 inclui privateKey).
type Backup struct {
	ExportVersion string `json:"exportVersion"`
	ExportedAt    string `json:"exportedAt"`
	Source        string `json:"source"`
	ServerID      string `json:"serverId"`
	User          struct {
		ID          string `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		PublicKey   string `json:"publicKey,omitempty"`
		CreatedAt   string `json:"createdAt"`
	} `json:"user"`
	PrivateKey string `json:"privateKey,omitempty"`
}

// Service gerencia conta local, chave ed25519 e sessão.
type Service struct {
	cdb *couchdb.Service
	buf *logx.Buffer

	trocaMu sync.Mutex // criar e restaurar conta, um por vez

	mu         sync.Mutex
	serverID   string
	sessionTok string
	sessionUID string
	privKey    ed25519.PrivateKey
	pubKeyHex  string
	user       *PublicUser
}

func New(cdb *couchdb.Service, buf *logx.Buffer) *Service {
	return &Service{cdb: cdb, buf: buf}
}

// useCouch: persiste em CouchDB quando habilitado; senão usa ficheiros em identity/.
func (s *Service) useCouch() bool {
	return s != nil && s.cdb != nil && s.cdb.Enabled()
}

func (s *Service) available() error {
	if s == nil {
		return fmt.Errorf("serviço de conta indisponível")
	}
	return nil
}

// StorageBackend descreve onde a conta está guardada.
func (s *Service) StorageBackend() string {
	if s.useCouch() {
		return "couchdb"
	}
	return "file"
}

func keyPath() (string, error) {
	data, err := paths.Data()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(data, "identity")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "account.key"), nil
}

func sessionPath() (string, error) {
	data, err := paths.Data()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(data, "identity")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "session.json"), nil
}

type sessionFile struct {
	Token  string `json:"token"`
	UserID string `json:"userId"`
}

func (s *Service) EnsureServerID() (string, error) {
	if err := s.available(); err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.serverID != "" {
		id := s.serverID
		s.mu.Unlock()
		return id, nil
	}
	s.mu.Unlock()

	if !s.useCouch() {
		if id, err := loadServerIDFile(); err == nil && id != "" {
			s.mu.Lock()
			s.serverID = id
			s.mu.Unlock()
			return id, nil
		}
		id := newUUID()
		if err := saveServerIDFile(id); err != nil {
			return "", err
		}
		s.mu.Lock()
		s.serverID = id
		s.mu.Unlock()
		if s.buf != nil {
			s.buf.Infof("account", "server_id gerado (ficheiro): %s", id)
		}
		return id, nil
	}

	_ = s.cdb.EnsureDB(configDB)
	body, rev, err := s.cdb.GetDoc(configDB, serverDoc)
	if err == nil && len(body) > 0 {
		var doc serverConfigDoc
		if json.Unmarshal(body, &doc) == nil && doc.ServerID != "" {
			s.mu.Lock()
			s.serverID = doc.ServerID
			s.mu.Unlock()
			_ = saveServerIDFile(doc.ServerID) // espelho local
			return doc.ServerID, nil
		}
		_ = rev
	}

	id := newUUID()
	doc := serverConfigDoc{
		ID:       serverDoc,
		DocType:  "server_config",
		ServerID: id,
	}
	if rev != "" {
		doc.Rev = rev
	}
	raw, _ := json.Marshal(doc)
	if err := s.cdb.PutDoc(configDB, serverDoc, raw); err != nil {
		// race: relê
		if body2, _, err2 := s.cdb.GetDoc(configDB, serverDoc); err2 == nil {
			var doc2 serverConfigDoc
			if json.Unmarshal(body2, &doc2) == nil && doc2.ServerID != "" {
				s.mu.Lock()
				s.serverID = doc2.ServerID
				s.mu.Unlock()
				_ = saveServerIDFile(doc2.ServerID)
				return doc2.ServerID, nil
			}
		}
		// CouchDB caiu: fallback ficheiro
		if sid, err2 := loadServerIDFile(); err2 == nil && sid != "" {
			s.mu.Lock()
			s.serverID = sid
			s.mu.Unlock()
			return sid, nil
		}
		if err2 := saveServerIDFile(id); err2 == nil {
			s.mu.Lock()
			s.serverID = id
			s.mu.Unlock()
			if s.buf != nil {
				s.buf.Warnf("account", "server_id em ficheiro (CouchDB falhou: %v)", err)
			}
			return id, nil
		}
		return "", err
	}
	s.mu.Lock()
	s.serverID = id
	s.mu.Unlock()
	_ = saveServerIDFile(id)
	if s.buf != nil {
		s.buf.Infof("account", "server_id gerado: %s", id)
	}
	return id, nil
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func generateKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// temConta diz se já há uma chave ou um cadastro neste computador. Uma chave danificada também
// conta: ela pode ser recuperável.
func (s *Service) temConta() (bool, error) {
	path, err := keyPath()
	if err != nil {
		return false, err
	}
	if _, err := os.Lstat(path); err == nil {
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("conferir se já existe uma conta: %w", err)
	}
	return s.TemCadastro()
}

// trocaChave é variável só para o teste simular uma falha do disco.
var trocaChave = (*guarda.Novo).Troca

// trocaConta grava o cadastro e a chave. A chave atual só sai do lugar no último passo, de uma
// vez, e fica guardada em outro arquivo da mesma pasta; se algo falhar antes, tudo continua como
// estava. Quem chama segura trocaMu e já validou os dados.
func (s *Service) trocaConta(doc *userDoc, priv ed25519.PrivateKey) (err error) {
	path, err := keyPath()
	if err != nil {
		return err
	}
	chave := []byte(hex.EncodeToString(priv))
	nova, err := guarda.Prepara(path, chave)
	if err != nil {
		return fmt.Errorf("gravar a chave: %w", err)
	}
	defer nova.Descarta()
	copia := ""
	if atual, rerr := os.ReadFile(path); rerr != nil || !bytes.Equal(bytes.TrimSpace(atual), chave) {
		if copia, err = guarda.Separa(path); err != nil {
			return fmt.Errorf("guardar a chave anterior: %w", err)
		}
	}
	defer func() {
		if err != nil && copia != "" {
			_ = os.Remove(copia)
		}
	}()

	anterior, errAnterior := s.findByID(doc.UserID)
	doc.Rev = s.userRev(doc.ID)
	if err := s.putUser(doc); err != nil {
		return fmt.Errorf("gravar o cadastro: %w", err)
	}
	if err := trocaChave(nova); err != nil {
		if errAnterior == nil {
			s.desfazCadastro(doc, anterior)
		}
		return fmt.Errorf("gravar a chave: %w", err)
	}
	if copia != "" && s.buf != nil {
		s.buf.Warnf("account", "a chave anterior ficou guardada em %s", copia)
	}
	return nil
}

// userRev devolve a revisão atual do cadastro no CouchDB, ou "" se não houver.
func (s *Service) userRev(docID string) string {
	if !s.useCouch() {
		return ""
	}
	_, rev, err := s.cdb.GetDoc(usersDB, docID)
	if err != nil {
		return ""
	}
	return rev
}

// desfazCadastro volta o cadastro ao que era antes de uma troca que não terminou.
func (s *Service) desfazCadastro(doc, anterior *userDoc) {
	rev := s.userRev(doc.ID)
	if anterior != nil {
		anterior.Rev = rev
		if err := s.putUser(anterior); err != nil && s.buf != nil {
			s.buf.Errorf("account", "desfazer o cadastro: %v", err)
		}
		return
	}
	if rev != "" {
		_ = s.cdb.DeleteDoc(usersDB, doc.ID, rev)
	}
	if p, err := userFilePath(doc.UserID); err == nil {
		_ = os.Remove(p)
	}
}

// chaveDoTexto lê a chave em hexadecimal e confere se as duas metades dela combinam.
func chaveDoTexto(texto string) (ed25519.PrivateKey, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(texto))
	if err != nil || len(raw) != ed25519.PrivateKeySize || !bytes.Equal(raw, ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])) {
		return nil, errors.New("chave privada inválida")
	}
	return ed25519.PrivateKey(raw), nil
}

// situacaoDaChave diz se dá para entrar com a chave deste computador: "ok", "ausente",
// "danificada" ou "outra", quando ela não é de nenhum cadastro. A tela de entrada usa isto para
// oferecer uma saída a quem não tem backup.
func (s *Service) situacaoDaChave() string {
	priv, err := readPrivateKey()
	if errors.Is(err, os.ErrNotExist) {
		return "ausente"
	}
	if err != nil {
		return "danificada"
	}
	docs, err := s.cadastros()
	pub := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	if err == nil && len(docs) > 0 && !slices.ContainsFunc(docs, func(d *userDoc) bool { return d.PublicKey == "" || d.PublicKey == pub }) {
		return "outra"
	}
	return "ok"
}

// temArquivoDeChave diz se há um arquivo de chave, bom ou não. Na dúvida, há.
func temArquivoDeChave() bool {
	path, err := keyPath()
	if err != nil {
		return false
	}
	_, err = os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func readPrivateKey() (ed25519.PrivateKey, error) {
	path, err := keyPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return chaveDoTexto(string(b))
}

// cadastros devolve todos os cadastros deste computador.
func (s *Service) cadastros() ([]*userDoc, error) {
	if !s.useCouch() {
		return loadUserFiles()
	}
	rows, err := s.cdb.ListDocsPaged(usersDB, "user_", "user_\ufff0", 500, 0)
	if err != nil {
		// CouchDB fora do ar: vale a cópia em arquivo.
		if docs, err2 := loadUserFiles(); err2 == nil && len(docs) > 0 {
			return docs, nil
		}
		return nil, err
	}
	var out []*userDoc
	for _, row := range rows {
		var doc userDoc
		if json.Unmarshal(row.Doc, &doc) != nil || doc.DocType != "user" {
			continue
		}
		doc.ID, doc.Rev = row.ID, row.Rev
		if doc.UserID == "" {
			doc.UserID = strings.TrimPrefix(row.ID, "user_")
		}
		out = append(out, &doc)
	}
	return comAsCopias(out), nil
}

// comAsCopias junta aos cadastros do banco os que estão em arquivo: sem o banco, a conta é
// restaurada e gravada só ali. Quando as duas cópias discordam, vale a mais nova; no empate, o banco.
func comAsCopias(docs []*userDoc) []*userDoc {
	copias, _ := loadUserFiles()
	for _, c := range copias {
		c.doArquivo = true
		i := slices.IndexFunc(docs, func(d *userDoc) bool { return d.UserID == c.UserID })
		if i < 0 {
			docs = append(docs, c)
		} else if c.maisNovo(docs[i]) {
			docs[i] = c
		}
	}
	return docs
}

// igualaCopias acerta a cópia que falta ou ficou para trás, no arquivo ou no banco. Quem chama já
// conferiu que o cadastro é da chave deste computador. Uma falha não impede de entrar: fica para a próxima.
func (s *Service) igualaCopias(doc *userDoc) {
	if !s.useCouch() || !s.trocaMu.TryLock() {
		return // uma troca em andamento já grava as duas
	}
	defer s.trocaMu.Unlock()
	if doc.doArquivo {
		doc.Rev = s.userRev(doc.ID)
		raw, _ := json.Marshal(doc)
		_ = s.cdb.EnsureDB(usersDB)
		if err := s.cdb.PutDoc(usersDB, doc.ID, raw); err != nil && s.buf != nil {
			s.buf.Warnf("account", "levar o cadastro ao banco: %v", err)
		}
		return
	}
	if copia, err := loadUserFile(doc.UserID); err == nil && copia != nil && !doc.maisNovo(copia) {
		return
	}
	if err := saveUserFile(doc); err != nil && s.buf != nil {
		s.buf.Warnf("account", "copiar o cadastro em arquivo: %v", err)
	}
}

// findByUsername devolve os cadastros com esse nome. Pode haver mais de um: criar uma conta e
// depois restaurar o backup de outra com o mesmo nome deixa os dois.
func (s *Service) findByUsername(username string) ([]*userDoc, error) {
	docs, err := s.cadastros()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(docs, func(d *userDoc) bool {
		return !strings.EqualFold(d.Username, strings.TrimSpace(username))
	}), nil
}

func (s *Service) findByID(userID string) (*userDoc, error) {
	if !s.useCouch() {
		return loadUserFile(userID)
	}
	body, rev, err := s.cdb.GetDoc(usersDB, "user_"+userID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			// Só a cópia em arquivo tem o cadastro, ou ninguém tem.
			doc, err := loadUserFile(userID)
			if doc != nil {
				doc.doArquivo = true
			}
			return doc, err
		}
		if doc, err2 := loadUserFile(userID); err2 == nil && doc != nil {
			return doc, nil
		}
		return nil, err
	}
	var doc userDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if doc.DocType != "user" {
		return nil, nil
	}
	doc.ID = "user_" + userID
	doc.Rev = rev
	if doc.UserID == "" {
		doc.UserID = userID
	}
	if copia, err := loadUserFile(userID); err == nil && copia != nil && copia.maisNovo(&doc) {
		copia.doArquivo = true
		return copia, nil
	}
	return &doc, nil
}

func (s *Service) putUser(doc *userDoc) error {
	if doc == nil {
		return fmt.Errorf("userDoc nulo")
	}
	if !s.useCouch() {
		return saveUserFile(doc)
	}
	_ = s.cdb.EnsureDB(usersDB)
	raw, _ := json.Marshal(doc)
	if err := s.cdb.PutDoc(usersDB, doc.ID, raw); err != nil {
		if err2 := saveUserFile(doc); err2 == nil {
			if s.buf != nil {
				s.buf.Warnf("account", "utilizador gravado em ficheiro (CouchDB: %v)", err)
			}
			return nil
		}
		return err
	}
	_ = saveUserFile(doc) // espelho
	return nil
}

func publicFromDoc(doc *userDoc) *PublicUser {
	return &PublicUser{
		ID:          doc.UserID,
		Username:    doc.Username,
		DisplayName: doc.DisplayName,
		PublicKey:   doc.PublicKey,
		CreatedAt:   doc.CreatedAt,
	}
}

func newSessionToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Service) setSession(user *PublicUser, priv ed25519.PrivateKey) (token string, err error) {
	token, err = newSessionToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.sessionTok = token
	s.sessionUID = user.ID
	s.user = user
	s.privKey = priv
	s.pubKeyHex = user.PublicKey
	s.mu.Unlock()
	_ = s.writeSessionFile(token, user.ID)
	return token, nil
}

func (s *Service) writeSessionFile(token, userID string) error {
	path, err := sessionPath()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(sessionFile{Token: token, UserID: userID})
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func (s *Service) clearSessionFile() {
	path, err := sessionPath()
	if err != nil {
		return
	}
	_ = os.Remove(path)
}

func (s *Service) clearSession() {
	s.mu.Lock()
	s.sessionTok = ""
	s.sessionUID = ""
	s.user = nil
	s.privKey = nil
	s.pubKeyHex = ""
	s.mu.Unlock()
	s.clearSessionFile()
}

// CookieName retorna o nome do cookie de sessão.
func CookieName() string { return cookieName }

// SessionToken devolve o token atual (para renovar cookie após restore).
func (s *Service) SessionToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionTok
}

// RestoreSession recarrega sessão persistida (sobrevive a reinício do Agent).
func (s *Service) RestoreSession() {
	s.mu.Lock()
	if s.user != nil && len(s.privKey) == ed25519.PrivateKeySize {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	path, err := sessionPath()
	if err != nil {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	var sf sessionFile
	if json.Unmarshal(raw, &sf) != nil || sf.Token == "" || sf.UserID == "" {
		if s.buf != nil {
			s.buf.Warnf("account", "session.json inválido — ignorando")
		}
		return
	}
	doc, err := s.findByID(sf.UserID)
	if err != nil {
		// store ainda a subir / falha transitória: NÃO apagar a sessão.
		if s.buf != nil {
			s.buf.Warnf("account", "restore sessão adiado (%s): %v", s.StorageBackend(), err)
		}
		return
	}
	if doc == nil {
		// Usuário realmente sumiu do banco — aí sim limpa.
		if s.buf != nil {
			s.buf.Warnf("account", "usuário da sessão não existe mais — limpando session.json")
		}
		s.clearSessionFile()
		return
	}
	priv, err := readPrivateKey()
	if err != nil {
		if s.buf != nil {
			s.buf.Warnf("account", "restore sessão: account.key indisponível: %v", err)
		}
		return
	}
	want := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	if doc.PublicKey != "" && doc.PublicKey != want {
		if s.buf != nil {
			s.buf.Warnf("account", "restore sessão: chave local não bate com a conta (use import do backup)")
		}
		return
	}
	if doc.PublicKey == "" {
		doc.PublicKey = want
	}
	s.igualaCopias(doc)
	user := publicFromDoc(doc)
	s.mu.Lock()
	s.sessionTok = sf.Token
	s.sessionUID = user.ID
	s.user = user
	s.privKey = priv
	s.pubKeyHex = user.PublicKey
	s.mu.Unlock()
	if s.buf != nil {
		s.buf.Infof("account", "sessão restaurada: %s", user.Username)
	}
}

// RestoreSessionRetry tenta restaurar a sessão com backoff (startup).
func (s *Service) RestoreSessionRetry(attempts int, delay time.Duration) {
	if attempts < 1 {
		attempts = 1
	}
	if delay <= 0 {
		delay = time.Second
	}
	for i := 0; i < attempts; i++ {
		s.RestoreSession()
		if s.Current() != nil {
			return
		}
		path, err := sessionPath()
		if err != nil {
			return
		}
		if _, err := os.Stat(path); err != nil {
			return // sem arquivo — nada a restaurar
		}
		time.Sleep(delay)
	}
}

// ValidateSession valida o token e devolve o usuário ativo.
func (s *Service) ValidateSession(token string) *PublicUser {
	s.RestoreSession()
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == "" || token != s.sessionTok || s.user == nil {
		return nil
	}
	u := *s.user
	return &u
}

// Current retorna o usuário da sessão ativa (sem validar cookie — uso interno).
func (s *Service) Current() *PublicUser {
	s.RestoreSession()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.user == nil {
		return nil
	}
	u := *s.user
	return &u
}

// SignScrape assina um scrape se houver sessão com chave privada.
func (s *Service) SignScrape(docID, rawURL, updatedAt string) (createdBy any, signature, signedAt string, ok bool) {
	serverID, _ := s.EnsureServerID()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.user == nil || len(s.privKey) != ed25519.PrivateKeySize {
		return nil, "", "", false
	}
	if serverID == "" {
		serverID = s.serverID
	}
	payload := rawURL + "\n" + docID + "\n" + updatedAt
	sig := ed25519.Sign(s.privKey, []byte(payload))
	cb := &CreatedBy{
		ServerID:    serverID,
		UserID:      s.user.ID,
		DisplayName: s.user.DisplayName,
		PublicKey:   s.user.PublicKey,
	}
	return cb, hex.EncodeToString(sig), updatedAt, true
}

// Register cria conta, gera keypair e inicia sessão. Se já houver uma conta neste computador,
// recusa com ErrContaExiste, a menos que substituir venha marcado: aí a chave anterior fica
// guardada com a data no nome.
func (s *Service) Register(username, password string, substituir bool) (*PublicUser, string, error) {
	return s.registra(username, password, substituir, false)
}

// RegisterSemChave cria outra conta para quem perdeu a chave da que está aqui. Se a chave ainda
// serve, recusa: trocar uma conta que funciona é com Register, depois do aviso certo.
func (s *Service) RegisterSemChave(username, password string) (*PublicUser, string, error) {
	return s.registra(username, password, true, true)
}

func (s *Service) registra(username, password string, substituir, semChave bool) (*PublicUser, string, error) {
	if err := s.available(); err != nil {
		return nil, "", err
	}
	username = strings.ToLower(strings.TrimSpace(username))
	if len(username) < 2 {
		return nil, "", fmt.Errorf("username deve ter pelo menos 2 caracteres")
	}
	if err := validaSenha(password); err != nil {
		return nil, "", err
	}
	s.trocaMu.Lock()
	defer s.trocaMu.Unlock()
	if semChave && s.situacaoDaChave() == "ok" {
		return nil, "", ErrChaveServe
	}
	if !substituir {
		if tem, err := s.temConta(); err != nil {
			return nil, "", err
		} else if tem {
			return nil, "", ErrContaExiste
		}
	}
	if _, err := s.EnsureServerID(); err != nil {
		return nil, "", err
	}

	// Ao substituir, o nome da conta anterior pode ser reaproveitado: entrar confere a chave.
	if existing, err := s.findByUsername(username); err != nil {
		return nil, "", err
	} else if len(existing) > 0 && !substituir {
		return nil, "", fmt.Errorf("username já está em uso")
	}

	pub, priv, err := generateKeyPair()
	if err != nil {
		return nil, "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return nil, "", err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	id := newUUID()
	doc := userDoc{
		ID:           "user_" + id,
		DocType:      "user",
		UserID:       id,
		Username:     username,
		DisplayName:  username,
		PasswordHash: string(hash),
		PublicKey:    hex.EncodeToString(pub),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.trocaConta(&doc, priv); err != nil {
		return nil, "", err
	}
	user := publicFromDoc(&doc)
	token, err := s.setSession(user, priv)
	if err != nil {
		return nil, "", err
	}
	if s.buf != nil {
		s.buf.Infof("account", "conta criada (%s): %s", s.StorageBackend(), username)
	}
	return user, token, nil
}

// Login autentica e carrega a chave privada local. Nunca cria uma chave: sem ela, devolve ErrSemChave.
func (s *Service) Login(username, password string) (*PublicUser, string, error) {
	if err := s.available(); err != nil {
		return nil, "", err
	}
	username = strings.ToLower(strings.TrimSpace(username))
	docs, err := s.findByUsername(username)
	if err != nil {
		return nil, "", err
	}
	docs = slices.DeleteFunc(docs, func(d *userDoc) bool {
		return bcrypt.CompareHashAndPassword([]byte(d.PasswordHash), []byte(password)) != nil
	})
	if len(docs) == 0 {
		return nil, "", fmt.Errorf("usuário ou senha inválidos")
	}
	if _, err := s.EnsureServerID(); err != nil {
		return nil, "", err
	}

	priv, err := readPrivateKey()
	if err != nil {
		// Entrar nunca cria chave: outra chave não abre os domínios que a pessoa já tem.
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", ErrSemChave
		}
		return nil, "", ErrChaveDanificada
	}
	// Entre cadastros com o mesmo nome e a mesma senha, vale o que é da chave deste computador.
	want := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	i := slices.IndexFunc(docs, func(d *userDoc) bool { return d.PublicKey == want })
	if i < 0 {
		// Cadastro muito antigo, sem a chave pública: só assume a chave se ela não for de outro.
		todos, err := s.cadastros()
		if err != nil {
			return nil, "", err
		}
		if !slices.ContainsFunc(todos, func(d *userDoc) bool { return d.PublicKey == want }) {
			i = slices.IndexFunc(docs, func(d *userDoc) bool { return d.PublicKey == "" })
		}
	}
	if i < 0 {
		return nil, "", fmt.Errorf("a chave guardada neste computador é de outra conta; para entrar com esta, restaure o backup dela")
	}
	doc := docs[i]
	if doc.PublicKey == "" {
		doc.PublicKey = want
		doc.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		_ = s.putUser(doc)
	}
	s.igualaCopias(doc)

	user := publicFromDoc(doc)
	token, err := s.setSession(user, priv)
	if err != nil {
		return nil, "", err
	}
	return user, token, nil
}

// Logout encerra a sessão (mantém chave no disco).
func (s *Service) Logout() {
	s.clearSession()
}

// ErrContaIndisponivel: o banco de dados não respondeu, e por isso não se sabe se há uma conta.
var ErrContaIndisponivel = errors.New("o banco de dados da conta ainda não respondeu")

// TemCadastro diz se já existe pelo menos um usuário cadastrado. O erro quer dizer "não se sabe":
// na partida o CouchDB demora a responder, e isso não é falta de conta.
func (s *Service) TemCadastro() (bool, error) {
	if s == nil {
		return false, ErrContaIndisponivel
	}
	if hasUserFile() {
		return true, nil
	}
	if s.useCouch() {
		_ = s.cdb.EnsureDB(usersDB)
	}
	docs, err := s.cadastros()
	if err != nil {
		return false, ErrContaIndisponivel
	}
	return len(docs) > 0, nil
}

// Situacao devolve o que se pode dizer da conta deste computador a quem ainda não entrou.
// setup_required só vem verdadeiro quando é certo que não há conta nem chave. Sem o banco de dados,
// has_account não vem, e conta_indisponivel diz que é preciso perguntar de novo.
func (s *Service) Situacao() map[string]any {
	out := map[string]any{"logged_in": false, "setup_required": false, "login_required": false, "locked": true}
	tem, err := s.TemCadastro()
	if err != nil {
		out["conta_indisponivel"] = true
		out["error"] = ErrContaIndisponivel.Error()
		return out
	}
	out["has_account"] = tem
	out["login_required"] = tem
	out["setup_required"] = !tem && !temArquivoDeChave()
	return out
}

// Me devolve status da conta + serverId.
func (s *Service) Me() map[string]any {
	s.RestoreSession()
	serverID, _ := s.EnsureServerID()
	out := s.Situacao()
	out["server_id"] = serverID
	out["storage"] = s.StorageBackend()
	if u := s.Current(); u != nil {
		// Quem está dentro tem conta, mesmo que o banco tenha parado depois.
		delete(out, "conta_indisponivel")
		delete(out, "error")
		out["has_account"], out["logged_in"] = true, true
		out["setup_required"], out["login_required"], out["locked"] = false, false, false
		out["chave"] = "ok"
		out["user"] = u
		out["signing"] = true
		return out
	}
	if tem, sabe := out["has_account"].(bool); tem {
		out["chave"] = s.situacaoDaChave()
	} else if sabe && out["setup_required"] == false {
		out["chave"] = "sem_cadastro" // há um arquivo de chave e nenhum cadastro
	}
	return out
}

// SigningKey devolve a chave privada Ed25519 da sessão (account.key).
func (s *Service) SigningKey() (ed25519.PrivateKey, error) {
	s.RestoreSession()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.user == nil || len(s.privKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("faça login para assinar domínios")
	}
	out := make(ed25519.PrivateKey, len(s.privKey))
	copy(out, s.privKey)
	return out, nil
}

// ExportBackup gera JSON com chave privada (requer sessão).
func (s *Service) ExportBackup() (*Backup, error) {
	u := s.Current()
	if u == nil {
		return nil, fmt.Errorf("faça login para exportar")
	}
	s.mu.Lock()
	priv := s.privKey
	serverID := s.serverID
	s.mu.Unlock()
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("chave privada indisponível")
	}
	if serverID == "" {
		var err error
		serverID, err = s.EnsureServerID()
		if err != nil {
			return nil, err
		}
	}
	b := &Backup{
		ExportVersion: exportVer,
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		Source:        "buscalogo-agent",
		ServerID:      serverID,
		PrivateKey:    hex.EncodeToString(priv),
	}
	b.User.ID = u.ID
	b.User.Username = u.Username
	b.User.DisplayName = u.DisplayName
	b.User.PublicKey = u.PublicKey
	b.User.CreatedAt = u.CreatedAt
	return b, nil
}

// validaSenha confere a senha de uma conta nova ou restaurada. O bcrypt só aceita 72 bytes.
func validaSenha(senha string) error {
	if len(senha) < 6 {
		return errors.New("senha deve ter pelo menos 6 caracteres")
	}
	if len(senha) > 72 {
		return errors.New("a senha é longa demais: use até 72 caracteres (letras com acento contam como dois)")
	}
	return nil
}

// chaveDoBackup confere a chave do backup. Devolve nil quando o backup não traz chave.
func chaveDoBackup(b *Backup) (ed25519.PrivateKey, error) {
	texto := strings.TrimSpace(b.PrivateKey)
	if texto == "" {
		return nil, nil
	}
	priv, err := chaveDoTexto(texto)
	if err != nil {
		return nil, errors.New("a chave dentro deste backup está danificada; use outra cópia do backup")
	}
	if pub := strings.TrimSpace(b.User.PublicKey); pub != "" && !strings.EqualFold(pub, hex.EncodeToString(priv.Public().(ed25519.PublicKey))) {
		return nil, errors.New("a chave dentro deste backup não é a da conta indicada nele; use outra cópia do backup")
	}
	return priv, nil
}

// ImportBackup recupera conta (v1 ou v2) e define nova senha. Tudo é conferido antes da primeira
// gravação; a chave que estava no computador, se for outra, fica guardada com a data no nome.
func (s *Service) ImportBackup(raw json.RawMessage, newPassword string) (*PublicUser, string, error) {
	if err := s.available(); err != nil {
		return nil, "", err
	}
	if err := validaSenha(newPassword); err != nil {
		return nil, "", err
	}
	var backup Backup
	if err := json.Unmarshal(raw, &backup); err != nil {
		return nil, "", fmt.Errorf("arquivo de backup inválido")
	}
	username := strings.ToLower(strings.TrimSpace(backup.User.Username))
	if backup.User.ID == "" || username == "" {
		return nil, "", fmt.Errorf("formato de backup inválido: faltam dados do usuário")
	}
	// O identificador vira nome de arquivo e endereço no CouchDB.
	if strings.ContainsAny(backup.User.ID, "/\\?#%:\x00") {
		return nil, "", fmt.Errorf("formato de backup inválido: identificador do usuário")
	}
	priv, err := chaveDoBackup(&backup)
	if err != nil {
		return nil, "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcryptCost)
	if err != nil {
		return nil, "", err
	}

	s.trocaMu.Lock()
	defer s.trocaMu.Unlock()
	if priv == nil {
		// Só o formato 1.0, do scraper-server, nunca teve chave. Se o backup diz qual era a chave,
		// ou se já há uma aqui, criar outra faria a pessoa perder os domínios.
		tem, err := s.temConta()
		if err != nil {
			return nil, "", err
		}
		if tem || backup.User.PublicKey != "" {
			return nil, "", fmt.Errorf("este backup não tem a chave da conta, então não serve para recuperá-la; nada foi mudado. Procure o arquivo salvo com “Baixar backup + chave”")
		}
		if _, priv, err = generateKeyPair(); err != nil {
			return nil, "", err
		}
	}
	if _, err := s.EnsureServerID(); err != nil {
		return nil, "", err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	created := backup.User.CreatedAt
	if created == "" {
		created = now
	}
	display := backup.User.DisplayName
	if display == "" {
		display = username
	}
	doc := userDoc{
		ID:           "user_" + backup.User.ID,
		DocType:      "user",
		UserID:       backup.User.ID,
		Username:     username,
		DisplayName:  display,
		PasswordHash: string(hash),
		PublicKey:    hex.EncodeToString(priv.Public().(ed25519.PublicKey)),
		CreatedAt:    created,
		UpdatedAt:    now,
	}
	if err := s.trocaConta(&doc, priv); err != nil {
		return nil, "", err
	}
	user := publicFromDoc(&doc)
	token, err := s.setSession(user, priv)
	if err != nil {
		return nil, "", err
	}
	if s.buf != nil {
		s.buf.Infof("account", "conta recuperada do backup: %s", username)
	}
	return user, token, nil
}
