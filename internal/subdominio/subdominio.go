// Package subdominio guarda os nomes abaixo de um domínio (www.padaria.bl) no campo TXT do
// registro, que o dono já assina. Versões antigas aceitam o registro e ignoram estas linhas.
package subdominio

import (
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
)

const (
	prefix = "bl1 "
	// Max é quantos subdomínios cada domínio pode ter.
	Max = 50

	TypeAddress = "AAAA"
	TypeAlias   = "ALIAS"
)

// Record é um subdomínio: um endereço da malha ou um apelido para outro nome.
type Record struct {
	Name  string `json:"nome"`
	Type  string `json:"tipo"`
	Value string `json:"valor"`
}

var (
	nameRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.){0,2}[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.){1,4}(bl|lo)$`)
	mesh   = &net.IPNet{IP: net.ParseIP("200::"), Mask: net.CIDRMask(7, 128)}
)

// ValidName aceita "www" ou "api.loja", sem o domínio.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// ValidHost aceita um nome completo da rede.
func ValidHost(host string) bool { return hostRe.MatchString(host) }

// MeshIP normaliza um endereço da malha, ou devolve "".
func MeshIP(s string) string {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil || ip.To4() != nil || !mesh.Contains(ip) {
		return ""
	}
	return ip.String()
}

// Apex devolve o domínio registrado de um nome completo.
func Apex(host string) string {
	p := strings.Split(host, ".")
	if len(p) < 2 {
		return host
	}
	return strings.Join(p[len(p)-2:], ".")
}

func (r Record) check() (Record, error) {
	r.Name = strings.ToLower(strings.TrimSpace(r.Name))
	if !ValidName(r.Name) {
		return r, fmt.Errorf("%q não é um nome válido: use letras sem acento, números e hífen", r.Name)
	}
	switch r.Type {
	case TypeAddress:
		ip := MeshIP(r.Value)
		if ip == "" {
			return r, fmt.Errorf("%s: informe um endereço da rede BuscaLogo (como 200:…)", r.Name)
		}
		r.Value = ip
	case TypeAlias:
		r.Value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Value)), ".")
		if !ValidHost(r.Value) {
			return r, fmt.Errorf("%s: o apelido precisa apontar para um nome .bl ou .lo", r.Name)
		}
	default:
		return r, fmt.Errorf("%s: tipo desconhecido", r.Name)
	}
	return r, nil
}

// Parse lê os subdomínios e ignora o que não entende.
func Parse(txt []string) []Record {
	out := []Record{}
	for _, t := range txt {
		f := strings.Fields(strings.TrimPrefix(t, prefix))
		if !strings.HasPrefix(t, prefix) || len(f) != 3 || len(out) == Max {
			continue
		}
		if r, err := (Record{f[0], f[1], f[2]}).check(); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// Replace troca os subdomínios e conserva as outras linhas TXT.
func Replace(txt []string, recs []Record) ([]string, error) {
	if len(recs) > Max {
		return nil, fmt.Errorf("o limite é de %d subdomínios por domínio", Max)
	}
	var out []string
	for _, t := range txt {
		if !strings.HasPrefix(t, prefix) {
			out = append(out, t)
		}
	}
	kind := map[string]string{}
	seen := map[Record]bool{}
	var lines []string
	for _, r := range recs {
		r, err := r.check()
		if err != nil {
			return nil, err
		}
		if seen[r] {
			continue
		}
		if k := kind[r.Name]; k != "" && (k != r.Type || k == TypeAlias) {
			return nil, fmt.Errorf("%s: um apelido precisa ser o único registro com esse nome", r.Name)
		}
		seen[r], kind[r.Name] = true, r.Type
		lines = append(lines, prefix+r.Name+" "+r.Type+" "+r.Value)
	}
	sort.Strings(lines)
	return append(out, lines...), nil
}

// Zone é o que a rede sabe sobre um domínio.
type Zone struct {
	Domain string
	Addrs  []string
	TXT    []string
}

// HostsLines gera as linhas "endereço nome", com os apelidos já resolvidos.
func HostsLines(zones []Zone) []string {
	addrs, alias := map[string][]string{}, map[string]string{}
	var names []string
	for _, z := range zones {
		for _, a := range z.Addrs {
			// Um valor com espaço ou quebra de linha criaria outros nomes no arquivo.
			if ip := net.ParseIP(strings.TrimSpace(a)); ip != nil {
				addrs[z.Domain] = append(addrs[z.Domain], ip.String())
			}
		}
		names = append(names, z.Domain)
		for _, r := range Parse(z.TXT) {
			host := r.Name + "." + z.Domain
			if r.Type == TypeAlias {
				alias[host] = r.Value
			} else {
				addrs[host] = append(addrs[host], r.Value)
			}
			names = append(names, host)
		}
	}
	var out []string
	done := map[string]bool{}
	for _, n := range names {
		if done[n] {
			continue
		}
		done[n] = true
		target := n
		for i := 0; i < 5 && alias[target] != ""; i++ { // apelidos em círculo ficam sem endereço
			target = alias[target]
		}
		if alias[target] != "" {
			continue
		}
		for _, a := range addrs[target] {
			out = append(out, a+" "+n)
		}
	}
	return out
}
