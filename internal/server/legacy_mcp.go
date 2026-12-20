package server

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/knowledge"
)

func legacyTool(name, description string, required []string, props map[string]any,
	run func(*knowledge.Index, url.Values) any,
) tool {
	return tool{Name: name, Description: description, InputSchema: schema(required, props),
		run: func(_ context.Context, ix *knowledge.Index, args url.Values) (any, error) {
			return run(ix, args), nil
		}}
}

func legacyLookup(name, description, arg string, run func(*knowledge.Index, string) any) tool {
	return legacyTool(name, description, []string{arg}, map[string]any{arg: str(arg)},
		func(ix *knowledge.Index, args url.Values) any { return run(ix, args.Get(arg)) })
}

func (s *Server) configureTools(compat bool) {
	s.tools = slices.Clone(v1Tools)
	if compat {
		s.tools = append(s.tools,
			legacyTool("list_patterns", "List canonical pattern slugs.", nil, map[string]any{},
				func(ix *knowledge.Index, _ url.Values) any {
					names := ix.PatternNames()
					return map[string]any{"patterns": names, "count": len(names)}
				}),
			legacyLookup("get_pattern", "Return a canonical Markdown pattern and its front matter.", "name",
				func(ix *knowledge.Index, name string) any { return ix.LegacyPattern(name) }),
			legacyLookup("get_decision", "Find a decision by heading substring.", "topic",
				func(ix *knowledge.Index, topic string) any {
					return ix.LegacyTopic("docs/decisions.md", "decision", topic)
				}),
			legacyLookup("get_convention", "Find a convention by heading substring.", "topic",
				func(ix *knowledge.Index, topic string) any {
					return ix.LegacyTopic("docs/conventions.md", "convention", topic)
				}),
			legacyLookup("get_caveat", "Find up to ten caveat blocks by substring.", "query",
				func(ix *knowledge.Index, query string) any { return ix.LegacyCaveat(query) }),
			legacyLookup("get_lxc", "Return an LXC snapshot by numeric CTID or state filename slug.", "id",
				func(ix *knowledge.Index, id string) any { return ix.LegacyLXC(id) }),
			legacyTool("list_lxcs", "List LXC state snapshots and their summaries.", nil, map[string]any{},
				func(ix *knowledge.Index, _ url.Values) any { return ix.LegacyLXCs() }),
			legacyTool("canon_exists", "List declared canon entries and their observation state.", nil,
				map[string]any{"kind": str("Entry kind"), "site": str("Site id"), "id": str("Entry id")},
				func(ix *knowledge.Index, a url.Values) any {
					return ix.CanonExists(a.Get("kind"), a.Get("site"), a.Get("id"))
				}),
			legacyLookup("canon_entry", "Get a declared canon entry with links and provenance.", "id",
				func(ix *knowledge.Index, id string) any { return ix.CanonEntry(id) }),
			legacyTool("canon_differences", "List differences available from the loaded canon snapshot.", nil,
				map[string]any{"kind": str("Difference kind")},
				func(ix *knowledge.Index, a url.Values) any { return ix.CanonDifferences(a.Get("kind")) }),
			tool{Name: "search", Description: "Search platform documents with optional source filtering.",
				InputSchema: schema([]string{"query"}, map[string]any{
					"query": str("Words or phrases"), "source": str("operations or agent-learnings"),
					"limit": map[string]any{"type": "integer", "default": 10},
				}),
				run: func(ctx context.Context, ix *knowledge.Index, a url.Values) (any, error) {
					limit := 10
					if raw := a.Get("limit"); raw != "" {
						parsed, err := strconv.Atoi(raw)
						if err != nil {
							return map[string]any{"query": a.Get("query"), "error": "limit must be an integer"}, nil
						}
						limit = parsed
					}
					return s.search.LegacySearch(ctx, ix, a.Get("query"), a.Get("source"), limit), nil
				}},
		)
		for i, item := range s.tools {
			switch item.Name {
			case "canon_applies":
				s.tools[i].run = func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
					target, action := a.Get("target"), a.Get("action")
					envelope := ix.CanonAction(target, action, false)
					result, err := ix.Applies(target, action)
					if err != nil {
						return struct {
							knowledge.CanonEnvelope
							Precedence string `json:"canon_precedence,omitempty"`
						}{envelope, ix.CanonPrecedence()}, nil
					}
					return struct {
						knowledge.Applicability
						knowledge.CanonEnvelope
					}{result, envelope}, nil
				}
			case "canon_change":
				s.tools[i].run = func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
					target, action := a.Get("target"), a.Get("action")
					envelope := ix.CanonAction(target, action, true)
					result, err := ix.Change(target, action)
					if err != nil {
						return struct {
							knowledge.CanonEnvelope
							Precedence string `json:"canon_precedence,omitempty"`
						}{envelope, ix.CanonPrecedence()}, nil
					}
					return struct {
						knowledge.Change
						knowledge.CanonEnvelope
					}{result, envelope}, nil
				}
			}
		}
	}
	for i := range s.tools {
		if strings.HasPrefix(s.tools[i].Name, "canon_") {
			s.tools[i].Description += " The Canon is one page, fetched with canon_rule id CANON, with rule records, procedures and facts (id FACTS) below it."
		}
		s.tools[i].Annotations = readOnly
	}
}
