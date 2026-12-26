// Package guarda grava arquivos que não podem se perder, como as chaves: o conteúdo novo fica
// pronto em um arquivo temporário e só então toma o lugar do anterior, de uma vez.
package guarda

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Novo é um conteúdo já gravado em disco, à espera de tomar o lugar do arquivo.
type Novo struct{ tmp, path string }

// Prepara grava data em um temporário ao lado de path, sem mexer em path.
func Prepara(path string, data []byte) (*Novo, error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*") // já nasce com 0600
	if err != nil {
		return nil, err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return nil, err
	}
	return &Novo{tmp: f.Name(), path: path}, nil
}

// Troca põe o conteúdo novo no lugar do arquivo. Se falhar, o arquivo continua como estava.
func (n *Novo) Troca() error {
	mantemDono(n.path, n.tmp)
	if err := os.Rename(n.tmp, n.path); err != nil {
		return err
	}
	syncDir(filepath.Dir(n.path))
	return nil
}

// Descarta apaga o temporário; depois da Troca não faz nada.
func (n *Novo) Descarta() { _ = os.Remove(n.tmp) }

// Grava troca o conteúdo de path de uma vez.
func Grava(path string, data []byte) error {
	n, err := Prepara(path, data)
	if err != nil {
		return err
	}
	defer n.Descarta()
	return n.Troca()
}

// Separa copia o arquivo, como está, para outro com a data no nome, na mesma pasta: account.key
// vira account-2026-12-25-180501.key. Nunca escreve por cima de uma cópia que já existe. Sem o
// arquivo, devolve "".
func Separa(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext) + "-" + time.Now().Format("2006-01-02-150405")
	for i := 1; i <= 100; i++ {
		copia := base + ext
		if i > 1 {
			copia = fmt.Sprintf("%s-%d%s", base, i, ext)
		}
		f, err := os.OpenFile(copia, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(copia)
			return "", err
		}
		syncDir(filepath.Dir(copia))
		return copia, nil
	}
	return "", errors.New("cópias demais da chave anterior nesta pasta")
}

// syncDir faz a troca sobreviver a uma queda de energia onde o sistema permite.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
