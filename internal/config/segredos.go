package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Mascara fica no lugar de uma senha nas respostas da API. Quando ela volta numa gravação, quer
// dizer "não mudei": o valor guardado é mantido.
const Mascara = "***"

var (
	senhaNoEndereco = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*://[^/?#@:]*):[^/?#]*@`)
	senhaNaConsulta = regexp.MustCompile(`(?i)([?&][a-z_-]*(?:password|passwd|token|secret|senha|api_?key)=)[^&#]+`)
)

// MascaraURL esconde a senha de um endereço, como em wss://ana:senha@servidor ou ?password=senha.
// A chave pública de um peer (?key=) não é segredo e continua à vista.
func MascaraURL(u string) string {
	u = senhaNoEndereco.ReplaceAllString(u, "$1:"+Mascara+"@")
	return senhaNaConsulta.ReplaceAllString(u, "${1}"+Mascara)
}

// MascaraURLs devolve uma cópia da lista com as senhas escondidas.
func MascaraURLs(urls []string) []string {
	out := slices.Clone(urls)
	for i := range out {
		out[i] = MascaraURL(out[i])
	}
	return out
}

// ErrMascara recusa gravar a máscara no lugar de uma senha.
var ErrMascara = errors.New("o endereço mudou e a senha dele está escondida (***); escreva a senha de novo")

var mascaraNoEndereco = regexp.MustCompile(`^[^/?#]*://[^/?#]*:\*\*\*@|[?&][^=&#]*=\*\*\*(?:[&#]|$)`)

// Desmascara devolve o endereço guardado que corresponde ao que voltou mascarado. Se nenhum
// corresponder, o endereço mudou e a senha se perderia: devolve ErrMascara.
func Desmascara(u string, guardados ...string) (string, error) {
	if slices.Contains(guardados, u) {
		return u, nil
	}
	for _, g := range guardados {
		if MascaraURL(g) == u {
			return g, nil
		}
	}
	if mascaraNoEndereco.MatchString(u) {
		return "", ErrMascara
	}
	return u, nil
}

func desmascaraLista(urls, guardados []string) ([]string, error) {
	out := slices.Clone(urls)
	for i, u := range out {
		var err error
		if out[i], err = Desmascara(u, guardados...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// mantemSegredos recoloca em novo os segredos que voltaram mascarados.
func mantemSegredos(novo *Data, atual Data) (err error) {
	if novo.API.Token == Mascara {
		novo.API.Token = atual.API.Token
	}
	if novo.CouchDB.AdminPassword == Mascara || novo.CouchDB.AdminPassword == "" {
		novo.CouchDB.AdminPassword = atual.CouchDB.AdminPassword
	}
	if novo.Yggdrasil.Peers, err = desmascaraLista(novo.Yggdrasil.Peers, atual.Yggdrasil.Peers); err != nil {
		return fmt.Errorf("peers da rede: %w", err)
	}
	if novo.P2P.SignalingURLs, err = desmascaraLista(novo.P2P.SignalingURLs, atual.P2P.SignalingURLs); err != nil {
		return fmt.Errorf("servidores de busca: %w", err)
	}
	for i, n := range novo.Sites {
		if novo.Sites[i].Upstream, err = Desmascara(n.Upstream, UpstreamDe(atual.Sites, n.Host)); err != nil {
			return fmt.Errorf("site %s: %w", n.Host, err)
		}
	}
	return nil
}

// UpstreamDe devolve o destino guardado para um site ("" = não há).
func UpstreamDe(sites []Site, host string) string {
	for _, s := range sites {
		if s.Host == host {
			return s.Upstream
		}
	}
	return ""
}
