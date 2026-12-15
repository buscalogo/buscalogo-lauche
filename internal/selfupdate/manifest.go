// Package selfupdate mantém o BuscaLogo DNS atualizado sem depender do usuário.
//
// O serviço procura um manifesto assinado, baixa o pacote e entrega a instalação a um
// ajudante em outro processo (o serviço é parado durante a troca). O ajudante confere se a
// versão nova funciona e, se não funcionar, devolve a anterior.
package selfupdate

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const product = "buscalogo-dns"

// signContext impede que uma assinatura feita para outra finalidade valha aqui.
const signContext = "buscalogo-dns atualizacao v1\n"

// Asset é o pacote de um sistema. Tamanho e SHA-256 fazem parte do que é assinado.
type Asset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest descreve a versão publicada. Assets usa "windows_amd64" e "linux_amd64".
type Manifest struct {
	Product   string           `json:"product"`
	Version   string           `json:"version"`
	Published string           `json:"published"`
	Assets    map[string]Asset `json:"assets"`
}

// envelope guarda os bytes exatos que foram assinados.
type envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

func signedBytes(payload []byte) []byte { return append([]byte(signContext), payload...) }

// Sign devolve o arquivo de manifesto pronto para publicar.
func Sign(m Manifest, key ed25519.PrivateKey) ([]byte, error) {
	m.Product = product
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{Payload: payload, Signature: ed25519.Sign(key, signedBytes(payload))})
}

// ParseKeys lê chaves públicas em base64 separadas por vírgula (mais de uma permite trocar de chave).
func ParseKeys(s string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(part)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("chave pública de atualização inválida")
		}
		keys = append(keys, raw)
	}
	if len(keys) == 0 {
		return nil, errors.New("nenhuma chave pública de atualização")
	}
	return keys, nil
}

// Open só devolve o manifesto se a assinatura for de uma das chaves.
func Open(file []byte, keys []ed25519.PublicKey) (*Manifest, error) {
	var env envelope
	if err := json.Unmarshal(file, &env); err != nil {
		return nil, fmt.Errorf("manifesto ilegível: %w", err)
	}
	ok := false
	for _, k := range keys {
		ok = ok || ed25519.Verify(k, signedBytes(env.Payload), env.Signature)
	}
	if !ok {
		return nil, errors.New("assinatura do manifesto não confere")
	}
	var m Manifest
	if err := json.Unmarshal(env.Payload, &m); err != nil {
		return nil, fmt.Errorf("manifesto ilegível: %w", err)
	}
	if m.Product != product || m.Version == "" {
		return nil, errors.New("manifesto de outro produto ou sem versão")
	}
	return &m, nil
}
