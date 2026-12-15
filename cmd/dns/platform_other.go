//go:build !windows

package main

import (
	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/coredns"
	"buscalogo-agent/internal/logx"
)

type platformMode struct{}

func platformFlags() *platformMode { return &platformMode{} }

// run trata modos só deste sistema; false = seguir como cliente normal.
func (*platformMode) run(clientOptions) bool { return false }

func newResolver(cfg *config.Config, buf *logx.Buffer) *coredns.Service {
	return coredns.New(cfg, buf)
}

// No Linux quem cuida do serviço e das permissões é o pacote (.deb + systemd).
func platformBeforeSetup() error    { return nil }
func platformAfterSetup() error     { return nil }
func platformBeforeTeardown() error { return nil }
