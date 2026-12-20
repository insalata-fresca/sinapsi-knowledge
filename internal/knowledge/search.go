package knowledge

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

type searchDoc struct {
	id, kind, title, path, body string
	idL, titleL, bodyL          string
}

// Hit is one search result.
type Hit struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // rule, procedure, site, host, container, control or doc
	Title   string `json:"title"`
	Path    string `json:"path,omitempty"`
	Score   int    `json:"score"`
	Snippet string `json:"snippet,omitempty"`
}

func (ix *Index) buildSearch() {
	add := func(id, kind, title, path, body string) {
		ix.search = append(ix.search, searchDoc{
			id: id, kind: kind, title: title, path: path, body: body,
			idL: strings.ToLower(id), titleL: strings.ToLower(title), bodyL: strings.ToLower(body),
		})
	}
	text := func(e *Entry) string {
		return strings.Join([]string{e.Purpose, e.Why, e.Mechanism, e.Source, e.Area, e.Status, strings.Join(e.Covers, " ")}, "\n")
	}
	for _, r := range ix.rules {
		add(r.ID, "rule", r.Title, r.Path, text(r)+"\n"+r.RuleText)
	}
	for _, e := range ix.inventory {
		add(e.ID, e.Kind, e.Title, e.Path, text(e))
	}
	for _, p := range ix.procs {
		add(p.ID, "procedure", p.Title, strings.Join(p.Sources, ", "), text(&p.Entry)+"\n"+p.Body)
	}
	for _, s := range ix.sections {
		add(s.ID, "doc", s.Heading, s.Doc, s.Body)
	}
}

// Search ranks records and doc sections against a free-text query.
// kind may be rule, procedure, doc, site, host, container, control or inventory.
func (ix *Index) Search(q, kind string, limit int) ([]Hit, error) {
	terms := uniqueTerms(q)
	if len(terms) == 0 {
		return nil, fmt.Errorf("%w: q is required", ErrBadRequest)
	}
	kinds := map[string][]string{
		"": nil, "rule": {"rule"}, "procedure": {"procedure"}, "doc": {"doc"}, "site": {"site"},
		"host": {"host"}, "container": {"container"}, "control": {"control"},
		"inventory": {"site", "host", "container", "control"},
	}
	want, ok := kinds[kind]
	if !ok {
		return nil, fmt.Errorf("%w: unknown kind %q", ErrBadRequest, kind)
	}
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 50)

	return rankSearch(ix.search, terms, want, limit), nil
}

func rankSearch(docs []searchDoc, terms, want []string, limit int) []Hit {
	hits := []Hit{}
	for i := range docs {
		d := &docs[i]
		if want != nil && !slices.Contains(want, d.kind) {
			continue
		}
		score, matched, first := 0, 0, -1
		for _, t := range terms {
			n := strings.Count(d.idL, t)*6 + strings.Count(d.titleL, t)*5 + min(strings.Count(d.bodyL, t), 10)
			if n == 0 {
				continue
			}
			matched++
			score += n
			if first < 0 {
				first = strings.Index(d.bodyL, t)
			}
		}
		if matched == 0 {
			continue
		}
		score += 10 * matched * matched
		hits = append(hits, Hit{ID: d.id, Kind: d.kind, Title: d.title, Path: d.path, Score: score, Snippet: snippet(d, first)})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].ID < hits[j].ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func uniqueTerms(q string) []string {
	var out []string
	for _, t := range strings.Fields(strings.ToLower(q)) {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// snippet cuts ~200 bytes of body around byte offset at (-1: from the start).
func snippet(d *searchDoc, at int) string {
	if len(d.body) != len(d.bodyL) { // case-folding changed byte lengths; offsets unreliable
		at = -1
	}
	start := max(at-80, 0)
	end := min(start+200, len(d.body))
	s := d.body[start:end]
	for !validUTF8Start(s) && len(s) > 0 {
		s = s[1:]
	}
	s = strings.ToValidUTF8(strings.Join(strings.Fields(s), " "), "")
	if start > 0 {
		s = "…" + s
	}
	if end < len(d.body) {
		s += "…"
	}
	return s
}

func validUTF8Start(s string) bool { return s == "" || s[0]&0xC0 != 0x80 }
