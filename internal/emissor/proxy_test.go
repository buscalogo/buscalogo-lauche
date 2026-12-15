package emissor

import (
	"net"
	"net/http/httptest"
	"testing"
)

func TestLimitePorVisitanteAtrasDoProxy(t *testing.T) {
	e := setup(t)
	e.srv.Proxy = net.ParseIP("192.168.1.10")
	ask := func(from, fwd string) bool {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = from + ":5000"
		r.Header.Set("X-Forwarded-For", fwd)
		return e.srv.allow(r, "x", 1)
	}
	if !ask("192.168.1.10", "200::1") || !ask("192.168.1.10", "200::2") {
		t.Error("visitantes diferentes dividiram o mesmo limite")
	}
	if ask("192.168.1.10", "9.9.9.9, 200::1") {
		t.Error("visitante escapou do limite inventando um endereço")
	}
	if !ask("10.0.0.5", "200::7") || ask("10.0.0.5", "200::8") {
		t.Error("confiou no cabeçalho de quem não é o proxy")
	}
	e.srv.Closed = true
	if _, err := e.srv.Issue(request(t, key(t), "novo.bl")); !refused(err, 503) {
		t.Errorf("emitiu com o registro fechado: %v", err)
	}
}
