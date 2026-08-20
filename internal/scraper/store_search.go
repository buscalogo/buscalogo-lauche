package scraper

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

const (
	searchPerDBHigh      = 500
	searchPerDBLow       = 40
	searchScanBatchHigh  = 500
	searchScanBatchLow   = 120
	searchCandidateMin   = 200
	searchCandidateMax   = 4000
)

func dbNamePriority(db string, terms []string) int {
	low := strings.ToLower(db)
	n := 0
	for _, t := range terms {
		if t != "" && strings.Contains(low, t) {
			n++
		}
	}
	return n
}

func prioritizeDatabases(dbs []string, terms []string) []string {
	type item struct {
		name string
		pri  int
	}
	items := make([]item, len(dbs))
	for i, db := range dbs {
		items[i] = item{name: db, pri: dbNamePriority(db, terms)}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].pri != items[j].pri {
			return items[i].pri > items[j].pri
		}
		return items[i].name < items[j].name
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.name
	}
	return out
}

func searchCandidateCap(finalLimit int) int {
	cap := finalLimit * 8
	if cap < searchCandidateMin {
		cap = searchCandidateMin
	}
	if cap > searchCandidateMax {
		cap = searchCandidateMax
	}
	return cap
}

func (st *Store) searchAllHostDBs(terms []string, finalLimit int) ([]StoredDoc, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	dbs, err := st.hostDatabases()
	if err != nil {
		dbs = nil
	}
	if len(dbs) == 0 {
		return st.searchLegacyDB(terms, searchPerDBHigh)
	}

	dbs = prioritizeDatabases(dbs, terms)
	high := make([]string, 0)
	low := make([]string, 0)
	for _, db := range dbs {
		if dbNamePriority(db, terms) > 0 {
			high = append(high, db)
		} else {
			low = append(low, db)
		}
	}

	cap := searchCandidateCap(finalLimit)
	all := st.searchDBsParallel(high, terms, searchPerDBHigh, searchScanBatchHigh, false)
	if len(all) < cap {
		extra := st.searchDBsParallel(low, terms, searchPerDBLow, searchScanBatchLow, true)
		all = append(all, extra...)
	}
	if len(all) < cap {
		if legacy, _ := st.searchLegacyDB(terms, minInt(finalLimit*2, searchPerDBHigh)); len(legacy) > 0 {
			all = append(all, legacy...)
		}
	}
	if len(all) > cap {
		all = all[:cap]
	}
	return all, nil
}

func (st *Store) searchLegacyDB(terms []string, limit int) ([]StoredDoc, error) {
	info, err := st.cdb.DbInfo(scrapingDBLegacy)
	if err != nil || info.DocCount == 0 {
		return nil, nil
	}
	return st.searchDocsInDBScan(scrapingDBLegacy, terms, limit, searchScanBatchHigh, false)
}

func (st *Store) searchDBsParallel(dbs []string, terms []string, perDB, batch int, quickOnly bool) []StoredDoc {
	if len(dbs) == 0 {
		return nil
	}
	type batchResult struct {
		docs []StoredDoc
	}
	ch := make(chan batchResult, len(dbs))
	var wg sync.WaitGroup
	for _, db := range dbs {
		wg.Add(1)
		go func(db string) {
			defer wg.Done()
			docs, err := st.searchDocsInDB(db, terms, perDB, batch, quickOnly)
			if err != nil || len(docs) == 0 {
				return
			}
			ch <- batchResult{docs: docs}
		}(db)
	}
	go func() {
		wg.Wait()
		close(ch)
	}()
	out := make([]StoredDoc, 0, len(dbs)*perDB/4)
	for r := range ch {
		out = append(out, r.docs...)
	}
	return out
}

func (st *Store) searchDocsInDB(db string, terms []string, limit, batch int, quickOnly bool) ([]StoredDoc, error) {
	if docs, err := st.searchDocsInDBMango(db, terms, limit); err == nil && len(docs) > 0 {
		return docs, nil
	}
	return st.searchDocsInDBScan(db, terms, limit, batch, quickOnly)
}

func (st *Store) searchDocsInDBMango(db string, terms []string, limit int) ([]StoredDoc, error) {
	selector := mangoSelectorForTerms(terms)
	if selector == nil {
		return nil, nil
	}
	rows, err := st.cdb.FindDocs(db, selector, limit, 0)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make([]StoredDoc, 0, len(rows))
	for _, row := range rows {
		var doc StoredDoc
		if json.Unmarshal(row.Doc, &doc) != nil {
			continue
		}
		if doc.DocType != "enhanced_scraping_result" && doc.DocType != "scraping_result" {
			continue
		}
		doc.ID = row.ID
		doc.Rev = row.Rev
		if calculateRelevance(doc, terms).score <= 0 {
			continue
		}
		out = append(out, doc)
	}
	return out, nil
}

func (st *Store) searchDocsInDBScan(db string, terms []string, limit, batch int, quickOnly bool) ([]StoredDoc, error) {
	if limit <= 0 {
		return nil, nil
	}
	if batch <= 0 {
		batch = searchScanBatchLow
	}
	out := make([]StoredDoc, 0, limit)
	skip := 0
	emptyBatches := 0
	maxBatches := 0
	if quickOnly {
		maxBatches = 1
	}
	for len(out) < limit {
		if maxBatches > 0 && emptyBatches >= maxBatches && len(out) == 0 {
			break
		}
		part, err := st.listResultsInDBSearch(db, batch, skip)
		if err != nil || len(part) == 0 {
			break
		}
		matched := 0
		for _, doc := range part {
			if calculateRelevance(doc, terms).score <= 0 {
				continue
			}
			out = append(out, doc)
			matched++
			if len(out) >= limit {
				return out, nil
			}
		}
		if matched == 0 {
			emptyBatches++
			if quickOnly {
				break
			}
			if emptyBatches >= 3 {
				break
			}
		} else {
			emptyBatches = 0
		}
		skip += len(part)
		if len(part) < batch {
			break
		}
	}
	return out, nil
}

func (st *Store) listResultsInDBSearch(db string, limit, skip int) ([]StoredDoc, error) {
	if limit <= 0 {
		limit = searchScanBatchLow
	}
	if limit > searchScanBatchHigh {
		limit = searchScanBatchHigh
	}
	if skip < 0 {
		skip = 0
	}
	rows, err := st.cdb.ListDocsPaged(db, "scraping_", "scraping_\ufff0", limit, skip)
	if err != nil {
		return nil, err
	}
	out := make([]StoredDoc, 0, len(rows))
	for _, row := range rows {
		var doc StoredDoc
		if json.Unmarshal(row.Doc, &doc) != nil {
			continue
		}
		if doc.DocType != "enhanced_scraping_result" && doc.DocType != "scraping_result" {
			continue
		}
		doc.ID = row.ID
		doc.Rev = row.Rev
		out = append(out, doc)
	}
	return out, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
