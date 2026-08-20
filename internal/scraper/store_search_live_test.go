//go:build integration

package scraper

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/couchdb"
	"buscalogo-agent/internal/logx"
)

func TestSearchAnimeLiveCouchDB(t *testing.T) {
	if os.Getenv("BUSCALOGO_LIVE_SEARCH") == "" {
		t.Skip("set BUSCALOGO_LIVE_SEARCH=1")
	}
	cfg := config.Default()
	cfg.CouchDB.Enabled = true
	cfg.CouchDB.Mode = "external"
	cfg.CouchDB.Listen = "127.0.0.1"
	cfg.CouchDB.Port = 5984
	if resp, err := http.Get("http://127.0.0.1:9970/api/couchdb/info"); err == nil && resp.StatusCode == 200 {
		var wrap struct {
			Info struct {
				AdminUser     string `json:"admin_user"`
				AdminPassword string `json:"admin_password"`
			} `json:"info"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&wrap)
		_ = resp.Body.Close()
		cfg.CouchDB.AdminUser = wrap.Info.AdminUser
		cfg.CouchDB.AdminPassword = wrap.Info.AdminPassword
	}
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
