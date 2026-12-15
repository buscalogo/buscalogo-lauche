// emissor autoriza o registro de domínios .bl e .lo (registro.bl).
//
//	emissor chave                       cria a chave deste emissor e mostra a parte pública
//	emissor servir -ouvir [::]:4410     atende os pedidos (precisa de politica.json em -dir)
//	emissor listar | pendentes          o que já foi emitido | pedidos de nomes reservados
//	emissor reservar NOME               só libera o nome com autorização
//	emissor liberar DOMINIO CHAVE       permite que esta chave registre um nome reservado
//	emissor limite CHAVE N              limite próprio para uma chave
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"buscalogo-agent/internal/emissor"
	"buscalogo-agent/internal/ledger"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("use: emissor chave | servir | listar | pendentes | reservar | liberar | limite")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	dir := fs.String("dir", "dados", "pasta da chave, das regras e dos domínios emitidos")
	listen := fs.String("ouvir", "[::]:4410", "endereço do serviço")
	nodes := fs.String("nos", "http://127.0.0.1:9970", "nós BuscaLogo que recebem cada emissão (separados por vírgula)")
	closed := fs.Bool("fechado", false, "só consulta: ainda não registra")
	proxy := fs.String("proxy", "", "IP do computador que repassa registro.bl")
	_ = fs.Parse(args[1:])
	arg := fs.Args()

	switch args[0] {
	case "chave":
		return newKey(*dir)
	case "servir":
		return serve(*dir, *listen, strings.Split(*nodes, ","), *closed, *proxy)
	case "listar":
		return show(filepath.Join(*dir, "eventos.jsonl"), func(line []byte) {
			if ev, err := ledger.UnmarshalEvent(line); err == nil && ev.Grant != nil {
				fmt.Printf("%s  %-30s %x\n", time.UnixMilli(ev.Grant.IssuedAt).Format("2006-01-02 15:04"), ev.Domain, ev.OwnerPubkey)
			}
		})
	case "pendentes":
		return show(filepath.Join(*dir, "pendentes.txt"), func(line []byte) { fmt.Println(string(line)) })
	}

	rules, err := emissor.LoadRules(*dir)
	if err != nil {
		return err
	}
	switch {
	case args[0] == "reservar" && len(arg) == 1:
		rules.Reserved = append(rules.Reserved, strings.ToLower(arg[0]))
	case args[0] == "liberar" && len(arg) == 2:
		d := ledger.NormalizeDomain(arg[0])
		if !ledger.ValidDomain(d) {
			return fmt.Errorf("domínio inválido: %s", arg[0])
		}
		if rules.Released[d], err = ownerKey(arg[1]); err != nil {
			return err
		}
	case args[0] == "limite" && len(arg) == 2:
		k, err := ownerKey(arg[0])
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(arg[1])
		if err != nil || n < 0 {
			return errors.New("limite inválido")
		}
		rules.Limits[k] = n
	default:
		return fmt.Errorf("comando ou argumentos inválidos: %s", strings.Join(args, " "))
	}
	if err := rules.Save(*dir); err != nil {
		return err
	}
	fmt.Println("pronto; já está valendo")
	return nil
}

func ownerKey(s string) (string, error) {
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return "", errors.New("chave do dono inválida (são 64 letras e números)")
	}
	return hex.EncodeToString(b), nil
}

func show(path string, fn func([]byte)) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, line := range bytes.Split(b, []byte("\n")) {
		if len(line) > 0 {
			fn(line)
		}
	}
	return err
}

func keyFile(dir string) string { return filepath.Join(dir, "emissor.key") }

func newKey(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(keyFile(dir), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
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

func serve(dir, listen string, nodes []string, closed bool, proxy string) error {
	b, err := os.ReadFile(keyFile(dir))
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("emissor.key inválido")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "politica.json"))
	if err != nil {
		return err
	}
	policy, err := ledger.OpenPolicy(raw)
	if err != nil {
		return err
	}
	srv, err := emissor.Open(dir, ed25519.NewKeyFromSeed(seed), policy)
	if err != nil {
		return err
	}
	defer srv.Close()
	srv.Closed = closed
	if proxy != "" {
		if srv.Proxy = net.ParseIP(proxy); srv.Proxy == nil {
			return fmt.Errorf("-proxy inválido: %s", proxy)
		}
	}

	client := &http.Client{Timeout: 15 * time.Second}
	deliver := func(ev []byte) {
		for _, n := range nodes {
			if n = strings.TrimRight(strings.TrimSpace(n), "/"); n == "" {
				continue
			}
			resp, err := client.Post(n+"/api/registry/event", "application/json", bytes.NewReader(ev))
			if err != nil {
				log.Printf("entregar a %s: %v", n, err)
				continue
			}
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				log.Printf("entregar a %s: %s %s", n, resp.Status, bytes.TrimSpace(msg))
			}
		}
	}
	srv.OnIssue = deliver

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Reentrega tudo de tempos em tempos: cobre um nó que estava fora do ar. Repetir não tem efeito.
	go func() {
		for {
			for _, ev := range srv.Events(0) {
				deliver(ev)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Hour):
			}
		}
	}()

	h := &http.Server{Addr: listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = h.Shutdown(c)
	}()
	log.Printf("emissor atendendo em %s (política %d, %d domínios anteriores, %d emitidos)", listen, policy.Seq, len(policy.Accepted), len(srv.Events(0)))
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
