package ca

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPrefereEmissorQueCobreSubdominios(t *testing.T) {
	srv := func(extra string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"ready":true,"fingerprint_sha256":"aa"%s}`, extra)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	old, cur := srv(""), srv(`,"wildcard":true`)
	got, _ := (&AgentHelper{}).discoverIssuers([]string{old, cur}, "aa")
	if len(got) != 2 || got[0].BaseURL != cur || got[1].BaseURL != old {
		t.Fatalf("ordem: %+v", got)
	}
}
