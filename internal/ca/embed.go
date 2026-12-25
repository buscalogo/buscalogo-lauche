package ca

import (
	"embed"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
)

//go:embed all:certs
var embeddedCerts embed.FS

// nomeDeRaiz aceita só rootCA.pem e rootCA-<número>.pem (nunca, por exemplo, rootCA-key.pem).
var nomeDeRaiz = regexp.MustCompile(`^rootCA(?:-([0-9]+))?\.pem$`)

// EmbeddedRootsPEM devolve todas as raízes embutidas no binário: rootCA.pem primeiro, depois
// rootCA-2.pem, rootCA-3.pem… A última é a preferida.
func EmbeddedRootsPEM() [][]byte {
	return rootsFrom(embeddedCerts)
}

// EmbeddedRootPEM devolve a primeira raiz embutida, se houver.
func EmbeddedRootPEM() ([]byte, bool) {
	roots := EmbeddedRootsPEM()
	if len(roots) == 0 {
		return nil, false
	}
	return roots[0], true
}

// rootsFrom lê as raízes de certs/ em fsys, na ordem do número no nome do arquivo.
func rootsFrom(fsys fs.FS) [][]byte {
	entries, err := fs.ReadDir(fsys, "certs")
	if err != nil {
		return nil
	}
	type raiz struct {
		numero int
		pem    []byte
	}
	var found []raiz
	for _, e := range entries {
		m := nomeDeRaiz.FindStringSubmatch(e.Name())
		if m == nil || e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(fsys, "certs/"+e.Name())
		if err != nil || len(splitRoots(b)) == 0 {
			continue
		}
		n, _ := strconv.Atoi(m[1]) // sem número = 0, a original
		found = append(found, raiz{n, b})
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].numero < found[j].numero })
	var out [][]byte
	for _, r := range found {
		out = append(out, r.pem)
	}
	return out
}
