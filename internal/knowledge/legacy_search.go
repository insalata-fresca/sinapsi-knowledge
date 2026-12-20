package knowledge

import (
	"context"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/fts"
)

type SearchBackend struct {
	Configured bool
	Store      fts.Store
}

func (b SearchBackend) Health(ctx context.Context) string {
	if !b.Configured {
		return "memory"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if b.Store != nil && b.Store.Probe(ctx) == nil {
		return "postgres"
	}
	return "postgres_degraded"
}

type legacySearchHit struct {
	Area    string  `json:"area"`
	Relpath string  `json:"relpath"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
	DocID   string  `json:"doc_id"`
	Source  string  `json:"source"`
	Path    string  `json:"path"`
	Title   string  `json:"title"`
}

var searchTokens = regexp.MustCompile(`"[^"]*"|[^\s"]+`)

func webSearchQuery(query string) string {
	words := searchTokens.FindAllString(query, -1)
	var out []string
	negate := false
	for _, word := range words {
		switch word {
		case "AND":
			continue
		case "NOT":
			negate = true
			continue
		}
		if negate {
			word = "-" + word
			negate = false
		}
		out = append(out, word)
	}
	return strings.Join(out, " ")
}

func (b SearchBackend) LegacySearch(ctx context.Context, ix *Index, query, source string, limit int) map[string]any {
	limit = min(max(1, limit), 30)
	source = strings.TrimSpace(source)
	translated := webSearchQuery(query)
	backend := "memory"
	results := []legacySearchHit{}
	if translated == "" {
		return map[string]any{"query": query, "error": "search failed: query is required", "backend": backend}
	}
	if b.Store != nil {
		dbCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		hits, err := b.Store.Search(dbCtx, translated, source, limit)
		cancel()
		if err == nil {
			backend = "postgres"
			for _, hit := range hits {
				results = append(results, legacyHit(hit.DocID, hit.Source, hit.Path, hit.Title, hit.Snippet, -hit.Rank))
			}
		}
	}
	if backend == "memory" && (source == "" || source == "operations") {
		terms := uniqueTerms(strings.ReplaceAll(translated, "\"", ""))
		for _, hit := range rankSearch(ix.legacySearch, terms, nil, limit) {
			results = append(results, legacyHit("operations:"+hit.Path, "operations", hit.Path, hit.Title, hit.Snippet, -float64(hit.Score)))
		}
	}
	return map[string]any{"query": query, "result_count": len(results), "results": results, "backend": backend}
}

func legacyHit(id, source, filename, title, snippet string, score float64) legacySearchHit {
	area, rel := "root", filename
	if source == "agent-learnings" {
		area = source
	} else if dir, rest, ok := strings.Cut(filename, "/"); ok {
		area, rel = dir, rest
		if strings.HasPrefix(filename, patternsDir+"/") {
			area, rel = "patterns", path.Base(filename)
		}
	}
	return legacySearchHit{area, rel, snippet, score, id, source, filename, title}
}
