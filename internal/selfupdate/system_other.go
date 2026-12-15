//go:build !linux && !windows

package selfupdate

import "errors"

const (
	packageName = "pacote"
	helperName  = "atualizador"
)

var errUnsupported = errors.New("atualização automática indisponível neste sistema")

type noSystem struct{}

func installedNormally() bool         { return false }
func cleanupLeftovers(string)         {}
func launchHelper(Job) error          { return errUnsupported }
func newSystem() system               { return noSystem{} }
func (noSystem) backup(string) error  { return errUnsupported }
func (noSystem) install(string) error { return errUnsupported }
func (noSystem) restore(string) error { return errUnsupported }
