package ca

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

// MergeRoots junta às raízes embutidas as que vieram de fora (cache ou registry), sem repetir.
// Devolve um certificado por item; as embutidas vêm primeiro.
func MergeRoots(extra ...[]byte) [][]byte {
	return mergeRoots(EmbeddedRootsPEM(), extra...)
}

func mergeRoots(base [][]byte, extra ...[]byte) [][]byte {
	all := append(append([][]byte{}, base...), extra...)
	return splitRoots(all...)
}

// splitRoots separa os certificados de um ou mais PEMs e descarta repetidos (mesmo DER) e o
// que não for certificado.
func splitRoots(pems ...[]byte) [][]byte {
	var out [][]byte
	seen := map[string]bool{}
	for _, rest := range pems {
		for {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			if block.Type != "CERTIFICATE" || seen[string(block.Bytes)] {
				continue
			}
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				continue
			}
			seen[string(block.Bytes)] = true
			out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: block.Bytes}))
		}
	}
	return out
}

// bundlePEM concatena certificados já separados por splitRoots num único PEM.
func bundlePEM(roots [][]byte) []byte {
	return bytes.Join(roots, nil)
}

// containsRoots informa se todos os certificados de want estão em data.
func containsRoots(data []byte, want [][]byte) bool {
	have := map[string]bool{}
	for _, c := range splitRoots(data) {
		have[string(c)] = true
	}
	for _, w := range splitRoots(want...) {
		if !have[string(w)] {
			return false
		}
	}
	return true
}

// rootFingerprints devolve o SHA-256 (hex) do DER de cada raiz.
func rootFingerprints(rootPEM []byte) []string {
	var out []string
	for _, c := range splitRoots(rootPEM) {
		block, _ := pem.Decode(c)
		out = append(out, fmt.Sprintf("%x", sha256.Sum256(block.Bytes)))
	}
	return out
}
