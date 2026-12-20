package knowledge

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/canoncheck"
	"github.com/insalata-fresca/sinapsi-knowledge/internal/source"
	"gopkg.in/yaml.v3"
)

// DocFiles are the Markdown docs split into searchable `## ` sections.
var DocFiles = []string{"docs/decisions.md", "caveats.md", "docs/conventions.md", "docs/coordination.md"}

const (
	canonDir    = "canon"
	patternsDir = "services/policy/patterns"
)

var inventoryDirs = map[string]string{"sites": "site", "hosts": "host", "containers": "container", "controls": "control"}

// Load reads root and builds an Index. Unreadable or invalid individual files
// become Warnings so one bad record does not take the service down; a root
// with no canon/rules directory, or no valid rule in it, is an error.
func Load(root string) (*Index, error) {
	return loadIndex(root, false)
}

// LoadBundle requires a manifest even if a root could also be read as a tree.
func LoadBundle(root string) (*Index, error) {
	return loadIndex(root, true)
}

func loadIndex(root string, requireBundle bool) (*Index, error) {
	manifest, digest, snapshot, err := readBundle(root, requireBundle)
	if err != nil {
		return nil, fmt.Errorf("bundle %q: %w", root, err)
	}
	src := loadSources{tree: os.DirFS(root), bundle: snapshot}
	ix := &Index{
		LoadedAt:     time.Now().UTC(),
		LoadedFrom:   "tree",
		patternFiles: map[string]legacyFile{},
		docFiles:     map[string]legacyFile{},
		byID:         map[string]*Entry{},
		byLow:        map[string]*Entry{},
		procBy:       map[string]*Procedure{},
		out:          map[string][]Edge{},
		in:           map[string][]Edge{},
	}
	if manifest != nil {
		ix.revisionTime = &manifest.Time
		ix.LoadedFrom, ix.BundleCommit, ix.BundleDigest = "bundle", manifest.Commit, digest
	}
	warn := func(format string, a ...any) { ix.Warnings = append(ix.Warnings, fmt.Sprintf(format, a...)) }

	ix.rules = readEntries(src, "rules", warn)
	if len(ix.rules) == 0 { // fail closed: never replace a good index with one that has no rules
		return nil, fmt.Errorf("knowledge root %q: canon/rules/ holds no valid rules (%d warnings)", root, len(ix.Warnings))
	}
	for _, sub := range []string{"sites", "hosts", "containers", "controls"} {
		ix.inventory = append(ix.inventory, readEntries(src, sub, warn)...)
	}
	ix.loadCanonDocuments(src, warn)
	ix.loadProcedures(src, warn)
	ix.loadDocs(src, warn)

	rulesPath := "canon/rules-text.md"
	raw, err := src.read(rulesPath)
	if errors.Is(err, fs.ErrNotExist) {
		rulesPath = "services/policy/rules/rules.md"
		raw, err = src.read(rulesPath)
	}
	if err == nil {
		blocks := make(map[string]canoncheck.RuleBlock)
		for _, block := range canoncheck.ExtractRules(string(raw)) {
			blocks["rule:"+block.ID] = block
		}
		defined := len(blocks)
		ix.definedRules = &defined
		for _, entry := range ix.rules {
			entry.RuleText = blocks[entry.ID].Text
			entry.SourceHash = blocks[entry.ID].Hash
			if entry.SourceHash != "" {
				entry.SourcePath = rulesPath
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		warn("%s: %v", rulesPath, err)
	}
	ix.loadLXCs(src, warn)
	ix.loadLegacySearchDocs(src, warn)

	for _, e := range ix.rules {
		ix.register(e, warn)
	}
	for _, e := range ix.inventory {
		ix.register(e, warn)
	}
	for _, p := range ix.procs {
		ix.register(&p.Entry, warn)
	}
	ix.buildEdges()
	ix.loadLegacyInventory(src, warn)
	ix.buildSearch()
	return ix, nil
}

func (ix *Index) register(e *Entry, warn func(string, ...any)) {
	if _, dup := ix.byID[e.ID]; dup {
		warn("duplicate id %s (%s)", e.ID, e.Path)
		return
	}
	ix.byID[e.ID] = e
	ix.byLow[strings.ToLower(e.ID)] = e
}

func readEntries(src loadSources, sub string, warn func(string, ...any)) []*Entry {
	var out []*Entry
	for _, rel := range src.glob(path.Join(canonDir, sub, "*.yaml")) {
		raw, err := src.read(rel)
		if err != nil {
			warn("%s: %v", rel, err)
			continue
		}
		var e Entry
		if err := yaml.Unmarshal(raw, &e); err != nil {
			warn("%s: %v", rel, err)
			continue
		}
		if e.ID == "" || e.Kind == "" {
			warn("%s: missing id or kind", rel)
			continue
		}
		e.Path = rel
		out = append(out, &e)
	}
	return out
}

func (ix *Index) loadProcedures(src loadSources, warn func(string, ...any)) {
	byName := map[string]*Procedure{}
	for _, e := range readEntries(src, "procedures", warn) {
		name := strings.TrimPrefix(e.ID, "proc:")
		byName[name] = &Procedure{Entry: *e, Name: name, Sources: []string{e.Path}}
	}
	for _, rel := range src.glob(path.Join(patternsDir, "*.md")) {
		raw, err := src.read(rel)
		if err != nil {
			warn("%s: %v", rel, err)
			continue
		}
		meta, body, err := splitFrontMatter(raw)
		if err != nil {
			warn("%s: front matter: %v", rel, err)
		}
		name := strings.TrimSuffix(path.Base(rel), ".md")
		ix.patternFiles[name] = snapshotFile(rel, raw)
		if n, ok := meta["pattern_name"].(string); ok && n != "" {
			name = n
		}
		p := byName[name]
		if p == nil {
			p = &Procedure{Name: name, Entry: Entry{ID: "proc:" + name, Kind: "procedure", Path: rel}}
			byName[name] = p
		}
		p.Sources = append(p.Sources, rel)
		p.Meta, p.Body = meta, body
		p.SourcePath = rel
		p.SourceHash = source.Digest(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")))
		if p.Title == "" {
			if t, ok := meta["title"].(string); ok {
				p.Title = t
			} else {
				p.Title = firstHeading(body)
			}
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		ix.procs = append(ix.procs, byName[n])
		ix.procBy[n] = byName[n]
	}
}

// splitFrontMatter separates a leading `---` YAML block from the Markdown body.
func splitFrontMatter(raw []byte) (map[string]any, string, error) {
	s := string(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")))
	if !strings.HasPrefix(s, "---\n") {
		return nil, s, nil
	}
	rest := s[4:]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			end = len(rest) - 4
		} else {
			return nil, s, nil
		}
	}
	var meta map[string]any
	err := yaml.Unmarshal([]byte(rest[:end]), &meta)
	if m, ok := jsonSafe(meta).(map[string]any); ok {
		meta = m
	}
	body := ""
	if end+5 <= len(rest) {
		body = rest[end+5:]
	}
	return meta, strings.TrimLeft(body, "\n"), err
}

func firstHeading(md string) string {
	for _, l := range strings.Split(md, "\n") {
		if t, ok := strings.CutPrefix(l, "# "); ok {
			return strings.TrimSpace(t)
		}
	}
	return ""
}

func (ix *Index) loadDocs(src loadSources, warn func(string, ...any)) {
	for _, doc := range DocFiles {
		raw, err := src.read(doc)
		if err != nil {
			warn("%s: %v", doc, err)
			continue
		}
		ix.docFiles[doc] = snapshotFile(doc, raw)
		ix.sections = append(ix.sections, splitSections(doc, string(raw))...)
	}
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// splitSections cuts a Markdown doc at `## ` headings, ignoring fenced code.
// Text before the first `## ` becomes a section titled by the `# ` heading.
func splitSections(doc, md string) []*Section {
	var (
		out    []*Section
		cur    *Section
		fenced bool
		title  = firstHeading(md)
		seen   = map[string]int{}
		flush  = func() {
			if cur == nil {
				return
			}
			cur.Body = strings.TrimSpace(cur.Body)
			if cur.Body != "" || cur.Heading != title {
				out = append(out, cur)
			}
		}
		newSect = func(h string) *Section {
			slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(h), "-"), "-")
			if len(slug) > 60 {
				slug = strings.TrimRight(slug[:60], "-")
			}
			seen[slug]++
			if seen[slug] > 1 {
				slug = fmt.Sprintf("%s-%d", slug, seen[slug])
			}
			return &Section{ID: doc + "#" + slug, Doc: doc, Heading: h}
		}
	)
	if title == "" {
		title = doc
	}
	cur = newSect(title)
	for _, l := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fenced = !fenced
		}
		if h, ok := strings.CutPrefix(l, "## "); ok && !fenced {
			flush()
			cur = newSect(strings.TrimSpace(h))
			continue
		}
		if strings.HasPrefix(l, "# ") && cur.Heading == title && cur.Body == "" {
			continue // the doc title names the preamble section
		}
		cur.Body += l + "\n"
	}
	flush()
	return out
}

func (ix *Index) buildEdges() {
	add := func(from, to, rel string) {
		e := Edge{From: from, To: to, Rel: rel}
		ix.out[from] = append(ix.out[from], e)
		ix.in[to] = append(ix.in[to], e)
	}
	for _, e := range ix.byID {
		if e.AppliesTo != nil && e.AppliesTo.Site != "" {
			add(e.ID, e.AppliesTo.Site, "scoped_to")
		}
		for _, c := range e.EnforcedBy {
			add(e.ID, c.Control, "enforced_by")
		}
		for _, r := range e.Requires {
			add(e.ID, r, "requires")
		}
		for _, r := range e.Implements {
			add(e.ID, r, "implements")
		}
	}
	for _, m := range []map[string][]Edge{ix.out, ix.in} {
		for k := range m {
			sort.Slice(m[k], func(i, j int) bool {
				a, b := m[k][i], m[k][j]
				return a.From+a.To+a.Rel < b.From+b.To+b.Rel
			})
		}
	}
}

// jsonSafe rewrites parsed YAML so encoding/json can marshal it: maps with
// non-string keys (e.g. `1: a`, `true: b`) become map[string]any.
func jsonSafe(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = jsonSafe(e)
		}
		return x
	case map[any]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[fmt.Sprint(k)] = jsonSafe(e)
		}
		return m
	case []any:
		for i, e := range x {
			x[i] = jsonSafe(e)
		}
	}
	return v
}
