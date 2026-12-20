package knowledge

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

const noLiveObservation = "This service serves a static snapshot without bus observations."

type CanonEnvelope struct {
	Answer        any            `json:"answer"`
	NoAnswer      any            `json:"no_answer"`
	Basis         map[string]any `json:"basis"`
	Freshness     map[string]any `json:"revision_freshness"`
	Observations  []any          `json:"observations"`
	Transport     map[string]any `json:"transport"`
	EvaluatedAt   time.Time      `json:"evaluated_at"`
	Coverage      string         `json:"coverage"`
	CoverageRules any            `json:"coverage_rules"`
}

func (ix *Index) canonEnvelope(answer, noAnswer any) CanonEnvelope {
	var revision any
	if ix.BundleCommit != "" {
		revision = ix.BundleCommit
	}
	basis := map[string]any{"revision": revision, "revision_time": ix.revisionTime, "schema": "canon/v1", "built_at": ix.LoadedAt, "later_load_refused": nil}
	if ix.BundleDigest != "" {
		basis["bundle"] = map[string]any{"digest": ix.BundleDigest}
	}
	recorded, procedures := 0, 0
	for _, e := range ix.declared {
		if e.Kind == "rule" && (ix.definedRules == nil || e.SourceHash != "") {
			recorded++
		}
		if e.Kind == "procedure" {
			procedures++
		}
	}
	coverage := fmt.Sprintf("round 1: rules not counted, the rule file of this revision could not be read; %d procedures, containers only", procedures)
	complete := ix.definedRules != nil && recorded == *ix.definedRules
	if ix.definedRules != nil {
		coverage = fmt.Sprintf("round 1: %d of %d rules, %d procedures, containers only", recorded, *ix.definedRules, procedures)
	}
	return CanonEnvelope{
		Answer: answer, NoAnswer: noAnswer, Basis: basis, EvaluatedAt: time.Now().UTC(),
		Freshness: map[string]any{"state": "unknown", "head_uncertain": true, "newer_head_known": false,
			"head": nil, "head_seen_at": nil, "head_age_s": nil, "head_max_age_s": nil, "reasons": []string{noLiveObservation}},
		Observations:  []any{},
		Transport:     map[string]any{"bus": "disabled", "reason": noLiveObservation, "last_contact_at": nil, "replay_complete": false},
		Coverage:      coverage,
		CoverageRules: map[string]any{"recorded": recorded, "defined": ix.definedRules, "complete": complete},
	}
}

func (ix *Index) canonMissing(reason, subject string) CanonEnvelope {
	return ix.canonEnvelope(nil, map[string]any{
		"reason": reason, "missing": []string{subject}, "options": []string{"canon_exists to list what is declared"},
	})
}

func addObservedState(item map[string]any, kind string) {
	if kind != "container" {
		return
	}
	item["observed_existence"] = map[string]any{"state": "unknown", "reason": noLiveObservation}
	item["observed_power"] = map[string]any{
		"state": "unknown", "reason": noLiveObservation, "since": nil, "seen_stopped_from": nil,
		"uptime_s": nil, "observed_at": nil, "age_s": nil, "down_past_limit": nil,
		"limit_s": nil, "limit_note": nil, "down_reason": "power is unknown",
	}
}

func (ix *Index) CanonExists(kind, site, id string) CanonEnvelope {
	key := documentID(id)
	if key != "" {
		if _, ok := ix.canonDocs[key]; !ok {
			return ix.canonMissing("not in this bundle", key)
		}
	} else if id != "" && ix.declared[id] == nil {
		return ix.canonMissing("no declared entry '"+id+"'", id)
	}
	entries := []map[string]any{}
	for _, doc := range ix.canonDocs {
		if (id == "" || key == doc.ID) && (kind == "" || kind == doc.Kind) && site == "" {
			entries = append(entries, map[string]any{"id": doc.ID, "kind": doc.Kind, "declared": true})
		}
	}
	for _, e := range ix.declared {
		if (id != "" && e.ID != id) || (kind != "" && e.Kind != kind) || (site != "" && siteOf(e) != site) {
			continue
		}
		item := map[string]any{"id": e.ID, "kind": e.Kind, "title": optionalString(e.Title), "status": optionalString(e.Status), "declared": true}
		addObservedState(item, e.Kind)
		entries = append(entries, item)
	}
	slices.SortFunc(entries, func(a, b map[string]any) int { return cmp.Compare(a["id"].(string), b["id"].(string)) })
	return ix.canonEnvelope(map[string]any{"entries": entries, "count": len(entries)}, nil)
}

func (ix *Index) CanonEntry(id string) CanonEnvelope {
	if key := documentID(id); key != "" {
		if doc, ok := ix.canonDocs[key]; ok {
			return ix.canonEnvelope(doc, nil)
		}
		return ix.canonMissing("not in this bundle", key)
	}
	e := ix.declared[id]
	if e == nil {
		return ix.canonMissing("no declared entry '"+id+"'", id)
	}
	linkJSON := func(edges []Edge) []map[string]any {
		out := make([]map[string]any, 0, len(edges))
		for _, edge := range edges {
			if edge.Rel == "scoped_to" || ix.declared[edge.From] == nil || ix.declared[edge.To] == nil {
				continue
			}
			var extent any
			if edge.Rel == "enforced_by" {
				for _, control := range ix.declared[edge.From].EnforcedBy {
					if control.Control == edge.To {
						extent = control.Extent
						break
					}
				}
			}
			out = append(out, map[string]any{"from": edge.From, "kind": edge.Rel, "to": edge.To, "extent": extent})
		}
		return out
	}
	var binding, confirmed any
	if e.Kind == "rule" || e.Kind == "procedure" {
		binding, confirmed = e.binding()
	}
	item := map[string]any{
		"id": e.ID, "kind": e.Kind, "title": optionalString(e.Title), "owner": optionalString(e.Owner), "status": optionalString(e.Status), "purpose": optionalString(e.Purpose),
		"names": append([]string{}, e.Names...), "groups": append([]string{}, e.Groups...), "address": optionalString(e.Address),
		"binding": binding, "confirmed": confirmed, "basis": []any{}, "diagnostics": []string{},
	}
	basis := []map[string]any{}
	addBasis := func(file string) {
		basis = append(basis, map[string]any{"file": file, "commit": optionalString(ix.BundleCommit)})
	}
	if ix.declaredFromInventory[id] {
		addBasis(inventoryPath)
	}
	if e.Path != "" {
		addBasis(e.Path)
	}
	if e.SourcePath != "" && e.SourcePath != e.Path {
		addBasis(e.SourcePath)
	}
	item["basis"] = basis
	out, in := linkJSON(ix.out[id]), linkJSON(ix.in[id])
	addOut := func(kind, target string) {
		out = append(out, map[string]any{"from": id, "kind": kind, "to": target, "extent": nil})
	}
	switch e.Kind {
	case "procedure":
		for _, action := range e.Covers {
			addOut("covers", "action:"+action)
		}
	case "container":
		if ix.legacyHost != "" {
			addOut("runs_on", ix.legacyHost)
		}
	case "host":
		if e.Site != "" {
			addOut("located_at", e.Site)
		}
	}
	for _, other := range ix.declared {
		var kind string
		switch {
		case e.Kind == "host" && e.ID == ix.legacyHost && other.Kind == "container":
			kind = "runs_on"
		case e.Kind == "site" && other.Kind == "host" && other.Site == e.ID:
			kind = "located_at"
		}
		if kind != "" {
			in = append(in, map[string]any{"from": other.ID, "kind": kind, "to": id, "extent": nil})
		}
	}
	slices.SortFunc(in, func(a, b map[string]any) int { return cmp.Compare(a["from"].(string), b["from"].(string)) })
	item["links_out"], item["links_in"] = out, in
	if e.Kind == "rule" {
		item["area"] = e.Area
	}
	diagnostics := []string{}
	for _, d := range e.diagnostics() {
		diagnostics = append(diagnostics, "Diagnostic "+d.kind+" ["+e.ID+"]: "+d.message)
	}
	item["diagnostics"] = diagnostics
	addObservedState(item, e.Kind)
	return ix.canonEnvelope(item, nil)
}

type canonDiagnostic struct{ kind, message, source string }

func (e Entry) diagnostics() []canonDiagnostic {
	out := []canonDiagnostic{}
	missing := []string{}
	if e.Path == "" || strings.HasSuffix(e.Path, ".md") {
		missing = append(missing, "hand record")
	} else {
		if e.Owner == "" {
			missing = append(missing, "owner")
		}
		if e.Kind == "container" && e.Purpose == "" {
			missing = append(missing, "purpose")
		}
		if e.Kind == "rule" && e.AppliesTo == nil {
			missing = append(missing, "applies_to")
		}
	}
	if len(missing) > 0 {
		out = append(out, canonDiagnostic{"incomplete-record", "missing: " + strings.Join(missing, ", "), ""})
	}
	if e.SourceHash != "" && e.BoundHash != e.SourceHash {
		message, _ := e.binding()
		out = append(out, canonDiagnostic{"binding-stale", message, ""})
	}
	if len(e.Groups) > 1 {
		out = append(out, canonDiagnostic{"membership-conflict", "container appears in " + strings.Join(e.Groups, " and "), inventoryPath})
	}
	return out
}

func (ix *Index) CanonDifferences(kind string) CanonEnvelope {
	differences := []map[string]any{}
	for _, e := range ix.declared {
		for _, d := range e.diagnostics() {
			if kind != "" && kind != d.kind {
				continue
			}
			differences = append(differences, map[string]any{
				"key": d.kind + ":" + e.ID, "kind": d.kind, "raised_against": e.ID,
				"checks": nil, "message": d.message, "history": "unavailable",
				"evidence": map[string]any{"source": optionalString(d.source), "revision": optionalString(ix.BundleCommit), "observed_at": nil},
			})
		}
	}
	slices.SortFunc(differences, func(a, b map[string]any) int { return cmp.Compare(a["key"].(string), b["key"].(string)) })
	return ix.canonEnvelope(map[string]any{"history": "unavailable", "comparison": noLiveObservation,
		"report_state": "unknown", "differences": differences}, nil)
}

func (e Entry) binding() (string, bool) {
	switch {
	case e.BoundHash == "":
		return "unbound: never approved, metadata not confirmed", false
	case e.SourceHash == e.BoundHash:
		return "confirmed", true
	default:
		return "stale: the source changed since approval, metadata not confirmed", false
	}
}

// CanonAction adds the legacy answer while preserving the v1 result fields.
func (ix *Index) CanonAction(target, action string, change bool) CanonEnvelope {
	if !slices.Contains([]string{"container.create", "container.change", "container.delete", "address.allocate", "publish.public", "rule.change"}, action) {
		return ix.canonMissing("'"+action+"' is not an action of round 1", action)
	}
	e := ix.declared[target]
	if e == nil {
		return ix.canonMissing("no declared entry '"+target+"'", target)
	}
	rules, parts := []map[string]any{}, []map[string]string{}
	approvers, checks := []map[string]string{}, []map[string]string{}
	gaps := []string{}
	for _, rule := range ix.rules {
		selects := rule.AppliesTo
		if selects == nil || !slices.Contains(selects.Kinds, e.Kind) || !slices.Contains(selects.Actions, action) ||
			(selects.Site != "" && selects.Site != siteOf(e)) {
			continue
		}
		binding, confirmed := rule.binding()
		approver := rule.Approval[action]
		rules = append(rules, map[string]any{"id": rule.ID, "title": rule.Title, "confirmed": confirmed, "binding": binding,
			"approver": optionalString(approver), "why": optionalString(rule.Why), "area": optionalString(rule.Area)})
		if approver != "" {
			approvers = append(approvers, map[string]string{"rule": rule.ID, "approver": approver})
		}
		if len(rule.EnforcedBy) == 0 {
			gaps = append(gaps, rule.ID+": no control enforces it")
		}
		for _, control := range rule.EnforcedBy {
			checks = append(checks, map[string]string{"rule": rule.ID, "control": control.Control, "extent": control.Extent})
			if control.Extent == "partial" {
				gaps = append(gaps, rule.ID+": "+control.Control+" enforces it only partially")
			}
		}
		if !confirmed {
			gaps = append(gaps, rule.ID+": not confirmed (approval binding "+binding+")")
		}
	}
	answer := map[string]any{"target": target, "action": action, "rules": rules}
	if len(rules) == 0 {
		parts = append(parts, map[string]string{"part": "rules", "no_answer": "no rule record applies to this target and action in round 1"})
	}
	if change {
		procedures := []map[string]any{}
		for _, p := range ix.procs {
			if ix.declared[p.ID] != nil && slices.Contains(p.Covers, action) {
				binding, confirmed := p.binding()
				procedures = append(procedures, map[string]any{"id": p.ID, "title": p.Title, "confirmed": confirmed,
					"binding": binding, "requires": append([]string{}, p.Requires...)})
			}
		}
		if len(procedures) == 0 {
			parts = append(parts, map[string]string{"part": "procedure", "no_answer": "no procedure covers this action in round 1"})
		}
		answer["procedures"], answer["approvers"], answer["checked_by"], answer["known_gaps"] = procedures, approvers, checks, gaps
	}
	if len(parts) > 0 {
		answer["parts_without_answer"] = parts
	}
	return ix.canonEnvelope(answer, nil)
}

func optionalString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
