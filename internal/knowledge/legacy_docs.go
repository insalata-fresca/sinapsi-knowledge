package knowledge

import (
	"crypto/sha256"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

type legacyFile struct {
	Path string `json:"path"`
	SHA  string `json:"content_sha"`
	body string
}

func snapshotFile(name string, raw []byte) legacyFile {
	return legacyFile{Path: name, SHA: fmt.Sprintf("%x", sha256.Sum256(raw)), body: strings.ToValidUTF8(string(raw), "�")}
}

var (
	legacySlug    = regexp.MustCompile(`[^a-z0-9-]+`)
	legacyHeading = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	caveatHeading = regexp.MustCompile(`^##\s`)
)

func (ix *Index) PatternNames() []string {
	names := make([]string, 0, len(ix.patternFiles))
	for name := range ix.patternFiles {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (ix *Index) LegacyPattern(name string) map[string]any {
	slug := strings.Trim(legacySlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	file, ok := ix.patternFiles[slug]
	if !ok {
		return map[string]any{"error": fmt.Sprintf("pattern '%s' not found", name), "available": ix.PatternNames()}
	}
	front := map[string]string{}
	body := file.body
	if rest, ok := strings.CutPrefix(body, "---\n"); ok {
		if raw, content, ok := strings.Cut(rest, "\n---\n"); ok {
			for _, line := range strings.Split(raw, "\n") {
				if key, value, ok := strings.Cut(line, ":"); ok {
					front[strings.TrimSpace(key)] = strings.TrimSpace(value)
				}
			}
			body = content
		}
	}
	return map[string]any{"name": slug, "front_matter": front, "body": body, "_source": file}
}

func legacyLines(body string) []string {
	return strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body), "\n")
}

func (ix *Index) LegacyTopic(doc, kind, topic string) map[string]any {
	file, ok := ix.docFiles[doc]
	if !ok {
		return map[string]any{"error": doc + " not materialised yet"}
	}
	needle := strings.ToLower(topic)
	lines := legacyLines(file.body)
	start, depth, end := -1, 0, len(lines)
	for i, line := range lines {
		match := legacyHeading.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		if start >= 0 && len(match[1]) <= depth {
			end = i
			break
		}
		if start < 0 && match[2] != "" && strings.Contains(strings.ToLower(match[2]), needle) {
			start, depth = i, len(match[1])
		}
	}
	if start < 0 {
		return map[string]any{"topic": topic, "error": "no matching " + kind + " heading found"}
	}
	return map[string]any{"topic": topic, "body": strings.TrimSpace(strings.Join(lines[start:end], "\n")), "_source": file}
}

func (ix *Index) LegacyCaveat(query string) map[string]any {
	file, ok := ix.docFiles["caveats.md"]
	if !ok {
		return map[string]any{"error": "caveats.md not materialised yet"}
	}
	lines := strings.Split(file.body, "\n")
	results := []string{}
	needle := strings.ToLower(query)
	start := 0
	for end := 1; end <= len(lines) && len(results) < 10; end++ {
		if end == len(lines) || caveatHeading.MatchString(lines[end]) {
			block := strings.Join(lines[start:end], "\n")
			if strings.Contains(strings.ToLower(block), needle) {
				results = append(results, block)
			}
			start = end
		}
	}
	return map[string]any{"query": query, "hit_count": len(results), "results": results, "_source": file}
}

func (ix *Index) LegacyLXC(id string) map[string]any {
	key := strings.ToLower(strings.TrimSpace(id))
	if entry, ok := ix.Resolve(id); ok && entry.Kind == "container" {
		key = strings.TrimPrefix(entry.ID, "ct:")
	}
	key = strings.TrimPrefix(key, "lxc-")
	if ctid, ok := ix.lxcAliases[key]; ok {
		key = ctid
	}
	if ctid, ok := strings.CutPrefix(key, "ct:"); ok {
		key = ctid
	}
	// Prefer a complete identifier over a filename prefix.
	for _, doc := range ix.lxcs {
		stem := strings.TrimPrefix(strings.TrimSuffix(doc.Filename, ".md"), "lxc-")
		if key == doc.CTID || key == strings.ToLower(stem) {
			return map[string]any{"id": id, "body": doc.body, "_source": doc.source}
		}
	}
	for _, doc := range ix.lxcs {
		stem := strings.TrimPrefix(strings.TrimSuffix(doc.Filename, ".md"), "lxc-")
		if key != "" && (key == doc.CTID || strings.HasPrefix(strings.ToLower(stem), key)) {
			return map[string]any{"id": id, "body": doc.body, "_source": doc.source}
		}
	}
	return map[string]any{"id": id, "error": "no matching state/lxc-* doc found"}
}

func (ix *Index) LegacyLXCs() map[string]any {
	lxcs := make([]map[string]any, 0, len(ix.lxcs))
	for _, doc := range ix.lxcs {
		var title any
		if doc.Title != "" {
			title = doc.Title
		}
		lxcs = append(lxcs, map[string]any{
			"ctid": doc.CTID, "slug": doc.Slug, "filename": doc.Filename, "title": title, "summary": doc.Summary,
		})
	}
	return map[string]any{"lxcs": lxcs, "count": len(lxcs)}
}

func (ix *Index) loadLegacySearchDocs(src loadSources, warn func(string, ...any)) {
	for _, file := range ix.docFiles {
		ix.addLegacySearchDoc(file)
	}
	for _, item := range ix.lxcs {
		ix.addLegacySearchDoc(item.source)
	}
	for _, pattern := range []string{"docs/*.md", "scopes/*.md", "backlog.md"} {
		for _, name := range src.glob(pattern) {
			if _, loaded := ix.docFiles[name]; loaded {
				continue
			}
			raw, err := src.read(name)
			if err != nil {
				warn("%s: %v", name, err)
				continue
			}
			ix.addLegacySearchDoc(snapshotFile(name, raw))
		}
	}
}

func (ix *Index) addLegacySearchDoc(file legacyFile) {
	d := searchDoc{id: file.Path, kind: "doc", title: firstHeading(file.body), path: file.Path, body: file.body}
	if d.title == "" {
		d.title = path.Base(file.Path)
	}
	d.idL, d.titleL, d.bodyL = strings.ToLower(d.id), strings.ToLower(d.title), strings.ToLower(d.body)
	ix.legacySearch = append(ix.legacySearch, d)
}
