package ca

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

// TrustedRoots devolve as raízes em que se pode confiar e que se pode instalar, uma por item: só
// as embutidas. As de fora (cache ou registry) valem apenas num programa que não embuta nenhuma;
// senão, qualquer nó que se anunciasse como emissor poria a raiz dele nos navegadores.
func TrustedRoots(fora ...[]byte) [][]byte {
	return trustedRoots(EmbeddedRootsPEM(), fora...)
}

func trustedRoots(base [][]byte, fora ...[]byte) [][]byte {
	if roots := splitRoots(base...); len(roots) > 0 {
		return roots
	}
	return splitRoots(fora...)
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

// onlyRoots informa se data tem todas as raízes de want e nenhuma outra. Sem want, vale o
// que houver.
func onlyRoots(data []byte, want [][]byte) bool {
	return containsRoots(data, want) && (len(want) == 0 || containsRoots(bundlePEM(want), [][]byte{data}))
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
