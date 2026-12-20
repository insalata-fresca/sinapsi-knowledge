// Package canoncheck validates the declared canon of one checkout.
package canoncheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/source"
)

const (
	maxCompileBytes = 16 << 20
	inventoryFile   = "playbooks/inventory.yml"
	rulesFile       = "canon/rules-text.md"
	patternsDir     = "services/policy/patterns"
)

type Problem struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	File     string `json:"file,omitempty"`
	ID       string `json:"id,omitempty"`
	Message  string `json:"message"`
}

type Result struct {
	Commit   string    `json:"commit"`
	Invalid  int       `json:"invalid"`
	Stale    int       `json:"stale"`
	Problems []Problem `json:"problems"`
}

type record struct {
	file, kind, id, key string
	fields              fields
}

type checker struct {
	root         string
	bytes, nodes int
	result       Result
	entries      map[string]string
	records      []record
}

func Validate(root, commit string) Result {
	c := checker{root: root, bytes: maxCompileBytes, nodes: 1_000_000,
		result: Result{Commit: commit, Problems: []Problem{}}, entries: make(map[string]string)}
	if err := source.CheckRoot(root); err != nil {
		c.fail("input-path", "(root)", "", "%v", err)
		return c.result
	}
	c.inventory(c.yaml(inventoryFile))
	c.readRecords()
	c.bind()
	for _, r := range c.records {
		c.validateFields(r)
	}
	return c.result
}

func Run(args []string, out io.Writer) int {
	commit, asJSON := "unknown", false
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		valid := true
		for i := 1; i < len(args) && valid; i++ {
			switch args[i] {
			case "--commit":
				valid = i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-")
				if valid {
					i++
					commit = args[i]
				}
			case "--json":
				asJSON = true
			default:
				valid = false
			}
		}
		if valid {
			result := Validate(args[0], commit)
			if asJSON {
				_ = json.NewEncoder(out).Encode(result)
			} else {
				fmt.Fprintf(out, "revision %s: %d Invalid, %d Stale\n", commit, result.Invalid, result.Stale)
				for _, p := range result.Problems {
					fmt.Fprintf(out, "  %s %s %s %s: %s\n", p.Severity, p.Code, p.File, p.ID, p.Message)
				}
			}
			if result.Invalid+result.Stale != 0 {
				return 1
			}
			return 0
		}
	}
	fmt.Fprintln(out, "usage: sinapsi-knowledge validate <dir> [--commit <sha>] [--json]")
	return 2
}

func (c *checker) fail(code, file, id, format string, args ...any) {
	c.result.Invalid++
	c.result.Problems = append(c.result.Problems, Problem{"Invalid", code, file, id, fmt.Sprintf(format, args...)})
}

func (c *checker) read(file string) ([]byte, error) {
	if c.bytes <= 0 {
		return nil, fmt.Errorf("%w: compile budget of %d bytes exhausted", source.ErrLimit, maxCompileBytes)
	}
	data, err := source.Read(c.root, file, min(c.bytes, source.MaxFileBytes))
	if err == nil {
		c.bytes -= len(data)
	} else if errors.Is(err, source.ErrLimit) && c.bytes < source.MaxFileBytes {
		c.bytes = 0
	}
	return data, err
}

func (c *checker) readProblem(file, id string, err error) {
	code := "input-path"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code = "source-missing"
	case errors.Is(err, source.ErrLimit):
		code = "input-limit"
	}
	c.fail(code, file, id, "%v", err)
}

func (c *checker) yaml(file string) fields {
	raw, err := c.read(file)
	if err != nil {
		c.readProblem(file, "", err)
		return nil
	}
	m, err := parseYAML(raw, &c.nodes)
	if err != nil {
		c.fail("yaml", file, "", "%v", err)
	}
	return m
}

// list checks each component before listing the final directory. A missing
// optional directory contains no records.
func (c *checker) list(dir string, entriesLeft *int) []os.DirEntry {
	parts := strings.Split(dir, "/")
	for i := 1; i <= len(parts); i++ {
		name := filepath.Join(c.root, filepath.Join(parts[:i]...))
		st, err := os.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			c.readProblem(dir, "", err)
			return nil
		}
		if !st.IsDir() {
			c.fail("input-path", dir, "", "%s must be a directory without symbolic links", strings.Join(parts[:i], "/"))
			return nil
		}
	}
	if *entriesLeft < 0 {
		return nil
	}
	f, err := os.Open(filepath.Join(c.root, dir))
	if err != nil {
		c.readProblem(dir, "", err)
		return nil
	}
	defer f.Close()
	entries, err := f.ReadDir(*entriesLeft + 1)
	if err != nil && err != io.EOF {
		c.readProblem(dir, "", err)
		return nil
	}
	*entriesLeft -= len(entries)
	if *entriesLeft < 0 {
		c.fail("input-limit", dir, "", "source tree exceeds 2000 entries")
		return nil
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries
}

func (c *checker) readRecords() {
	left := 2000
	for _, top := range c.list("canon", &left) {
		name := "canon/" + top.Name()
		if !top.IsDir() {
			if c.checkRecordPath(name, top) {
				c.fail("file-location", name, "", "records must be under a kind directory in canon/")
			}
			continue
		}
		for _, child := range c.list(name, &left) {
			file := name + "/" + child.Name()
			if c.checkRecordPath(file, child) {
				c.readRecord(file, top.Name())
			}
		}
	}
}

func (c *checker) checkRecordPath(file string, entry os.DirEntry) bool {
	if entry.Type() != 0 {
		c.fail("input-path", file, "", "expected a regular file in the canon record tree")
		return false
	}
	return strings.HasSuffix(file, ".yaml") || strings.HasSuffix(file, ".yml")
}

func (c *checker) bind() {
	file := rulesFile
	raw, err := c.read(file)
	if errors.Is(err, fs.ErrNotExist) {
		file = "services/policy/rules/rules.md"
		raw, err = c.read(file)
	}
	if err != nil {
		c.readProblem(file, "", err)
	}
	rules := make(map[string]RuleBlock)
	for _, b := range ExtractRules(string(raw)) {
		if previous, found := rules[b.ID]; found {
			c.fail("rule-duplicated", file, "rule:"+b.ID, "definitions at lines %d and %d", previous.First, b.First)
			continue
		}
		rules[b.ID] = b
	}
	left := 2000
	patterns := make(map[string]string)
	for _, entry := range c.list(patternsDir, &left) {
		if !strings.HasSuffix(entry.Name(), ".md") && entry.Type()&fs.ModeSymlink == 0 {
			continue
		}
		file := patternsDir + "/" + entry.Name()
		raw, err := c.read(file)
		if err != nil {
			c.readProblem(file, "", err)
			continue
		}
		patterns[strings.TrimSuffix(entry.Name(), ".md")] = source.Digest([]byte(normalize(string(raw))))
	}
	for _, r := range c.records {
		var hash string
		switch r.kind {
		case "rule":
			hash = rules[r.key].Hash
		case "procedure":
			hash = patterns[r.key]
		default:
			continue
		}
		if hash == "" {
			c.fail("source-missing", r.file, r.id, "no matching %s source", r.kind)
			continue
		}
		bound, _ := r.fields["bound_hash"].(string)
		if r.fields["bound_hash"] != nil && !hex64.MatchString(bound) {
			continue // reported by schema validation
		}
		if bound != hash {
			if bound == "" {
				bound = "(missing)"
			}
			c.result.Stale++
			c.result.Problems = append(c.result.Problems, Problem{"Stale", "binding-stale", r.file, r.id,
				fmt.Sprintf("bound_hash %s, source SHA-256 %s", bound, hash)})
		}
	}
}
