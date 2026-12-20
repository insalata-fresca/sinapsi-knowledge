package knowledge

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var ctRe = regexp.MustCompile(`(?i)^ct-?(\d+)(-.*)?$`)

var idPrefixes = []string{"", "rule:", "proc:", "site:", "host:", "ct:", "ctl:"}

// Resolve finds a record by id. It accepts the canonical id (`ct:9601`) and
// forgiving forms: case differences, a missing prefix (`CANON-0001`,
// `tier4-block`) and container names (`CT9601-example-service`, `ct-9601`).
func (ix *Index) Resolve(id string) (*Entry, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, false
	}
	low := strings.ToLower(id)
	if m := ctRe.FindStringSubmatch(id); m != nil {
		low = "ct:" + m[1]
	}
	for _, p := range idPrefixes {
		if e, ok := ix.byLow[p+low]; ok {
			return e, true
		}
	}
	return nil, false
}

func (ix *Index) mustResolve(id string) (*Entry, error) {
	if e, ok := ix.Resolve(id); ok {
		return e, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrNotFound, id)
}

// Rules lists every canon rule (summaries).
func (ix *Index) Rules() []Entry {
	out := make([]Entry, len(ix.rules))
	for i, r := range ix.rules {
		out[i] = r.Summary()
	}
	return out
}

// Rule returns one rule with its full notes.
func (ix *Index) Rule(id string) (Entry, error) {
	e, err := ix.mustResolve(id)
	if err != nil || e.Kind != "rule" {
		return Entry{}, fmt.Errorf("%w: rule %q", ErrNotFound, id)
	}
	return *e, nil
}

// Procedures lists every procedure without bodies.
func (ix *Index) Procedures() []Procedure {
	out := make([]Procedure, len(ix.procs))
	for i, p := range ix.procs {
		out[i] = p.Summary()
	}
	return out
}

// Procedure returns one procedure by name (or `proc:` id) with its Markdown body.
func (ix *Index) Procedure(name string) (Procedure, error) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "proc:")
	if p, ok := ix.procBy[name]; ok {
		return *p, nil
	}
	return Procedure{}, fmt.Errorf("%w: procedure %q", ErrNotFound, name)
}

// Inventory lists sites, hosts, containers and controls, optionally filtered.
// site matches the record's own site field or, for a site, its own id.
func (ix *Index) Inventory(kind, site string) ([]Entry, error) {
	if kind != "" && !slices.Contains([]string{"site", "host", "container", "control"}, kind) {
		return nil, fmt.Errorf("%w: kind must be site, host, container or control", ErrBadRequest)
	}
	out := []Entry{}
	for _, e := range ix.inventory {
		if (kind != "" && e.Kind != kind) || (site != "" && siteOf(e) != normSite(site)) {
			continue
		}
		out = append(out, e.Summary())
	}
	return out, nil
}

func normSite(s string) string {
	if s != "" && !strings.Contains(s, ":") {
		return "site:" + s
	}
	return s
}

func siteOf(e *Entry) string {
	if e.Kind == "site" {
		return e.ID
	}
	return e.Site
}

// Get returns any canon record by id.
func (ix *Index) Get(id string) (Entry, error) {
	e, err := ix.mustResolve(id)
	if err != nil {
		return Entry{}, err
	}
	return *e, nil
}

// Neighbour is one end of a graph edge, seen from the queried record.
type Neighbour struct {
	Rel      string `json:"rel"`
	Dir      string `json:"dir"` // "out": the record references it; "in": it references the record
	ID       string `json:"id"`
	Kind     string `json:"kind,omitempty"`
	Title    string `json:"title,omitempty"`
	Resolved bool   `json:"resolved"`
}

// Neighbours returns the records a record references and those referencing it.
// A reference to an id that is not in the index is kept with resolved=false.
func (ix *Index) Neighbours(id string) (string, []Neighbour, error) {
	e, err := ix.mustResolve(id)
	if err != nil {
		return "", nil, err
	}
	out := []Neighbour{}
	add := func(dir, other, rel string) {
		n := Neighbour{Rel: rel, Dir: dir, ID: other}
		if o, ok := ix.byID[other]; ok {
			n.Kind, n.Title, n.Resolved = o.Kind, o.Title, true
		}
		out = append(out, n)
	}
	for _, ed := range ix.out[e.ID] {
		add("out", ed.To, ed.Rel)
	}
	for _, ed := range ix.in[e.ID] {
		add("in", ed.From, ed.Rel)
	}
	return e.ID, out, nil
}

// Target describes what a canon query was asked about.
type Target struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Site  string `json:"site,omitempty"`
	Known bool   `json:"known"`
}

// RuleMatch is a rule that applies, with the approval it demands for the action
// and the controls that enforce it.
type RuleMatch struct {
	Rule     Entry    `json:"rule"`
	Approval string   `json:"approval,omitempty"`
	Controls []Entry  `json:"controls,omitempty"`
	Extents  []string `json:"enforcement_extents,omitempty"`
}

// Applicability is the answer to canon_applies.
type Applicability struct {
	Precedence string      `json:"canon_precedence,omitempty"`
	Target     Target      `json:"target"`
	Action     string      `json:"action,omitempty"`
	Rules      []RuleMatch `json:"rules"`
	Approval   string      `json:"approval,omitempty"` // strictest approval demanded, "" if none
}

var prefixKind = map[string]string{"ct": "container", "host": "host", "site": "site", "rule": "rule", "proc": "procedure", "ctl": "control"}

func (ix *Index) target(id string) (Target, error) {
	if e, ok := ix.Resolve(id); ok {
		return Target{ID: e.ID, Kind: e.Kind, Site: siteOf(e), Known: true}, nil
	}
	if p, _, ok := strings.Cut(id, ":"); ok {
		if k, ok := prefixKind[strings.ToLower(p)]; ok {
			return Target{ID: id, Kind: k}, nil // e.g. a container about to be created
		}
	}
	return Target{}, fmt.Errorf("%w: unknown target %q (use an id such as ct:9601, host:example-hypervisor, site:secondary-site)", ErrNotFound, id)
}

// Applies returns the rules governing action on target. An empty action
// matches every rule that selects the target's kind. A rule with no applies_to
// selector never applies.
func (ix *Index) Applies(targetID, action string) (Applicability, error) {
	if strings.TrimSpace(targetID) == "" {
		return Applicability{}, fmt.Errorf("%w: target is required", ErrBadRequest)
	}
	t, err := ix.target(targetID)
	if err != nil {
		return Applicability{}, err
	}
	res := Applicability{Precedence: ix.CanonPrecedence(), Target: t, Action: action, Rules: []RuleMatch{}}
	for _, r := range ix.rules {
		a := r.AppliesTo
		if a == nil ||
			(len(a.Kinds) > 0 && !slices.Contains(a.Kinds, t.Kind)) ||
			(a.Site != "" && a.Site != t.Site) ||
			(action != "" && len(a.Actions) > 0 && !slices.Contains(a.Actions, action)) {
			continue
		}
		m := RuleMatch{Rule: r.Summary(), Approval: r.Approval[action]}
		for _, c := range r.EnforcedBy {
			if ce, ok := ix.byID[c.Control]; ok {
				m.Controls = append(m.Controls, ce.Summary())
			}
			m.Extents = append(m.Extents, c.Extent)
		}
		if m.Approval == "operator" || (res.Approval == "" && m.Approval != "") {
			res.Approval = m.Approval
		}
		res.Rules = append(res.Rules, m)
	}
	return res, nil
}

// Change is the answer to canon_change: everything to honour before acting.
type Change struct {
	Applicability
	Procedures []Procedure `json:"procedures"`
	Controls   []Entry     `json:"controls"`
}

// Change returns the applicable rules plus the procedures covering the action
// (with their `requires` closure) and the union of enforcing controls.
func (ix *Index) Change(targetID, action string) (Change, error) {
	if strings.TrimSpace(action) == "" {
		return Change{}, fmt.Errorf("%w: action is required", ErrBadRequest)
	}
	ap, err := ix.Applies(targetID, action)
	if err != nil {
		return Change{}, err
	}
	ch := Change{Applicability: ap, Procedures: []Procedure{}, Controls: []Entry{}}
	seen := map[string]bool{}
	var visit func(p *Procedure)
	visit = func(p *Procedure) {
		if seen[p.Name] {
			return
		}
		seen[p.Name] = true
		ch.Procedures = append(ch.Procedures, p.Summary())
		for _, req := range p.Requires {
			if rp, ok := ix.procBy[strings.TrimPrefix(req, "proc:")]; ok {
				visit(rp)
			}
		}
	}
	for _, p := range ix.procs {
		if slices.Contains(p.Covers, action) {
			visit(p)
		}
	}
	cseen := map[string]bool{}
	for _, m := range ap.Rules {
		for _, c := range m.Controls {
			if !cseen[c.ID] {
				cseen[c.ID] = true
				ch.Controls = append(ch.Controls, c)
			}
		}
	}
	sort.Slice(ch.Controls, func(i, j int) bool { return ch.Controls[i].ID < ch.Controls[j].ID })
	return ch, nil
}
