package config

import (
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

// desmascara devolve o endereço guardado que corresponde ao que voltou mascarado.
func desmascara(u string, guardados []string) string {
	if slices.Contains(guardados, u) {
		return u
	}
	for _, g := range guardados {
		if g != MascaraURL(g) && MascaraURL(g) == u {
			return g
		}
	}
	return u
}

// mantemSegredos recoloca em novo os segredos que voltaram mascarados.
func mantemSegredos(novo *Data, atual Data) {
	if novo.API.Token == Mascara {
		novo.API.Token = atual.API.Token
	}
	if novo.CouchDB.AdminPassword == Mascara || novo.CouchDB.AdminPassword == "" {
		novo.CouchDB.AdminPassword = atual.CouchDB.AdminPassword
	}
	for i, u := range novo.Yggdrasil.Peers {
		novo.Yggdrasil.Peers[i] = desmascara(u, atual.Yggdrasil.Peers)
	}
	for i, u := range novo.P2P.SignalingURLs {
		novo.P2P.SignalingURLs[i] = desmascara(u, atual.P2P.SignalingURLs)
	}
	for i := range novo.Sites {
		for _, s := range atual.Sites {
			if s.Host == novo.Sites[i].Host {
				novo.Sites[i].Upstream = desmascara(novo.Sites[i].Upstream, []string{s.Upstream})
			}
		}
	}
}
