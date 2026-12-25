//go:build integration

package scraper

import (
	"os"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/logx"
)

func TestSearchAnimeLiveCouchDB(t *testing.T) {
	if os.Getenv("BUSCALOGO_LIVE_SEARCH") == "" {
		t.Skip("set BUSCALOGO_LIVE_SEARCH=1, BUSCALOGO_LIVE_COUCH_USER e BUSCALOGO_LIVE_COUCH_PASSWORD")
	}
	cfg := config.Default()
	cfg.CouchDB.Enabled = true
	cfg.CouchDB.Mode = "external"
	cfg.CouchDB.Listen = "127.0.0.1"
	cfg.CouchDB.Port = 5984
	cfg.CouchDB.AdminUser = os.Getenv("BUSCALOGO_LIVE_COUCH_USER")
	cfg.CouchDB.AdminPassword = os.Getenv("BUSCALOGO_LIVE_COUCH_PASSWORD")
	buf := logx.NewBuffer(200)
	cdb := couchdb.New(cfg, buf)
	if err := cdb.Ping(); err != nil {
		t.Skip("couchdb offline:", err)
	}
	st := NewStore(cdb)
	hits, err := st.Search("anime", "q1", "peer1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) < 20 {
		t.Fatalf("expected many anime hits, got %d", len(hits))
	}
}
