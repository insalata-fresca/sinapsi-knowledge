package knowledge

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/source"
)

func bundleFixture(t *testing.T) (string, revisionManifest) {
	t.Helper()
	root := t.TempDir()
	m := revisionManifest{Format: "canon-revision-bundle", Version: 1,
		Commit: strings.Repeat("a", 40), Time: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
		Producer:  map[string]string{"workflow": "build-sinapsi-canon-bundle", "ref": "refs/heads/main"},
		CheckedBy: "canon-check validate", Files: make(map[string]string)}
	files := map[string]string{
		"canon/rules/CANON-0001.yaml": "id: rule:CANON-0001\nkind: rule\ntitle: Example\n",
		"canon/rules-text.md":         "**`CANON-0001` · 1. Load the rule text.**\n",
		"playbooks/inventory.yml":     "all: {}\n",
		"state/lxc-9603-example.md":   "# CT9603-example\n\nExample summary.\n",
	}
	for _, name := range DocFiles {
		files[name] = "# Example\n\nText.\n"
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		writeBundleFile(t, path, []byte(content))
		m.Files[name] = source.Digest([]byte(content))
	}
	return root, m
}

func writeBundleFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.WriteFile(path, body, 0644); err != nil {
		t.Fatal(err)
	}
}

func writeManifest(t *testing.T, root string, m revisionManifest) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeBundleFile(t, filepath.Join(root, manifestName), raw)
	return source.Digest(raw)
}

func TestLoadBundle(t *testing.T) {
	root, m := bundleFixture(t)
	tree, err := Load(root)
	if err != nil || tree.LoadedFrom != "tree" {
		t.Fatalf("tree load: %v", err)
	}
	digest := writeManifest(t, root, m)
	writeBundleFile(t, filepath.Join(root, placementName), []byte(
		`{"format":"canon-revision-placement","format_version":1,"bundle_digest":"`+digest+`"}`))
	ix, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if ix.LoadedFrom != "bundle" || ix.BundleCommit != m.Commit || ix.BundleDigest != digest {
		t.Errorf("incorrect bundle identity: %s %s %s", ix.LoadedFrom, ix.BundleCommit, ix.BundleDigest)
	}
	rule, err := ix.Rule("CANON-0001")
	if err != nil || !strings.Contains(rule.RuleText, "Load the rule text") {
		t.Errorf("rule source: %+v, %v", rule, err)
	}
	if got := ix.Rules()[0].RuleText; got != "" {
		t.Error("rule summary contains the full source text")
	}
	lxc, err := ix.LXC("9603")
	if err != nil || !strings.Contains(lxc["body"], "Example summary.") || len(ix.LXCs()) != 1 {
		t.Errorf("LXC lookup: %v, %v, list %v", lxc, err, ix.LXCs())
	}
}

func TestLoadRefusesBundleTampering(t *testing.T) {
	const snapshot = "state/lxc-9603-example.md"
	for _, tt := range []struct {
		name, want string
		change     func(*testing.T, string, revisionManifest)
	}{
		{"changed bytes", "hash differs", func(t *testing.T, root string, _ revisionManifest) {
			writeBundleFile(t, filepath.Join(root, snapshot), []byte("altered"))
		}},
		{"missing file", "listed file", func(t *testing.T, root string, _ revisionManifest) {
			if err := os.Remove(filepath.Join(root, snapshot)); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing manifest entry", "required source not listed", func(t *testing.T, root string, m revisionManifest) {
			delete(m.Files, "canon/rules-text.md")
			writeManifest(t, root, m)
		}},
		{"tampered manifest hash", "hash differs", func(t *testing.T, root string, m revisionManifest) {
			m.Files[snapshot] = strings.Repeat("0", 64)
			writeManifest(t, root, m)
		}},
		{"unconfined manifest path", "unconfined", func(t *testing.T, root string, m revisionManifest) {
			m.Files["../outside"] = strings.Repeat("0", 64)
			writeManifest(t, root, m)
		}},
		{"duplicate manifest key", "duplicate manifest key", func(t *testing.T, root string, _ revisionManifest) {
			path := filepath.Join(root, manifestName)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeBundleFile(t, path, append([]byte(`{"commit":"tampered",`), raw[1:]...))
		}},
		{"placement digest mismatch", "does not match the bundle manifest digest", func(t *testing.T, root string, m revisionManifest) {
			digest := writeManifest(t, root, m)
			writeBundleFile(t, filepath.Join(root, placementName), []byte(
				`{"format":"canon-revision-placement","format_version":1,"bundle_digest":"`+digest+`"}`))
			m.Commit = strings.Repeat("b", 40)
			writeManifest(t, root, m)
		}},
		{"unlisted file", "unlisted file", func(t *testing.T, root string, _ revisionManifest) {
			writeBundleFile(t, filepath.Join(root, "extra.md"), []byte("unlisted"))
		}},
		{"symlink", "unexpected file type", func(t *testing.T, root string, _ revisionManifest) {
			path := filepath.Join(root, snapshot)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../revision.json", path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, m := bundleFixture(t)
			writeManifest(t, root, m)
			tt.change(t, root, m)
			if _, err := Load(root); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("expected %q, got %v", tt.want, err)
			}
		})
	}
}

func TestBundleSnapshotKeepsVerifiedBytes(t *testing.T) {
	root, m := bundleFixture(t)
	writeManifest(t, root, m)
	_, _, snapshot, err := readBundle(root, false)
	if err != nil {
		t.Fatal(err)
	}
	name := "canon/rules-text.md"
	writeBundleFile(t, filepath.Join(root, name), []byte("changed after verification"))
	src := loadSources{bundle: snapshot}
	body, err := src.read(name)
	if err != nil || source.Digest(body) != m.Files[name] {
		t.Fatalf("expected verified bytes: %s, %v", body, err)
	}
	if _, err := src.read("unlisted"); !os.IsNotExist(err) {
		t.Errorf("unlisted file: want %v, got %v", fs.ErrNotExist, err)
	}
}

func TestBundleManifestRequired(t *testing.T) {
	root, _ := bundleFixture(t)
	if _, err := LoadBundle(root); err == nil || !strings.Contains(err.Error(), "revision.json is missing") {
		t.Errorf("missing manifest in bundle mode: %v", err)
	}
	writeBundleFile(t, filepath.Join(root, placementName), []byte("{}"))
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "without revision.json") {
		t.Errorf("missing manifest in placed bundle: %v", err)
	}
}

func TestCanonDocumentBundle(t *testing.T) {
	root, m := bundleFixture(t)
	writeManifest(t, root, m)
	old, err := LoadBundle(root)
	if err != nil {
		t.Fatal(err)
	}
	if old.CanonPrecedence() != "" {
		t.Fatal("older bundle advertised a page")
	}
	for _, file := range []string{"canon/canon.md", "canon/facts.md"} {
		raw, err := os.ReadFile(filepath.Join("../../testdata/root", file))
		if err != nil {
			t.Fatal(err)
		}
		writeBundleFile(t, filepath.Join(root, file), raw)
		m.Files[file] = source.Digest(raw)
	}
	writeManifest(t, root, m)
	ix, err := LoadBundle(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"CANON", "canon", "PaGe", "FaCtS"} {
		answer, err := ix.CanonRule(id)
		doc, ok := answer.(canonDocument)
		if err != nil || !ok || doc.Revision != m.Commit || source.Digest([]byte(doc.Text)) != m.Files[doc.Path] {
			t.Fatalf("invalid document for %s", id)
		}
	}
}
