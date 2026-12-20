package canoncheck

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

const ruleLine = "**`CANON-0001` · 1. Rule**"

func TestExtractRules(t *testing.T) {
	got := ExtractRules("Intro\r\n" + ruleLine + "\r\nmentions `CANON-0002`\r\n\r\n## Section\r\n## `CANON-0002` · 2. Last")
	if len(got) != 2 || got[0].First != 2 || got[0].Last != 4 || got[1].First != 6 || got[1].Last != 6 ||
		got[0].Text != ruleLine+"\nmentions `CANON-0002`\n\n" || got[1].Text != "## `CANON-0002` · 2. Last\n" {
		t.Fatalf("unexpected blocks: %+v", got)
	}
	if got[0].Hash != "68ecc3ffa4d9a27d6dcd70c343d6301692776fdbb3613db0a4656a73cb5461fe" {
		t.Errorf("hash = %s", got[0].Hash)
	}
}

const inventory = `all:
  children:
    primary:
      vars: {site: primary}
      children:
        primary_proxmox: {hosts: {example-hypervisor: {}}}
        primary_lxcs: {hosts: {app: {ctid: 611}}}
        primary_lxcs_unmanaged: {hosts: {}}
`

const ruleRecord = `schema: canon/v1
kind: rule
id: rule:CANON-0001
title: Rule
`

const procedureRecord = `schema: canon/v1
kind: procedure
id: proc:example
title: Example
implements: [rule:CANON-0001]
bound_hash: 5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03
`

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, inventoryFile, inventory)
	write(t, root, rulesFile, ruleLine+"\n")
	hash := ExtractRules(ruleLine)[0].Hash
	write(t, root, "canon/rules/CANON-0001.yaml", ruleRecord+"bound_hash: "+hash+"\n")
	write(t, root, "canon/procedures/example.yaml", procedureRecord)
	write(t, root, patternsDir+"/example.md", "hello\r\n")
	return root
}

func TestValidateBindingsAndFallback(t *testing.T) {
	root := fixture(t)
	var out bytes.Buffer
	if code := Run([]string{root, "--commit", "test", "--json"}, &out); code != 0 {
		t.Fatalf("clean exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), `"commit":"test","invalid":0,"stale":0`) {
		t.Fatal(out.String())
	}
	write(t, root, "services/policy/rules/rules.md", ruleLine+"\n")
	if err := os.Remove(filepath.Join(root, rulesFile)); err != nil {
		t.Fatal(err)
	}
	if got := Validate(root, "test"); got.Invalid+got.Stale != 0 {
		t.Fatalf("legacy fallback: %+v", got)
	}
	write(t, root, rulesFile, ruleLine+" edited\n")
	write(t, root, "canon/procedures/example.yaml", strings.Split(procedureRecord, "bound_hash:")[0])
	out.Reset()
	if code := Run([]string{root}, &out); code != 1 || !strings.Contains(out.String(), "0 Invalid, 2 Stale") {
		t.Fatalf("stale exit %d: %s", code, out.String())
	}
}

func TestValidateRejectsBrokenInputs(t *testing.T) {
	root := fixture(t)
	write(t, root, rulesFile, ruleLine+"\n"+ruleLine+"\n")
	write(t, root, "canon/services/app.yaml", "container: ct:999\n")
	write(t, root, "canon/hosts/missing.yaml", "schema: canon/v1\nkind: host\nid: host:missing\n")
	write(t, root, "canon/network/bad.yaml", "aliases: &alias [a]\n")
	write(t, root, "canon/misplaced.yaml", ruleRecord)
	if err := os.Symlink("missing.md", filepath.Join(root, patternsDir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	result := Validate(root, "test")
	codes := make(map[string]bool)
	for _, p := range result.Problems {
		codes[p.Code] = true
	}
	for _, code := range []string{"input-path", "rule-duplicated", "unresolved-link", "undeclared-existence", "file-location", "yaml"} {
		if !codes[code] {
			t.Errorf("missing %s in %+v", code, result)
		}
	}
}

func TestCompileBudget(t *testing.T) {
	root := fixture(t)
	body := strings.Repeat("a", 1<<20)
	for i := range 16 {
		write(t, root, fmt.Sprintf("%s/extra-%02d.md", patternsDir, i), body)
	}
	result := Validate(root, "test")
	for _, p := range result.Problems {
		if p.Code == "input-limit" {
			return
		}
	}
	t.Fatalf("compile budget not enforced: %+v", result)
}

func TestExternalInventoryValidate(t *testing.T) {
	root := os.Getenv("KNOWLEDGE_SMOKE_ROOT")
	if root == "" {
		t.Skip("set KNOWLEDGE_SMOKE_ROOT to a real operations checkout")
	}
	commit := os.Getenv("KNOWLEDGE_SMOKE_COMMIT")
	if commit == "" {
		commit = "unknown"
	}
	var out bytes.Buffer
	code := Run([]string{root, "--commit", commit}, &out)
	t.Log(strings.TrimSpace(out.String()))
	if code != 0 {
		t.Fatalf("validate exited %d", code)
	}
}
