package coredns

import (
	"strings"
	"testing"
)

// O "lameduck" segurava toda parada do CoreDNS por alguns segundos sem servir a ninguém aqui.
func TestCorefileNaoAtrasaAParada(t *testing.T) {
	for _, extListen := range []bool{false, true} {
		c := renderCorefile("127.0.0.1:53", "/tmp/cache", []string{"1.1.1.1"}, []string{"200::1"}, true, []string{"bl", "lo"}, "/tmp/hosts", extListen)
		if !strings.Contains(c, "bl") || !strings.Contains(c, "health") {
			t.Fatalf("Corefile incompleto:\n%s", c)
		}
		if strings.Contains(c, "lameduck") {
			t.Errorf("a parada volta a esperar:\n%s", c)
		}
	}
}
