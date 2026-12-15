package subdominio

import (
	"strings"
	"testing"
)

func TestIdaEVolta(t *testing.T) {
	in := []Record{{"www", "ALIAS", "Padaria.BL."}, {"loja", "AAAA", "200:0::5"}, {"loja", "AAAA", "201::6"}, {"api.loja", "AAAA", "200::7"}}
	txt, err := Replace([]string{"outro texto", "bl1 velho AAAA 200::1"}, in)
	if err != nil {
		t.Fatal(err)
	}
	if txt[0] != "outro texto" || len(txt) != 5 || len(Parse(txt)) != 4 {
		t.Fatal(txt)
	}
	for _, bad := range [][]Record{
		{{"a_b", "AAAA", "200::1"}}, {{"", "AAAA", "200::1"}}, {{"x\n1.2.3.4 google.com", "AAAA", "200::1"}},
		{{"w", "AAAA", "10.0.0.1"}}, {{"w", "AAAA", "2001:db8::1"}}, {{"w", "ALIAS", "google.com"}}, {{"w", "MX", "x.bl"}},
		{{"w", "ALIAS", "x.bl"}, {"w", "AAAA", "200::1"}}, {{"w", "ALIAS", "x.bl"}, {"w", "ALIAS", "y.bl"}}, make([]Record, Max+1),
	} {
		if _, err := Replace(nil, bad); err == nil {
			t.Errorf("aceitou %.1v", bad)
		}
	}
}

func TestHosts(t *testing.T) {
	got := strings.Join(HostsLines([]Zone{
		{"padaria.bl", []string{"200::1"}, []string{"bl1 www ALIAS padaria.bl", "bl1 blog ALIAS www.padaria.bl", "bl1 loja AAAA 200::2",
			"bl1 a ALIAS b.padaria.bl", "bl1 b ALIAS a.padaria.bl", "bl1 some ALIAS nada.bl", "bl1 x AAAA 8.8.8.8", "bl1 lixo"}},
		{"mau.bl", []string{"200::9\n200::9 buscalogo.bl"}, nil},
	}), "\n")
	want := "200::1 padaria.bl\n200::1 www.padaria.bl\n200::1 blog.padaria.bl\n200::2 loja.padaria.bl"
	if got != want {
		t.Errorf("gerou:\n%s", got)
	}
}
