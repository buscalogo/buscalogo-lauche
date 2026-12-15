//go:build windows && dnslite

package assets

import "embed"

//go:embed icons/logo.png
var logoBytes []byte

// Cliente leve (buscalogo-dns): nada embutido. O yggdrasil.exe e o wintun.dll são
// instalados ao lado do executável e o DNS roda dentro do próprio processo.
var platformFS embed.FS
