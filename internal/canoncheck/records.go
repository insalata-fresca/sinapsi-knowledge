package canoncheck

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

type recordKind struct {
	kind, prefix, keys string
	existing, title    bool
}

var kinds = map[string]recordKind{
	"sites":      {"site", "site", "title purpose", true, false},
	"hosts":      {"host", "host", "purpose", true, false},
	"containers": {"container", "ct", "purpose kind_of_service", true, false},
	"rules":      {"rule", "rule", "title applies_to enforced_by why approval bound_hash area", false, true},
	"procedures": {"procedure", "proc", "title covers requires implements evidence bound_hash", false, true},
	"controls":   {"control", "ctl", "title mechanism source", false, true},
}

const commonKeys = "schema id kind owner status since notes"
const derivedKeys = "basis title ctid names address groups runs_on located_at source_hash binding exists"
const actions = "container.create container.change container.delete address.allocate publish.public rule.change"

var (
	slugKey = regexp.MustCompile("^[a-z0-9][a-z0-9-]*$")
	ctidKey = regexp.MustCompile("^[1-9][0-9]*$")
	ruleKey = regexp.MustCompile("^CANON-[0-9]{4}$")
	hex64   = regexp.MustCompile("^[0-9a-f]{64}$")
	date    = regexp.MustCompile("^[0-9]{4}-[0-9]{2}-[0-9]{2}$")
	area    = regexp.MustCompile("^(all|P(0[1-9]|[12][0-9]|3[01]))$")
)

func contains(words, value string) bool { return slices.Contains(strings.Fields(words), value) }

func (c *checker) readRecord(file, dir string) {
	m := c.yaml(file)
	if m == nil {
		return
	}
	if dir == "services" || dir == "network" {
		c.records = append(c.records, record{file: file, kind: dir, fields: m})
		return
	}
	spec, ok := kinds[dir]
	if !ok {
		c.fail("file-location", file, "", "unrecognized canon record directory")
		return
	}
	id := scalar(m, "id")
	key, prefixOK := strings.CutPrefix(id, spec.prefix+":")
	pattern := slugKey
	switch spec.kind {
	case "container":
		pattern = ctidKey
	case "rule":
		pattern = ruleKey
	}
	if !prefixOK || !pattern.MatchString(key) {
		c.fail("schema", file, id, "expected a valid %s:<key> id", spec.prefix)
		return
	}
	if spec.existing {
		if c.entries[id] != spec.kind {
			c.fail("undeclared-existence", file, id, "record must describe an entry in the inventory")
		}
	} else if c.entries[id] != "" {
		c.fail("duplicate-id", file, id, "duplicate canon record")
	} else {
		c.entries[id] = spec.kind
	}
	base := key
	if spec.kind == "container" {
		base = "ct-" + key
	}
	if path.Base(file) != base+".yaml" {
		c.fail("file-location", file, id, "expected filename %s.yaml", base)
	}
	if scalar(m, "schema") != "canon/v1" || scalar(m, "kind") != spec.kind {
		c.fail("schema", file, id, "expected schema canon/v1 and kind %s", spec.kind)
	}
	if spec.title && strings.TrimSpace(scalar(m, "title")) == "" {
		c.fail("schema", file, id, "title is required")
	}
	for _, key := range slices.Sorted(maps.Keys(m)) {
		if contains(commonKeys, key) || contains(spec.keys, key) {
			continue
		}
		code := "schema"
		if contains(derivedKeys, key) {
			code = "derived-by-hand"
		}
		c.fail(code, file, id, "field %q is forbidden on %s records", key, spec.kind)
	}
	c.records = append(c.records, record{file, spec.kind, id, key, m})
}

func (c *checker) validateFields(r record) {
	fail := func(format string, args ...any) { c.fail("schema", r.file, r.id, format, args...) }
	link := func(field, id, kind string) {
		if c.entries[id] != kind {
			c.fail("unresolved-link", r.file, r.id, "%s references %q, expected a declared %s", field, id, kind)
		}
	}
	if r.kind == "services" || r.kind == "network" {
		c.validateReferences(r, r.fields)
		return
	}
	for _, key := range []string{"owner", "notes", "purpose", "title", "why", "mechanism", "source", "status", "kind_of_service", "area", "since", "bound_hash"} {
		if r.fields[key] == nil {
			continue
		}
		value, ok := r.fields[key].(string)
		if !ok {
			fail("%q must be a scalar", key)
			continue
		}
		valid := true
		switch key {
		case "status":
			valid = contains("active retiring retired", value)
		case "kind_of_service":
			valid = contains("platform application", value)
		case "area":
			valid = area.MatchString(value)
		case "since":
			valid = date.MatchString(value)
		case "bound_hash":
			valid = hex64.MatchString(value)
		}
		if !valid {
			fail("%q has an invalid value", key)
		}
	}
	switch r.kind {
	case "rule":
		if node := r.fields["applies_to"]; node != nil {
			if m, ok := node.(fields); ok {
				for _, key := range slices.Sorted(maps.Keys(m)) {
					if !contains("site kinds actions", key) {
						fail("unknown applies_to field %q", key)
					}
				}
				if site := m["site"]; site != nil {
					link("applies_to.site", scalar(m, "site"), "site")
				}
				for _, kind := range stringList(m, "kinds", fail) {
					if !contains("site host container rule procedure control", kind) {
						fail("unknown selector kind %q", kind)
					}
				}
				for _, action := range stringList(m, "actions", fail) {
					if !contains(actions, action) {
						fail("unknown selector action %q", action)
					}
				}
			} else {
				fail("applies_to must be a mapping")
			}
		}
		if node := r.fields["approval"]; node != nil {
			if m, ok := node.(fields); ok {
				for _, key := range slices.Sorted(maps.Keys(m)) {
					if !contains(actions, key) || scalar(m, key) == "" {
						fail("approval.%s must name an approver for a known action", key)
					}
				}
			} else {
				fail("approval must be a mapping")
			}
		}
		if node := r.fields["enforced_by"]; node != nil {
			list, ok := node.([]any)
			if !ok {
				fail("enforced_by must be a list of mappings")
			}
			for _, item := range list {
				m, _ := item.(fields)
				if len(m) != 2 || !contains("full partial", scalar(m, "extent")) {
					fail("each enforced_by entry must specify control and an extent of full or partial")
					continue
				}
				link("enforced_by", scalar(m, "control"), "control")
			}
		}
	case "procedure":
		_ = stringList(r.fields, "evidence", fail)
		for _, action := range stringList(r.fields, "covers", fail) {
			if !contains(actions, action) {
				fail("covers references unknown action %q", action)
			}
		}
		for _, id := range stringList(r.fields, "requires", fail) {
			link("requires", id, "procedure")
		}
		for _, id := range stringList(r.fields, "implements", fail) {
			link("implements", id, "rule")
		}
	}
}

func stringList(m fields, key string, fail func(string, ...any)) []string {
	if m[key] == nil {
		return nil
	}
	if list, ok := m[key].([]any); ok {
		out := make([]string, 0, len(list))
		for _, item := range list {
			value, ok := item.(string)
			if !ok {
				fail("%q must be a list of strings", key)
				return nil
			}
			out = append(out, value)
		}
		return out
	}
	fail("%q must be a list of strings", key)
	return nil
}

// Services and network have no canon/v1 vocabulary in the reference. Check
// explicit references to its existing entries without assigning new kinds.
func (c *checker) validateReferences(r record, value any) {
	switch v := value.(type) {
	case fields:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if key != "id" {
				c.validateReferences(r, v[key])
			}
		}
	case []any:
		for _, item := range v {
			c.validateReferences(r, item)
		}
	case string:
		prefix, key, ok := strings.Cut(v, ":")
		if ok && contains("rule proc ctl site host ct", prefix) &&
			(slugKey.MatchString(key) || ruleKey.MatchString(key)) && c.entries[v] == "" {
			c.fail("unresolved-link", r.file, r.id, "reference %q has no declared entry", v)
		}
	}
}
