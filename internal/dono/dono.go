// Package dono guarda a chave que prova quem é o dono dos domínios registrados neste computador.
package dono

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"buscalogo-agent/internal/guarda"
)

// Store lê e grava a chave em um arquivo que só o serviço acessa.
type Store struct {
	path string
	mu   sync.Mutex
}

func New(dataDir string) *Store {
	return &Store{path: filepath.Join(dataDir, "identity", "dominios.key")}
}

// Public devolve a chave pública, ou nil se ainda não há chave.
func (s *Store) Public() (ed25519.PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.read()
	if k == nil || err != nil {
		return nil, err
	}
	return k.Public().(ed25519.PublicKey), nil
}

// Key devolve a chave, criando na primeira vez.
func (s *Store) Key() (ed25519.PrivateKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.read()
	if k != nil || err != nil {
		return k, err
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	return s.write(seed)
}

// read: arquivo ausente é (nil, nil); arquivo danificado é erro, para nunca criar outra chave
// por cima e perder os domínios.
func (s *Store) read() (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("a chave dos domínios está danificada; recupere com o código de recuperação")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (s *Store) write(seed []byte) (ed25519.PrivateKey, error) {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return nil, err
	}
	if err := guarda.Grava(s.path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n")); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// O código de recuperação é a própria chave, com 3 bytes de conferência, em letras maiúsculas
// e números sem os que se confundem (0, 1, 8 e 9 não aparecem).
var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

func check(seed []byte) []byte {
	sum := sha256.Sum256(append([]byte("buscalogo codigo de recuperacao v1\n"), seed...))
	return sum[:3]
}

// RecoveryCode devolve o código em grupos de quatro.
func (s *Store) RecoveryCode() (string, error) {
	k, err := s.Key()
	if err != nil {
		return "", err
	}
	seed := k.Seed()
	raw := enc.EncodeToString(append(append([]byte{}, seed...), check(seed)...))
	var groups []string
	for ; len(raw) > 4; raw = raw[4:] {
		groups = append(groups, raw[:4])
	}
	return strings.Join(append(groups, raw), "-"), nil
}

func parseCode(code string) ([]byte, error) {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		if r >= 'A' && r <= 'Z' || r >= '2' && r <= '7' {
			return r
		}
		return -1
	}, code)
	b, err := enc.DecodeString(clean)
	if err != nil || len(b) != ed25519.SeedSize+3 || string(check(b[:ed25519.SeedSize])) != string(b[ed25519.SeedSize:]) {
		return nil, errors.New("código de recuperação incorreto; confira se copiou tudo")
	}
	return b[:ed25519.SeedSize], nil
}

// Recover troca a chave deste computador pela do código. inUse diz se a chave atual tem
// domínios: nesse caso a troca é recusada.
func (s *Store) Recover(code string, inUse func(ed25519.PublicKey) (bool, error)) (ed25519.PublicKey, error) {
	seed, err := parseCode(code)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	want := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	if cur, _ := s.read(); cur != nil {
		pub := cur.Public().(ed25519.PublicKey)
		if pub.Equal(want) {
			return want, nil
		}
		used, err := inUse(pub)
		if err != nil {
			return nil, err
		}
		if used {
			return nil, errors.New("este computador já tem domínios com outra chave; transfira esses domínios antes")
		}
	}
	// O registro local pode estar atrasado e não mostrar os domínios da chave atual, e uma chave
	// danificada pode ter conserto: a anterior nunca é apagada.
	if _, err := guarda.Separa(s.path); err != nil {
		return nil, err
	}
	if _, err := s.write(seed); err != nil {
		return nil, err
	}
	return want, nil
}
