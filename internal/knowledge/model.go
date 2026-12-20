// Package knowledge loads a KNOWLEDGE_ROOT checkout (canon records, procedure
// patterns, docs) into an immutable in-memory Index and answers queries on it.
package knowledge

import (
	"errors"
	"time"
)

// Sentinel errors; the HTTP layer maps them to 404 and 400.
var (
	ErrNotFound   = errors.New("not found")
	ErrBadRequest = errors.New("bad request")
)

// Enforcement links a rule to a control that enforces it.
type Enforcement struct {
	Control string `yaml:"control" json:"control"`
	Extent  string `yaml:"extent" json:"extent,omitempty"`
}

// AppliesTo selects the targets and actions a rule governs.
type AppliesTo struct {
	Kinds   []string `yaml:"kinds" json:"kinds,omitempty"`
	Site    string   `yaml:"site" json:"site,omitempty"`
	Actions []string `yaml:"actions" json:"actions,omitempty"`
}

// Entry is one canon/v1 record: a rule, procedure, site, host, container or control.
type Entry struct {
	BoundHash  string            `yaml:"bound_hash" json:"-"`
	SourcePath string            `yaml:"-" json:"-"`
	SourceHash string            `yaml:"-" json:"-"`
	Names      []string          `yaml:"-" json:"-"`
	Groups     []string          `yaml:"-" json:"-"`
	Address    string            `yaml:"-" json:"-"`
	RuleText   string            `json:"rule_text,omitempty" yaml:"-"`
	ID         string            `yaml:"id" json:"id"`
	Kind       string            `yaml:"kind" json:"kind"`
	Title      string            `yaml:"title" json:"title,omitempty"`
	Owner      string            `yaml:"owner" json:"owner,omitempty"`
	Status     string            `yaml:"status" json:"status,omitempty"`
	Purpose    string            `yaml:"purpose" json:"purpose,omitempty"`
	Why        string            `yaml:"why" json:"why,omitempty"`
	Area       string            `yaml:"area" json:"area,omitempty"`
	Site       string            `yaml:"site" json:"site,omitempty"`
	Mechanism  string            `yaml:"mechanism" json:"mechanism,omitempty"`
	Source     string            `yaml:"source" json:"source,omitempty"`
	AppliesTo  *AppliesTo        `yaml:"applies_to" json:"applies_to,omitempty"`
	Approval   map[string]string `yaml:"approval" json:"approval,omitempty"`
	EnforcedBy []Enforcement     `yaml:"enforced_by" json:"enforced_by,omitempty"`
	Covers     []string          `yaml:"covers" json:"covers,omitempty"`
	Requires   []string          `yaml:"requires" json:"requires,omitempty"`
	Implements []string          `yaml:"implements" json:"implements,omitempty"`
	Notes      string            `yaml:"notes" json:"notes,omitempty"`
	Path       string            `yaml:"-" json:"path,omitempty"`
}

// Summary returns a copy without notes or the full rule text.
func (e Entry) Summary() Entry {
	e.Notes = ""
	e.RuleText = ""
	return e
}

// Procedure merges canon/procedures/<name>.yaml (metadata) with
// services/policy/patterns/<name>.md (front matter + Markdown body).
type Procedure struct {
	Entry
	Name    string         `json:"name"`
	Sources []string       `json:"sources"`
	Meta    map[string]any `json:"pattern_meta,omitempty"`
	Body    string         `json:"body,omitempty"`
}

// Summary returns a copy without Body and Notes, for listings.
func (p Procedure) Summary() Procedure {
	p.Body = ""
	p.Notes = ""
	return p
}

// Section is one `## ` section of a Markdown doc.
type Section struct {
	ID      string `json:"id"`
	Doc     string `json:"doc"`
	Heading string `json:"heading"`
	Body    string `json:"body"`
}

// Edge is a directed reference between two records.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Rel  string `json:"rel"`
}

// Index is the immutable result of one load.
type Index struct {
	LoadedFrom            string
	BundleCommit          string
	BundleDigest          string
	canonDocs             map[string]canonDocument
	revisionTime          *time.Time
	definedRules          *int
	declared              map[string]*Entry
	declaredFromInventory map[string]bool
	lxcAliases            map[string]string
	legacyHost            string
	lxcs                  []lxcDoc
	LoadedAt              time.Time
	Warnings              []string

	rules     []*Entry
	procs     []*Procedure
	inventory []*Entry
	sections  []*Section

	byID         map[string]*Entry // every canon record, keyed by id
	byLow        map[string]*Entry // lower-cased id and bare-name lookups
	procBy       map[string]*Procedure
	out          map[string][]Edge
	in           map[string][]Edge
	search       []searchDoc
	legacySearch []searchDoc
	patternFiles map[string]legacyFile
	docFiles     map[string]legacyFile
}

// Counts are the figures reported by /healthz.
type Counts struct {
	Rules        int `json:"rules"`
	Procedures   int `json:"procedures"`
	Entries      int `json:"entries"`
	DocsSections int `json:"docs_sections"`
}

// Counts reports how much the index holds.
func (ix *Index) Counts() Counts {
	return Counts{len(ix.rules), len(ix.procs), len(ix.inventory), len(ix.sections)}
}
