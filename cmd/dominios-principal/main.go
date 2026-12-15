// dominios-principal usa a chave principal dos domínios. Rode só no computador que a guarda,
// nunca no emissor.
//
//	dominios-principal chave    -key ARQUIVO
//	dominios-principal lista    -registro PASTA
//	dominios-principal politica -key ARQUIVO -seq N -emissor CHAVE -url URL[,URL] -registro PASTA [-emitidos eventos.jsonl] -out politica.json
//
// -registro é uma CÓPIA da pasta data/registry de um nó parado (ou do instantâneo dele).
// A política troca o emissor e lista todos os domínios já aceitos. Confira a saída de "lista"
// antes: quem estiver nela passa a ser o dono definitivo.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"buscalogo-agent/internal/ledger"
	"buscalogo-agent/internal/store"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("use: dominios-principal chave | lista | politica")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	key := fs.String("key", "", "arquivo da chave principal")
	reg := fs.String("registro", "", "cópia da pasta data/registry")
	issued := fs.String("emitidos", "", "eventos.jsonl do emissor atual")
	seq := fs.Uint64("seq", 0, "número da política (maior que o da anterior)")
	iss := fs.String("emissor", "", "chave pública do emissor")
	urls := fs.String("url", "", "endereços do emissor")
	out := fs.String("out", "politica.json", "arquivo de saída")
	_ = fs.Parse(args[1:])
	switch args[0] {
	case "chave":
		return newKey(*key)
	case "lista":
		_, err := collect(*reg, *issued, true)
		return err
	case "politica":
		return policy(*key, *reg, *issued, *iss, *urls, *seq, *out)
	}
	return fmt.Errorf("comando desconhecido: %s", args[0])
}

func newKey(path string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		f.Close()
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return f.Close()
}

// collect junta os registros vigentes e devolve domínio → identificação do pedido.
func collect(reg, issued string, print bool) (map[string][]byte, error) {
	accepted := map[string][]byte{}
	if reg != "" {
		if _, err := os.Stat(reg); err != nil {
			return nil, err
		}
		st, err := store.Open("badger", reg)
		if err != nil {
			return nil, err
		}
		defer st.Close()
		raws, err := st.ListAllEvents()
		if err != nil {
			return nil, err
		}
		dns, err := st.ListDNS()
		if err != nil {
			return nil, err
		}
		sort.Slice(dns, func(i, j int) bool { return dns[i].Domain < dns[j].Domain })
		regs := map[string]*ledger.DomainEvent{}
		for _, raw := range raws {
			ev, err := ledger.UnmarshalEvent(raw)
			if err == nil && ev.Type == ledger.TypeRegister && ledger.ValidateHistorical(ev) == nil {
				regs[ev.Domain] = ev
			}
		}
		for _, d := range dns {
			ev := regs[d.Domain]
			s, err := st.GetState(d.Domain)
			if err != nil {
				return nil, err
			}
			if ev == nil || s == nil || !bytes.Equal(s.RegisterHash, ev.RequestHash()) {
				return nil, fmt.Errorf("%s: o registro guardado não confere com o dono atual; use a cópia de outro nó", d.Domain)
			}
			accepted[d.Domain] = ev.RequestHash()
			if print {
				note := ""
				if !bytes.Equal(d.Owner, ev.OwnerPubkey) {
					note = "  (transferido)"
				}
				fmt.Printf("%-28s dono %x…  registrado %s  %s%s\n", d.Domain, d.Owner[:6],
					time.UnixMilli(ev.Timestamp).Format("2006-01-02 15:04"), strings.Join(d.AAAA, " "), note)
			}
		}
	}
	if issued != "" {
		b, err := os.ReadFile(issued)
		if err != nil {
			return nil, err
		}
		for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
			if len(line) == 0 {
				continue
			}
			ev, err := ledger.UnmarshalEvent(line)
			if err != nil || ledger.ValidateHistorical(ev) != nil {
				return nil, errors.New("eventos.jsonl tem linha inválida")
			}
			if _, ok := accepted[ev.Domain]; !ok {
				accepted[ev.Domain] = ev.RequestHash()
			}
		}
	}
	if len(accepted) == 0 {
		return nil, errors.New("nenhum domínio encontrado; informe -registro")
	}
	fmt.Printf("%d domínios\n", len(accepted))
	return accepted, nil
}

func policy(key, reg, issued, iss, urls string, seq uint64, out string) error {
	b, err := os.ReadFile(key)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("arquivo de chave inválido")
	}
	issuer, err := base64.StdEncoding.DecodeString(strings.TrimSpace(iss))
	if err != nil || len(issuer) != ed25519.PublicKeySize {
		return errors.New("chave pública do emissor inválida")
	}
	accepted, err := collect(reg, issued, false)
	if err != nil {
		return err
	}
	var list []string
	for _, u := range strings.Split(urls, ",") {
		if u = strings.TrimSpace(u); u != "" {
			list = append(list, u)
		}
	}
	raw, err := ledger.SignPolicy(ledger.Policy{Seq: seq, Date: time.Now().UTC().Format(time.RFC3339),
		Issuer: issuer, IssuerURLs: list, Accepted: accepted}, ed25519.NewKeyFromSeed(seed))
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, raw, 0o644); err != nil {
		return err
	}
	fmt.Println("política", seq, "assinada em", out)
	return nil
}
