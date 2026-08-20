package scraper

import (
	"testing"
)

func TestPrioritizeDatabases(t *testing.T) {
	dbs := []string{
		"bl_scraping_microsoft_com",
		"bl_scraping_animesonlinecc_to",
		"bl_scraping_www_anime_planet_com",
	}
	got := prioritizeDatabases(dbs, []string{"anime"})
	if got[0] != "bl_scraping_animesonlinecc_to" && got[0] != "bl_scraping_www_anime_planet_com" {
		t.Fatalf("expected anime db first, got %v", got)
	}
	if dbNamePriority("bl_scraping_animesonlinecc_to", []string{"anime"}) == 0 {
		t.Fatal("anime db should have priority")
	}
}

func TestMangoSelectorForTerms(t *testing.T) {
	sel := mangoSelectorForTerms([]string{"anime", "online"})
	if sel == nil {
		t.Fatal("selector nil")
	}
	if sel["doc_type"] == nil {
		t.Fatal("missing doc_type")
	}
	and, ok := sel["$and"].([]map[string]any)
	if !ok || len(and) != 2 {
		t.Fatalf("$and clauses: %#v", sel["$and"])
	}
}

func TestSearchCandidateCap(t *testing.T) {
	if searchCandidateCap(50) < 200 {
		t.Fatal("cap too low")
	}
	if searchCandidateCap(1000) > searchCandidateMax {
		t.Fatal("cap too high")
	}
}
