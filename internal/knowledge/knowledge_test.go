package knowledge

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

const fixtures = "../../testdata/root"

func load(t *testing.T) *Index {
	t.Helper()
	ix, err := Load(fixtures)
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func TestLoadCountsAndWarnings(t *testing.T) {
	ix := load(t)
	// docs: decisions = intro + 2 sections, caveats = 2 (empty preamble dropped); the two absent docs only warn.
	want := Counts{Rules: 3, Procedures: 3, Entries: 5, DocsSections: 7}
	if got := ix.Counts(); got != want {
		t.Fatalf("counts = %+v, want %+v", got, want)
	}
	joined := strings.Join(ix.Warnings, "\n")
	for _, w := range []string{"BROKEN.yaml", "docs/coordination.md"} {
		if !strings.Contains(joined, w) {
			t.Errorf("expected a warning mentioning %s, got:\n%s", w, joined)
		}
	}
}

func TestLoadRejectsRootWithoutCanon(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil {
		t.Fatal("want error for root without canon/")
	}
}

func TestLoadFailsClosedWithoutRules(t *testing.T) {
	mk := func(rulesDir bool, ruleFile string) string {
		root := t.TempDir()
		_ = os.MkdirAll(root+"/canon/sites", 0o755)
		if rulesDir {
			_ = os.MkdirAll(root+"/canon/rules", 0o755)
		}
		if ruleFile != "" {
			_ = os.WriteFile(root+"/canon/rules/x.yaml", []byte(ruleFile), 0o644)
		}
		return root
	}
	for name, root := range map[string]string{
		"missing rules dir": mk(false, ""),
		"empty rules dir":   mk(true, ""),
		"only invalid":      mk(true, "id: [unclosed"),
	} {
		if _, err := Load(root); err == nil {
			t.Errorf("%s: Load must fail", name)
		}
	}
}

func TestFrontMatterWithNonStringKeysIsJSONSafe(t *testing.T) {
	meta, _, err := splitFrontMatter([]byte("---\ntitle: t\nnested:\n  1: one\n  true: yes\nlist:\n  - {2: two}\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(meta); err != nil {
		t.Fatalf("meta not JSON-safe: %v", err)
	}
	if meta["nested"].(map[string]any)["1"] != "one" {
		t.Errorf("nested = %v", meta["nested"])
	}
}

func TestProcedureMergesMetadataAndBody(t *testing.T) {
	p, err := load(t).Procedure("create-lxc")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Covers, []string{"container.create"}) || !strings.Contains(p.Body, "Step 1") {
		t.Fatalf("merge failed: covers=%v body=%q", p.Covers, p.Body)
	}
	if p.Title != "Create a new LXC container" || len(p.Sources) != 2 || p.Meta["prerequisites"] == nil {
		t.Fatalf("unexpected merged fields: %+v", p)
	}
}

func TestProcedureWithoutFrontMatterOrCanon(t *testing.T) {
	ix := load(t)
	p, _ := ix.Procedure("ip-allocation")
	if !strings.Contains(p.Body, "ipam-allocate-check.sh") || p.Title != "Allocate an IP" {
		t.Errorf("no-front-matter pattern: %+v", p)
	}
	o, err := ix.Procedure("orphan-only")
	if err != nil || o.Title != "orphan-only pattern" || o.ID != "proc:orphan-only" {
		t.Errorf("md-only pattern: %+v err=%v", o, err)
	}
	if _, err := ix.Procedure("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestListingsOmitBulk(t *testing.T) {
	ix := load(t)
	for _, p := range ix.Procedures() {
		if p.Body != "" || p.Notes != "" {
			t.Errorf("procedure list leaked body/notes for %s", p.Name)
		}
	}
	for _, r := range ix.Rules() {
		if r.Notes != "" {
			t.Errorf("rule list leaked notes for %s", r.ID)
		}
	}
	r, _ := ix.Rule("CANON-0001")
	if r.Notes == "" {
		t.Error("Rule(get) should include notes")
	}
}

func TestResolveForms(t *testing.T) {
	ix := load(t)
	for in, want := range map[string]string{
		"ct:9601": "ct:9601", "CT9601-example-service": "ct:9601", "ct-9601": "ct:9601", "ct9601": "ct:9601",
		"CANON-0001": "rule:CANON-0001", "rule:canon-0001": "rule:CANON-0001",
		"tier4-block": "ctl:tier4-block", "primary": "site:primary", "create-lxc": "proc:create-lxc",
	} {
		e, ok := ix.Resolve(in)
		if !ok || e.ID != want {
			t.Errorf("Resolve(%q) = %v,%v want %s", in, e, ok, want)
		}
	}
	if _, ok := ix.Resolve("ct:999"); ok {
		t.Error("ct:999 must not resolve")
	}
}

func TestInventoryFilter(t *testing.T) {
	ix := load(t)
	all, _ := ix.Inventory("", "")
	if len(all) != 5 {
		t.Fatalf("inventory = %d", len(all))
	}
	cts, _ := ix.Inventory("container", "")
	if len(cts) != 1 || cts[0].ID != "ct:9601" {
		t.Errorf("kind filter: %+v", cts)
	}
	bx, _ := ix.Inventory("", "primary")
	if len(bx) != 3 { // site:primary itself, host, container
		t.Errorf("site filter: %d", len(bx))
	}
	if _, err := ix.Inventory("rule", ""); !errors.Is(err, ErrBadRequest) {
		t.Errorf("bad kind: %v", err)
	}
}

func TestNeighbours(t *testing.T) {
	ix := load(t)
	_, ns, err := ix.Neighbours("ctl:tier4-block")
	if err != nil || len(ns) != 1 || ns[0].ID != "rule:CANON-0001" || ns[0].Dir != "in" || ns[0].Rel != "enforced_by" {
		t.Fatalf("control neighbours: %+v err=%v", ns, err)
	}
	_, ns, _ = ix.Neighbours("proc:create-lxc")
	got := map[string]bool{}
	for _, n := range ns {
		got[n.Dir+" "+n.Rel+" "+n.ID] = n.Resolved
	}
	if !got["out requires proc:ip-allocation"] || !got["out implements rule:CANON-0002"] {
		t.Errorf("procedure neighbours: %v", got)
	}
	_, ns, _ = ix.Neighbours("site:secondary-site")
	if len(ns) != 1 || ns[0].ID != "rule:CANON-0001" || ns[0].Rel != "scoped_to" {
		t.Errorf("site neighbours: %+v", ns)
	}
	if _, _, err := ix.Neighbours("ct:404"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want not found, got %v", err)
	}
}

func ruleIDs(a Applicability) []string {
	var ids []string
	for _, m := range a.Rules {
		ids = append(ids, m.Rule.ID)
	}
	return ids
}

func TestApplies(t *testing.T) {
	ix := load(t)
	a, err := ix.Applies("CT9601-example-service", "container.change")
	if err != nil {
		t.Fatal(err)
	}
	// Secondary-site rule is site-scoped and must NOT match a Primary container.
	if got := ruleIDs(a); !slices.Equal(got, []string{"rule:CANON-0002", "rule:CANON-0012"}) {
		t.Errorf("ct:9601 change: %v", got)
	}
	g, _ := ix.Applies("site:secondary-site", "container.change")
	if got := ruleIDs(g); !slices.Contains(got, "rule:CANON-0001") || g.Approval != "operator" {
		t.Errorf("secondary-site change: %v approval=%q", got, g.Approval)
	}
	if len(g.Rules[0].Controls) == 0 && g.Rules[0].Rule.ID == "rule:CANON-0001" {
		t.Error("controls should be resolved")
	}
	r, _ := ix.Applies("rule:CANON-0001", "rule.change")
	if got := ruleIDs(r); !slices.Equal(got, []string{"rule:CANON-0012"}) || r.Approval != "operator" {
		t.Errorf("rule.change: %v %q", got, r.Approval)
	}
	if n, _ := ix.Applies("ct:9601", "publish.public"); len(n.Rules) != 0 {
		t.Errorf("unexpected rules: %v", ruleIDs(n))
	}
	all, _ := ix.Applies("ct:9601", "")
	if len(all.Rules) != 2 {
		t.Errorf("empty action should list all kind-matching rules, got %v", ruleIDs(all))
	}
}

func TestAppliesUnknownAndNewTargets(t *testing.T) {
	ix := load(t)
	n, err := ix.Applies("ct:9668", "container.create")
	if err != nil || n.Target.Known || n.Target.Kind != "container" || len(n.Rules) != 2 {
		t.Errorf("new container: %+v err=%v", n, err)
	}
	if _, err := ix.Applies("bogus", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	if _, err := ix.Applies("", "x"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("empty: %v", err)
	}
}

func TestChangeIncludesProcedureClosure(t *testing.T) {
	ch, err := load(t).Change("ct:9668", "container.create")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range ch.Procedures {
		names = append(names, p.Name)
	}
	if !slices.Equal(names, []string{"create-lxc", "ip-allocation"}) {
		t.Errorf("procedures = %v", names)
	}
	if _, err := load(t).Change("ct:9668", ""); !errors.Is(err, ErrBadRequest) {
		t.Errorf("action required: %v", err)
	}
}

func TestSplitSectionsFencesAndDuplicates(t *testing.T) {
	ix := load(t)
	var ids []string
	for _, s := range ix.sections {
		ids = append(ids, s.ID)
	}
	for _, want := range []string{"docs/decisions.md#2026-12-06-technology-stack", "caveats.md#arping-missing-on-openwrt", "caveats.md#arping-missing-on-openwrt-2"} {
		if !slices.Contains(ids, want) {
			t.Errorf("missing section %s in %v", want, ids)
		}
	}
	for _, s := range ix.sections {
		if strings.HasPrefix(s.Heading, "not a heading") {
			t.Error("fenced line split into a section")
		}
	}
}

func TestSearch(t *testing.T) {
	ix := load(t)
	hits, err := ix.Search("ipam", "", 10)
	if err != nil || len(hits) != 2 {
		t.Fatalf("hits=%v err=%v", hits, err)
	}
	if kinds := []string{hits[0].Kind, hits[1].Kind}; !slices.Contains(kinds, "doc") || !slices.Contains(kinds, "procedure") {
		t.Errorf("want one doc and one procedure, got %v", kinds)
	}
	h, _ := ix.Search("snapshot", "rule", 10)
	if len(h) != 1 || h[0].ID != "rule:CANON-0002" {
		t.Errorf("kind=rule: %+v", h)
	}
	h, _ = ix.Search("tier4", "inventory", 10)
	if len(h) != 1 || h[0].ID != "ctl:tier4-block" {
		t.Errorf("kind=inventory: %+v", h)
	}
	h, _ = ix.Search("go strangler", "doc", 10)
	if len(h) == 0 || !strings.Contains(h[0].Snippet, "Go is the default") {
		t.Errorf("snippet: %+v", h)
	}
	h, _ = ix.Search("arping", "", 1)
	if len(h) != 1 {
		t.Errorf("limit: %d", len(h))
	}
	if _, err := ix.Search("  ", "", 5); !errors.Is(err, ErrBadRequest) {
		t.Errorf("empty q: %v", err)
	}
	if _, err := ix.Search("x", "bogus", 5); !errors.Is(err, ErrBadRequest) {
		t.Errorf("bad kind: %v", err)
	}
}

// TestRealRoot is the smoke test against actual operations files: set
// KNOWLEDGE_SMOKE_ROOT to an exported checkout. Skipped otherwise.
func TestRealRoot(t *testing.T) {
	root := os.Getenv("KNOWLEDGE_SMOKE_ROOT")
	if root == "" {
		t.Skip("KNOWLEDGE_SMOKE_ROOT not set")
	}
	ix, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	c := ix.Counts()
	t.Logf("counts=%+v warnings=%v", c, ix.Warnings)
	if c.Rules < 18 || c.Procedures < 11 || c.Entries < 40 || c.DocsSections < 100 {
		t.Errorf("suspiciously small index: %+v", c)
	}
	p, err := ix.Procedure("create-lxc")
	if err != nil || len(p.Sources) != 2 || !strings.Contains(p.Body, "Steps") || !slices.Contains(p.Covers, "container.create") {
		t.Errorf("create-lxc merge: err=%v sources=%v covers=%v", err, p.Sources, p.Covers)
	}
	r, err := ix.Rule("CANON-0012")
	if err != nil || r.Approval["rule.change"] != "operator" {
		t.Errorf("CANON-0012: %+v %v", r, err)
	}
	a, err := ix.Applies("CT9601-example-service", "container.delete")
	if err != nil || len(a.Rules) == 0 {
		t.Errorf("applies ct:9601 delete: %+v %v", a, err)
	}
	ch, err := ix.Change("ct:9668", "container.create")
	if err != nil || len(ch.Procedures) == 0 {
		t.Errorf("change ct:9668 create: %+v %v", ch, err)
	}
	if h, _ := ix.Search("credential-guard", "", 5); len(h) == 0 {
		t.Error("search credential-guard: no hits")
	}
}
