package knowledge

import (
	"errors"
	"io/fs"
	"strings"
)

type canonDocument struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Text     string `json:"text"`
	Revision string `json:"revision"`
}

func documentID(id string) string {
	switch strings.ToUpper(strings.TrimSpace(id)) {
	case "CANON", "PAGE":
		return "CANON"
	case "FACTS":
		return "FACTS"
	}
	return ""
}

func (ix *Index) loadCanonDocuments(src loadSources, warn func(string, ...any)) {
	ix.canonDocs = make(map[string]canonDocument)
	// The page enables the new contract. A facts file alone leaves legacy answers intact.
	for _, doc := range []canonDocument{
		{ID: "CANON", Kind: "page", Path: "canon/canon.md"},
		{ID: "FACTS", Kind: "facts", Path: "canon/facts.md"},
	} {
		raw, err := src.read(doc.Path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				warn("%s: %v", doc.Path, err)
			}
			if doc.ID == "CANON" {
				return
			}
			continue
		}
		doc.Text, doc.Revision = string(raw), ix.BundleCommit
		ix.canonDocs[doc.ID] = doc
	}
}

func (ix *Index) CanonPrecedence() string {
	if _, ok := ix.canonDocs["CANON"]; ok {
		return "These records sit below the Canon page (fetch it with canon_rule id CANON), which takes precedence wherever they disagree."
	}
	return ""
}

func (ix *Index) CanonRule(id string) (any, error) {
	if key := documentID(id); key != "" {
		if doc, ok := ix.canonDocs[key]; ok {
			return doc, nil
		}
		return ix.canonMissing("not in this bundle", key), nil
	}
	rule, err := ix.Rule(id)
	if err != nil {
		return nil, err
	}
	return struct {
		Entry
		Precedence string `json:"canon_precedence,omitempty"`
	}{rule, ix.CanonPrecedence()}, nil
}
