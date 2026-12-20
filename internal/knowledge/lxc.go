package knowledge

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

type LXCSummary struct {
	CTID     string `json:"ctid"`
	Slug     string `json:"slug"`
	Filename string `json:"filename"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
}

type lxcDoc struct {
	LXCSummary
	path, body string
	source     legacyFile
}

var lxcFilename = regexp.MustCompile(`^lxc-([0-9]+)(?:-(.+))?\.md$`)

func (ix *Index) loadLXCs(src loadSources, warn func(string, ...any)) {
	for _, name := range src.glob("state/lxc-*.md") {
		raw, err := src.read(name)
		if err != nil {
			warn("%s: %v", name, err)
			continue
		}
		doc := lxcDoc{path: name, body: string(raw), source: snapshotFile(name, raw)}
		doc.Filename = path.Base(name)
		doc.CTID = strings.TrimSuffix(doc.Filename, ".md")
		if m := lxcFilename.FindStringSubmatch(doc.Filename); m != nil {
			doc.CTID, doc.Slug = m[1], strings.ReplaceAll(m[2], "-", " ")
		}
		doc.Title = firstHeading(doc.body)
		for _, line := range strings.Split(doc.body, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "---") {
				chars := []rune(line)
				doc.Summary = string(chars[:min(200, len(chars))])
				break
			}
		}
		ix.lxcs = append(ix.lxcs, doc)
	}
}

func (ix *Index) LXCs() []LXCSummary {
	out := make([]LXCSummary, 0, len(ix.lxcs))
	for _, doc := range ix.lxcs {
		out = append(out, doc.LXCSummary)
	}
	return out
}

func (ix *Index) LXC(id string) (map[string]string, error) {
	key := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "lxc-")
	for _, doc := range ix.lxcs {
		stem := strings.TrimSuffix(strings.TrimPrefix(doc.Filename, "lxc-"), ".md")
		if key == doc.CTID || key == strings.ToLower(stem) {
			return map[string]string{"id": id, "body": doc.body, "_source": doc.path}, nil
		}
	}
	return nil, fmt.Errorf("%w: no LXC snapshot for %q", ErrNotFound, id)
}
